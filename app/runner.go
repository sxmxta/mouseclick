package app

import (
	"fmt"
	"sync"
	"sync/atomic"
	"time"
)

const (
	limitNone     = 0
	limitDuration = 1
	limitClicks   = 2
	limitEscape   = 3
	limitDone     = 4
	limitMoveFail = 5 // 走到坐标失败：识别/校准/卡住等，原因在 runner.failText
	limitStepFail = 6 // 普通步骤失败：注入被拒 / 画面校验未通过，原因在 failText
)

// sleepGuard 的返回码
const (
	guardOK     = 0
	guardStop   = 1
	guardEscape = 2
)

// runner 序列执行器：配置由 UI 线程写入，执行在独立 goroutine
type runner struct {
	mu      sync.Mutex
	active  bool
	timerOn bool
	stopCh  chan struct{}
	doneCh  chan struct{}

	vision      visionConfig // 识图寻路配置快照
	runDeadline time.Time    // 总时长限制的截止时刻；零值表示不限
	startedAt   time.Time
	stateVal    atomic.Int32
	clickCnt    atomic.Int64
	stepNo      atomic.Int32
	stepAll     atomic.Int32
	loopNo      atomic.Int32
	stopReason  atomic.Int32
	failText    atomic.Value // string：走到坐标失败的详细原因
	moveInfo    atomic.Value // string：走位过程中的进度文字
}

func (r *runner) start(cfg seqConfig, vis visionConfig) bool {
	cfg = cfg.normalized()
	if len(cfg.Steps) == 0 {
		return false
	}

	r.mu.Lock()
	if r.active {
		r.mu.Unlock()
		return false
	}
	stop := make(chan struct{})
	done := make(chan struct{})
	r.stopCh, r.doneCh = stop, done
	r.active = true
	r.vision = vis
	r.startedAt = time.Now()
	r.failText.Store("")
	r.moveInfo.Store("")
	r.clickCnt.Store(0)
	r.stepNo.Store(0)
	r.stepAll.Store(int32(len(cfg.Steps)))
	r.loopNo.Store(1)
	r.stopReason.Store(limitNone)
	r.stateVal.Store(int32(stateArming))
	r.mu.Unlock()

	slogf("脚本开始：%d 步 · 循环=%s · 限时=%ds · 限次=%d · 启动延迟=%dms · 输入=%s",
		len(cfg.Steps), loopModeText(cfg.LoopMode, cfg.LoopCount), cfg.MaxDurationSec, cfg.MaxClicks, cfg.StartDelayMs, inputRouteName())

	enableHighResTimer()
	r.mu.Lock()
	r.timerOn = true
	r.mu.Unlock()

	go r.loop(stop, done, cfg)
	return true
}

// stop 停止序列并等待执行循环退出，保证不会把鼠标键卡在按下状态
func (r *runner) stop() {
	r.mu.Lock()
	if !r.active {
		r.mu.Unlock()
		return
	}
	r.active = false
	stop, done := r.stopCh, r.doneCh
	r.stopCh, r.doneCh = nil, nil
	slogf("脚本收到手动停止")
	close(stop)
	r.mu.Unlock()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
	}
	r.releaseTimer()
	r.stateVal.Store(int32(stateStopped))
}

func (r *runner) releaseTimer() {
	r.mu.Lock()
	on := r.timerOn
	r.timerOn = false
	r.mu.Unlock()
	if on {
		disableHighResTimer()
	}
}

func (r *runner) state() runState {
	return runState(r.stateVal.Load())
}

// clearResult 清掉上一次运行的进度与停止原因，用于切换模式时复位提示
func (r *runner) clearResult() {
	r.clickCnt.Store(0)
	r.stepNo.Store(0)
	r.stopReason.Store(limitNone)
	r.failText.Store("")
	r.moveInfo.Store("")
}

func (r *runner) clicks() int64 {
	return r.clickCnt.Load()
}

// moveFail 记录走到坐标失败的原因；limitMoveFail 让界面显示详细信息
func (r *runner) moveFail(msg string) {
	slogf("自动走到坐标失败：%s", msg)
	r.failText.Store(msg)
	r.stopReason.Store(int32(limitMoveFail))
}

// stepFail 普通步骤失败：带步骤号与原因，界面红字显示后停止
func (r *runner) stepFail(msg string) {
	full := fmt.Sprintf("第 %d 步：%s", r.stepNo.Load(), msg)
	slogf("步骤失败：%s", full)
	r.failText.Store(full)
	r.stopReason.Store(int32(limitStepFail))
}

// injectFail 输入注入被系统/目标拒收时的统一失败说明
func (r *runner) injectFail(what string) {
	r.stepFail(what + "注入失败：" + injectFailHint())
}

func (r *runner) failReason() string {
	if s, ok := r.failText.Load().(string); ok {
		return s
	}
	return ""
}

func (r *runner) moveInfoText() string {
	if s, ok := r.moveInfo.Load().(string); ok {
		return s
	}
	return ""
}

func (r *runner) progress() (step, total, loop int32, reason int32) {
	return r.stepNo.Load(), r.stepAll.Load(), r.loopNo.Load(), r.stopReason.Load()
}

func (r *runner) setStopReason(code int) {
	if code == guardEscape {
		r.stopReason.Store(limitEscape)
	} else {
		r.stopReason.Store(limitNone)
	}
}

func (r *runner) loop(stop chan struct{}, done chan struct{}, cfg seqConfig) {
	defer func() {
		r.mu.Lock()
		r.active = false
		r.stopCh, r.doneCh = nil, nil
		r.mu.Unlock()
		r.stateVal.Store(int32(stateStopped))
		slogf("脚本结束：%s · 共执行 %d 次 · 用时 %.1fs", runStopReasonText(r.stopReason.Load(), r.failReason()), r.clickCnt.Load(), time.Since(r.startedAt).Seconds())
		close(done)
		r.releaseTimer()
	}()

	if code := sleepGuard(stop, time.Duration(cfg.StartDelayMs)*time.Millisecond); code != guardOK {
		r.setStopReason(code)
		return
	}

	startAt := time.Now()
	if cfg.MaxDurationSec > 0 {
		r.runDeadline = startAt.Add(time.Duration(cfg.MaxDurationSec) * time.Second)
	} else {
		r.runDeadline = time.Time{}
	}
	r.stateVal.Store(int32(stateRunning))
	loops := 0

	for {
		if code := stopCode(stop); code != guardOK {
			r.setStopReason(code)
			return
		}

		for i := range cfg.Steps {
			st := cfg.Steps[i]
			r.stepNo.Store(int32(i + 1))
			slogf("执行 %s（重复 %d 次）", st.listText(i), st.Repeat)
			if !r.execStepGroup(stop, st, cfg, startAt) {
				return
			}
		}

		loops++
		switch cfg.LoopMode {
		case loopOnce:
			r.stopReason.Store(limitDone)
			return
		case loopCount:
			if loops >= cfg.LoopCount {
				r.stopReason.Store(limitDone)
				return
			}
		}
		// 循环间隔：本轮全部步骤跑完后，等 N 秒再开下一轮（最后一轮直接结束，不等待）
		if cfg.LoopGapSec > 0 {
			wait := time.Duration(cfg.LoopGapSec) * time.Second
			if !r.runDeadline.IsZero() {
				if rem := time.Until(r.runDeadline); rem < wait {
					wait = rem
				}
			}
			if wait > 0 {
				slogf("循环间隔：等待 %d 秒后开始第 %d 轮", cfg.LoopGapSec, loops+1)
				if code := sleepGuard(stop, wait); code != guardOK {
					r.setStopReason(code)
					return
				}
			}
			if !r.runDeadline.IsZero() && time.Now().After(r.runDeadline) {
				r.stopReason.Store(int32(limitDuration))
				return
			}
		}
		r.loopNo.Store(int32(loops + 1))
	}
}

func (r *runner) limitCode(startAt time.Time, cfg seqConfig) int {
	if cfg.MaxDurationSec > 0 && time.Since(startAt) >= time.Duration(cfg.MaxDurationSec)*time.Second {
		return limitDuration
	}
	if cfg.MaxClicks > 0 && int(r.clickCnt.Load()) >= cfg.MaxClicks {
		return limitClicks
	}
	return limitNone
}

// settleCursor 瞬移光标后等游戏刷新悬停目标再按下；期间响应停止与 Esc
func (r *runner) settleCursor(stop <-chan struct{}) bool {
	if code := sleepGuard(stop, cursorSettleDelay); code != guardOK {
		r.setStopReason(code)
		return false
	}
	return true
}

// execStepGroup 执行一步的全部重复次数，再做整步校验：
// 送达失败立即停；开了画面校验的步骤（走到坐标除外）在区域无变化时整步重试，仍失败则停。
func (r *runner) execStepGroup(stop <-chan struct{}, st seqStep, cfg seqConfig, startAt time.Time) bool {
	// 真实输入：每一步开始前把绑定的目标窗口切到前台并给焦点，
	// 否则按键/走位会发到别的窗口而不生效
	if inputRouteCurrent() == routeReal && (r.vision.Process != "" || r.vision.Pid != 0) {
		h, err := findProcessWindow(r.vision.Process, r.vision.Pid)
		if err != nil {
			r.stepFail("激活目标窗口失败：" + err.Error())
			return false
		}
		if !activateWindow(h) {
			r.stepFail("无法激活目标窗口（被其它窗口挡住或被系统限制）：先点一下游戏窗口再运行")
			return false
		}
	}
	useVerify := st.Verify && st.Action != actMove
	if useVerify && inputRouteCurrent() == routeMessage && messageTargetBound() {
		// 消息模式可能在后台运行，但画面校验只能看屏幕；不前台时就明确拒绝，别白白重试
		exe, pid := messageTarget()
		if h, err := findProcessWindow(exe, pid); err == nil && !foregroundIsWindow(h) {
			r.stepFail("画面校验需要目标窗口在前台可见；消息模式后台运行时请关闭这步的生效校验")
			return false
		}
	}
	attempts := 1
	if useVerify {
		attempts += st.VerifyRetry
	}
	if !useVerify {
		for rep := 0; rep < st.Repeat; rep++ {
			if !r.execStep(stop, st) {
				return false
			}
			if code := sleepGuard(stop, time.Duration(st.DelayMs)*time.Millisecond); code != guardOK {
				r.setStopReason(code)
				return false
			}
			if code := r.limitCode(startAt, cfg); code != limitNone {
				r.stopReason.Store(int32(code))
				return false
			}
		}
		return true
	}

	for attempt := 0; attempt < attempts; attempt++ {
		slogf("第 %d 步：画面校验第 %d/%d 次执行，先拍校验区基线", r.stepNo.Load(), attempt+1, attempts)
		base, err := grabVerifyShot(st)
		if err != nil {
			r.stepFail("校验区截图失败：" + err.Error())
			return false
		}
		for rep := 0; rep < st.Repeat; rep++ {
			if !r.execStep(stop, st) {
				return false
			}
			// 只有“重复之间”才等间隔；最后一步的间隔放到校验之后，
			// 避免长间隔把瞬态变化等没了再校验导致误判
			if rep < st.Repeat-1 {
				if code := sleepGuard(stop, time.Duration(st.DelayMs)*time.Millisecond); code != guardOK {
					r.setStopReason(code)
					return false
				}
			}
			if code := r.limitCode(startAt, cfg); code != limitNone {
				r.stopReason.Store(int32(code))
				return false
			}
		}
		changed, ok, verr := r.waitVerifyChanged(stop, st, base)
		if !ok {
			return false
		}
		if verr != "" {
			r.stepFail(verr)
			return false
		}
		if changed {
			if code := sleepGuard(stop, time.Duration(st.DelayMs)*time.Millisecond); code != guardOK {
				r.setStopReason(code)
				return false
			}
			if code := r.limitCode(startAt, cfg); code != limitNone {
				r.stopReason.Store(int32(code))
				return false
			}
			slogf("第 %d 步：校验通过（校验区已变化）", r.stepNo.Load())
			return true
		}
		recLog("step %d verify failed (attempt %d/%d), area unchanged", r.stepNo.Load(), attempt+1, attempts)
		slogf("第 %d 步：校验未通过（校验区无变化）", r.stepNo.Load())
		if attempt < attempts-1 {
			if code := sleepGuard(stop, 250*time.Millisecond); code != guardOK {
				r.setStopReason(code)
				return false
			}
		}
	}
	r.stepFail("画面校验未通过：校验区没有变化（动作没有真正生效）")
	return false
}

// execStep 执行一个动作，返回 false 表示被停止或失败
func (r *runner) execStep(stop <-chan struct{}, st seqStep) bool {
	btn := parseButton(st.Button)
	r.setMoveInfo("")

	switch st.Action {
	case actHold:
		hold := st.Param
		if hold < 5 {
			hold = 5
		}
		return r.pressOnce(stop, st, hold)

	case actClick:
		hold := st.Param
		if hold <= 0 {
			hold = 30
		}
		return r.pressOnce(stop, st, hold)

	case actKey:
		return r.execKeyStep(stop, st)

	case actMove:
		return r.execMove(stop, st)

	case actDrag:
		// 起点/终点缺一不可：宁可明确失败，也不静默跳过这一步
		if !st.hasEnd() || !st.hasPos() {
			r.stepFail("拖拽步骤缺少起点或终点坐标")
			return false
		}
		steps := st.Param
		if steps < 2 {
			steps = 2
		}
		pointerMoveTo(st.X, st.Y)
		if !r.settleCursor(stop) {
			return false
		}
		if !pointerDownAt(btn, st.X, st.Y) {
			r.injectFail("拖拽按下")
			return false
		}
		// 有录制轨迹：沿采样点回放真实路径；否则退回起点→终点直线插值
		if len(st.Path) >= 2 {
			lx, ly := st.Path[0].X, st.Path[0].Y
			for i := 1; i < len(st.Path); i++ {
				pt := st.Path[i]
				if !pointerDragMoveTo(btn, pt.X, pt.Y) {
					pointerUpAt(btn, lx, ly)
					r.injectFail("拖拽移动")
					return false
				}
				lx, ly = pt.X, pt.Y
				if code := sleepGuard(stop, time.Duration(recDragSampleMs)*time.Millisecond); code != guardOK {
					pointerUpAt(btn, lx, ly)
					r.setStopReason(code)
					return false
				}
			}
			if !pointerUpAt(btn, lx, ly) {
				r.injectFail("拖拽抬起")
				return false
			}
			r.clickCnt.Add(1)
			return true
		}
		lx, ly := st.X, st.Y
		for i := 1; i <= steps; i++ {
			x := st.X + (st.X2-st.X)*int32(i)/int32(steps)
			y := st.Y + (st.Y2-st.Y)*int32(i)/int32(steps)
			if !pointerDragMoveTo(btn, x, y) {
				pointerUpAt(btn, lx, ly)
				r.injectFail("拖拽移动")
				return false
			}
			lx, ly = x, y
			if code := sleepGuard(stop, 25*time.Millisecond); code != guardOK {
				pointerUpAt(btn, lx, ly)
				r.setStopReason(code)
				return false
			}
		}
		if !pointerUpAt(btn, st.X2, st.Y2) {
			r.injectFail("拖拽抬起")
			return false
		}
		r.clickCnt.Add(1)

	case actWheel:
		x, y := cursorPos()
		if st.hasPos() {
			x, y = st.X, st.Y
		}
		if !pointerWheelAt(x, y, int32(st.Param)*120) {
			r.injectFail("滚轮")
			return false
		}
	}
	return true
}

// pressOnce 在目标位置完成一次按下-保持-抬起；坐标为空时用当前光标位置
func (r *runner) pressOnce(stop <-chan struct{}, st seqStep, hold int) bool {
	btn := parseButton(st.Button)
	x, y := int32(0), int32(0)
	if st.hasPos() {
		x, y = st.X, st.Y
		pointerMoveTo(x, y)
		if !r.settleCursor(stop) {
			return false
		}
	} else {
		x, y = cursorPos()
		if inputRouteCurrent() == routeMessage {
			pointerMoveTo(x, y)
		}
	}
	if !pointerDownAt(btn, x, y) {
		r.injectFail("点击")
		return false
	}
	if code := sleepGuard(stop, time.Duration(hold)*time.Millisecond); code != guardOK {
		pointerUpAt(btn, x, y)
		r.setStopReason(code)
		return false
	}
	if !pointerUpAt(btn, x, y) {
		r.injectFail("点击抬起")
		return false
	}
	r.clickCnt.Add(1)
	return true
}

// execKeyStep 执行按键步骤：修饰键先按下，等一帧再按主键，避免游戏漏掉组合键
func (r *runner) execKeyStep(stop <-chan struct{}, st seqStep) bool {
	mods, vk, ok := parseKeyCombo(st.Key)
	if !ok || vk == 0 {
		r.stepFail("按键写法无法识别：" + st.Key)
		return false
	}
	for _, mod := range mods {
		if !keyDown(mod) {
			releaseKeyCombo(mods, 0)
			r.injectFail("按键")
			return false
		}
	}
	if len(mods) > 0 {
		if code := sleepGuard(stop, 15*time.Millisecond); code != guardOK {
			releaseKeyCombo(mods, 0)
			r.setStopReason(code)
			return false
		}
	}
	if !keyDown(vk) {
		releaseKeyCombo(mods, 0)
		r.injectFail("按键")
		return false
	}
	hold := st.Param
	if hold <= 0 {
		hold = 30
	}
	if code := sleepGuard(stop, time.Duration(hold)*time.Millisecond); code != guardOK {
		releaseKeyCombo(mods, vk)
		r.setStopReason(code)
		return false
	}
	releaseKeyCombo(mods, vk)
	r.clickCnt.Add(1)
	return true
}

// releaseKeyCombo 先抬主键，再按相反顺序抬修饰键，避免中断时把键卡在按下状态
func releaseKeyCombo(mods []uint32, vk uint32) {
	if vk != 0 && !keyUp(vk) {
		recLog("keyUp failed vk=%d", vk)
	}
	for i := len(mods) - 1; i >= 0; i-- {
		if !keyUp(mods[i]) {
			recLog("keyUp failed vk=%d", mods[i])
		}
	}
}

func stopCode(stop <-chan struct{}) int {
	select {
	case <-stop:
		return guardStop
	default:
	}
	if escapePressed() {
		return guardEscape
	}
	return guardOK
}

// sleepGuard 分片睡眠，期间响应停止信号与 Esc 急停。返回 0 正常，1 停止，2 Esc
func sleepGuard(stop <-chan struct{}, d time.Duration) int {
	if d <= 0 {
		return stopCode(stop)
	}
	deadline := time.Now().Add(d)
	for {
		remain := time.Until(deadline)
		if remain <= 0 {
			return guardOK
		}
		chunk := 20 * time.Millisecond
		if remain < chunk {
			chunk = remain
		}
		timer := time.NewTimer(chunk)
		select {
		case <-stop:
			timer.Stop()
			return guardStop
		case <-timer.C:
		}
		if escapePressed() {
			return guardEscape
		}
	}
}
