package app

import (
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// clickButton 连点的鼠标按键
type clickButton int32

const (
	btnLeft clickButton = iota
	btnMiddle
	btnRight
)

// runState 连点器运行状态
type runState int32

const (
	stateStopped runState = iota // 已暂停
	stateArming                  // 预热中（给用户时间把鼠标移回游戏）
	stateRunning                 // 连点中
)

const (
	armDelay = 800 * time.Millisecond // 按下开始后的预热时间
	minHold  = 5 * time.Millisecond   // 按键最短保持
	maxHold  = 25 * time.Millisecond  // 按键最长保持

	// 瞬移光标后先等一小会儿再按下：部分游戏要等鼠标移动消息更新悬停目标，
	// 否则瞬移后紧跟着的点击可能被当成点空地（游戏只认按下事件，加长按住没用）
	cursorSettleDelay = 30 * time.Millisecond

	minDoubleGap      = 30   // 双击间隔下限，毫秒
	maxDoubleGap      = 300  // 双击间隔上限，毫秒
	minDoubleInterval = 20   // 双击组间隔下限，毫秒
	maxDoubleInterval = 1000 // 双击组间隔上限，毫秒
)

// OCR 条件停止原因（只用于自然停止；手动停止沿用现有提示）。
type ocrCondStopKind int

const (
	ocrCondStopNone ocrCondStopKind = iota
	ocrCondStopMatched
	ocrCondStopFailed
)

// ocrConditionRunStatus 是连点运行期间给界面轮询的 OCR 条件状态快照。
type ocrConditionRunStatus struct {
	Enabled       bool
	Running       bool
	Phase         ocrConditionPhase
	HasEval       bool
	Passed        int
	Total         int
	Failures      []string
	Matches       []string
	EmptyOCR      bool
	StopKind      ocrCondStopKind
	FailureReason string
}

// ocrConditionStart 是开始连点时交给 clicker 的条件快照；
// capture / recognize / recognizeLine / sleep 为空时使用生产实现，测试可注入假依赖。
type ocrConditionStart struct {
	cfg           ocrConditionConfig
	region        ocrRegion
	capture       ocrCaptureFunc
	recognize     ocrRecognizeFunc
	recognizeLine ocrLineRecognizeFunc
	sleep         ocrSleepFunc
}

// clicker 连点引擎：配置由 UI 线程写入，点击循环在独立 goroutine 中运行
type clicker struct {
	mu             sync.Mutex
	active         bool
	stopCh         chan struct{}
	doneCh         chan struct{}
	stateVal       atomic.Int32
	clickCount     atomic.Int64
	button         atomic.Int32
	interv         atomic.Int64 // 点击间隔，纳秒
	fixed          atomic.Bool
	fixedX         atomic.Int32
	fixedY         atomic.Int32
	double         atomic.Bool
	doubleGap      atomic.Int64 // 双击两次点击之间的间隔，纳秒
	doubleInterval atomic.Int64 // 双击每组结束后的等待，纳秒

	condCheck  *ocrConditionChecker // 仅在单点模式启用条件时非空
	statusMu   sync.Mutex
	condStatus ocrConditionRunStatus
	condNotify func() // 状态变化通知（由界面注册，异步回到 UI 线程刷新）

	// 测试钩子：生产路径保持零值
	clickFn func(stop <-chan struct{}) bool
	armWait time.Duration
}

func (c *clicker) init(rate int) {
	c.setRate(rate)
	c.button.Store(int32(btnLeft))
	c.stateVal.Store(int32(stateStopped))
	c.double.Store(false)
	c.setDoubleGap(defaultDoubleGap)
	c.setDoubleInterval(defaultDoubleInterval)
	c.condCheck = nil
	c.clickFn = nil
	c.armWait = 0
	c.statusMu.Lock()
	c.condStatus = ocrConditionRunStatus{}
	c.statusMu.Unlock()
}

func (c *clicker) setRate(rate int) {
	if rate < 1 {
		rate = 1
	}
	if rate > 1000 {
		rate = 1000
	}
	iv := time.Second / time.Duration(rate)
	if iv < time.Millisecond {
		iv = time.Millisecond
	}
	c.interv.Store(int64(iv))
}

func (c *clicker) setButton(b clickButton) {
	c.button.Store(int32(b))
}

func (c *clicker) setFixed(on bool, x, y int32) {
	c.fixedX.Store(x)
	c.fixedY.Store(y)
	c.fixed.Store(on)
}

// setDouble 切换单击/双击模式：双击模式每组连续点击两次
func (c *clicker) setDouble(on bool) {
	c.double.Store(on)
}

// setDoubleGap 设置双击两次点击之间的间隔（毫秒）
func (c *clicker) setDoubleGap(ms int) {
	if ms < minDoubleGap {
		ms = minDoubleGap
	}
	if ms > maxDoubleGap {
		ms = maxDoubleGap
	}
	c.doubleGap.Store(int64(ms) * int64(time.Millisecond))
}

// setDoubleInterval 设置双击模式每组结束后的等待（毫秒）
func (c *clicker) setDoubleInterval(ms int) {
	if ms < minDoubleInterval {
		ms = minDoubleInterval
	}
	if ms > maxDoubleInterval {
		ms = maxDoubleInterval
	}
	c.doubleInterval.Store(int64(ms) * int64(time.Millisecond))
}

func (c *clicker) state() runState {
	return runState(c.stateVal.Load())
}

func (c *clicker) clicks() int64 {
	return c.clickCount.Load()
}

// start 开始连点；已在运行时直接返回
func (c *clicker) start() bool {
	return c.startWithOCR(nil)
}

// startWithOCR 开始连点；req 非空且已启用时，每轮点击后严格串行执行 OCR 条件检查。
func (c *clicker) startWithOCR(req *ocrConditionStart) bool {
	var checker *ocrConditionChecker
	if req != nil && req.cfg.Enabled {
		checker = newOCRConditionChecker(req.cfg, req.region, req.capture, req.recognize)
		checker.recognizeLine = req.recognizeLine
		if req.sleep != nil {
			checker.sleep = req.sleep
		}
		checker.onPhase = func(p ocrConditionPhase) { c.setCondPhase(p) }
	}

	c.mu.Lock()
	if c.active {
		c.mu.Unlock()
		return false
	}
	stop := make(chan struct{})
	done := make(chan struct{})
	c.stopCh, c.doneCh = stop, done
	c.condCheck = checker
	c.active = true
	c.clickCount.Store(0)
	c.stateVal.Store(int32(stateArming))
	c.resetCondStatus(checker != nil)
	c.mu.Unlock()

	enableHighResTimer()
	go c.loop(stop, done)
	return true
}

// stop 停止连点并等待循环退出（保证不会把鼠标按键卡在按下状态）
func (c *clicker) stop() {
	c.mu.Lock()
	if !c.active {
		c.mu.Unlock()
		return
	}
	c.active = false
	stop := c.stopCh
	done := c.doneCh
	c.stopCh, c.doneCh = nil, nil
	close(stop)
	c.mu.Unlock()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
	}
	disableHighResTimer()
	c.stateVal.Store(int32(stateStopped))
	c.markCondManualStop()
}

func (c *clicker) loop(stop, done chan struct{}) {
	defer close(done)

	armWait := c.armWait
	if armWait <= 0 {
		armWait = armDelay
	}
	arm := time.NewTimer(armWait)
	select {
	case <-stop:
		arm.Stop()
		c.stateVal.Store(int32(stateStopped))
		return
	case <-arm.C:
	}

	c.stateVal.Store(int32(stateRunning))
	next := time.Now()
	cond := c.condCheck
	lastCondLog := ""
	noResponseStreak := 0

	// 启动前先判一次当前画面：
	//   - 已满足就直接停止，不再点击（也避免把点击前的旧画面当成点击结果）；
	//   - 未满足才进入点击循环；点击后以这张启动前画面为基线等待变化，保证第一次
	//     判定的是点击后的状态。
	if cond != nil {
		res := cond.Check(stop)
		c.setCondPhase(ocrCondPhaseIdle)
		if res.Outcome == ocrCheckCanceled || ocrCheckStopped(stop) {
			cond.reset()
			c.markCondManualStop()
			c.stateVal.Store(int32(stateStopped))
			return
		}
		switch res.Outcome {
		case ocrCheckMatched:
			c.applyCondResult(res)
			details := strings.Join(res.Eval.Matches, "；")
			if details == "" {
				details = "全部规则满足"
			}
			slogf("OCR 条件已满足，停止连点（启动前已满足，未点击）：%s", details)
			cond.reset()
			c.finishNatural(done)
			return
		case ocrCheckFailed:
			c.applyCondResult(res)
			slogf("OCR 条件功能失败，停止连点：%s（启动前检查）", res.Reason)
			cond.reset()
			c.finishNatural(done)
			return
		default:
			c.applyCondResult(res)
			lastCondLog = fmt.Sprintf("%d/%d|%t|%s", res.Eval.Passed, res.Eval.Total, res.EmptyOCR, res.Eval.firstFailure())
			if res.EmptyOCR {
				slogf("OCR 条件未满足：OCR 未识别到文字（命中 %d/%d，启动前检查）", res.Eval.Passed, res.Eval.Total)
			} else {
				slogf("OCR 条件未满足：命中 %d/%d，%s（启动前检查）", res.Eval.Passed, res.Eval.Total, res.Eval.firstFailure())
			}
		}
	}

	for {
		select {
		case <-stop:
			if cond != nil {
				cond.reset()
				c.markCondManualStop()
			}
			c.stateVal.Store(int32(stateStopped))
			return
		default:
		}

		click := c.clickOnce
		if c.clickFn != nil {
			click = c.clickFn
		}
		if !click(stop) {
			if cond != nil {
				cond.reset()
				c.markCondManualStop()
			}
			c.stateVal.Store(int32(stateStopped))
			return
		}
		clickDone := time.Now()

		if c.double.Load() {
			// 双击模式：第二下紧跟上，然后等待组间隔
			if !sleepFor(stop, time.Duration(c.doubleGap.Load())) {
				c.stateVal.Store(int32(stateStopped))
				return
			}
			if !click(stop) {
				c.stateVal.Store(int32(stateStopped))
				return
			}
			if !sleepFor(stop, time.Duration(c.doubleInterval.Load())) {
				c.stateVal.Store(int32(stateStopped))
				return
			}
			next = time.Now()
			continue
		}

		if cond != nil {
			// 严格串行：点击完成 → 条件检查全部结束 → 才允许下一次点击。
			// 原点击间隔作为最早下一次时间；检查耗时超出间隔时立即顺延点击。
			nextEarliest := clickDone.Add(time.Duration(c.interv.Load()))
			res := cond.Check(stop)
			c.setCondPhase(ocrCondPhaseIdle)

			if res.Outcome == ocrCheckCanceled || ocrCheckStopped(stop) {
				cond.reset()
				c.markCondManualStop()
				c.stateVal.Store(int32(stateStopped))
				return
			}

			switch res.Outcome {
			case ocrCheckMatched:
				c.applyCondResult(res)
				details := strings.Join(res.Eval.Matches, "；")
				if details == "" {
					details = "全部规则满足"
				}
				slogf("OCR 条件已满足，停止连点：%s（已点击 %d 次）", details, c.clicks())
				cond.reset()
				c.finishNatural(done)
				return
			case ocrCheckFailed:
				c.applyCondResult(res)
				slogf("OCR 条件功能失败，停止连点：%s（已点击 %d 次）", res.Reason, c.clicks())
				cond.reset()
				c.finishNatural(done)
				return
			case ocrCheckNoResponse:
				// 点击后画面长时间没变化：可能服务器卡顿/点击没生效。
				// 不自动停止，按原节奏继续重试点击；按 F8/Esc 可随时停止。
				noResponseStreak++
				slogf("OCR 条件：%s；自动重试点击（第 %d 次，已点击 %d 次）", res.Reason, noResponseStreak, c.clicks())
			default:
				noResponseStreak = 0
				c.applyCondResult(res)
				key := fmt.Sprintf("%d/%d|%t|%s", res.Eval.Passed, res.Eval.Total, res.EmptyOCR, res.Eval.firstFailure())
				if key != lastCondLog {
					lastCondLog = key
					if res.EmptyOCR {
						slogf("OCR 条件未满足：OCR 未识别到文字（命中 %d/%d，已点击 %d 次）",
							res.Eval.Passed, res.Eval.Total, c.clicks())
					} else {
						slogf("OCR 条件未满足：命中 %d/%d，%s（已点击 %d 次）",
							res.Eval.Passed, res.Eval.Total, res.Eval.firstFailure(), c.clicks())
					}
				}
			}

			if !sleepUntil(stop, nextEarliest) {
				cond.reset()
				c.markCondManualStop()
				c.stateVal.Store(int32(stateStopped))
				return
			}
			continue
		}

		iv := time.Duration(c.interv.Load())
		next = next.Add(iv)
		if now := time.Now(); next.Before(now) {
			next = now
		}
		if !sleepUntil(stop, next) {
			c.stateVal.Store(int32(stateStopped))
			return
		}
	}
}

// finishNatural 自然结束（条件命中/功能失败）时清理 active / channels 和高精度定时器，
// 保证下一次可以正常开始；手动 stop 与它竞争时只有一方真正清理。
func (c *clicker) finishNatural(done chan struct{}) {
	c.mu.Lock()
	owned := c.doneCh == done
	if owned {
		c.stateVal.Store(int32(stateStopped))
		c.active = false
		c.stopCh, c.doneCh = nil, nil
	}
	c.mu.Unlock()
	if owned {
		c.markCondRunStopped()
		disableHighResTimer()
	}
}

// clickOnce 完成一次按下/保持/抬起；被暂停时先抬键再返回 false
func (c *clicker) clickOnce(stop <-chan struct{}) bool {
	btn := clickButton(c.button.Load())
	x, y := c.fixedX.Load(), c.fixedY.Load()
	if c.fixed.Load() {
		pointerMoveTo(x, y)
		if !sleepFor(stop, cursorSettleDelay) {
			return false
		}
	} else {
		x, y = cursorPos()
		if inputRouteCurrent() == routeMessage {
			pointerMoveTo(x, y)
		}
	}

	iv := time.Duration(c.interv.Load())
	hold := iv / 3
	if hold > maxHold {
		hold = maxHold
	}
	if hold < minHold {
		hold = minHold
	}

	pointerDownAt(btn, x, y)
	if !sleepFor(stop, hold) {
		pointerUpAt(btn, x, y)
		return false
	}
	pointerUpAt(btn, x, y)
	c.clickCount.Add(1)
	return true
}

// ---------- OCR 条件运行状态（界面每 200ms 轮询） ----------

func cloneStringSlice(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, len(in))
	copy(out, in)
	return out
}

// setCondStatusListener 注册 OCR 状态变化通知；回调只做“排队刷新 UI”，不能碰控件。
func (c *clicker) setCondStatusListener(fn func()) {
	c.statusMu.Lock()
	c.condNotify = fn
	c.statusMu.Unlock()
}

func (c *clicker) notifyCondStatus() {
	c.statusMu.Lock()
	fn := c.condNotify
	c.statusMu.Unlock()
	if fn != nil {
		fn()
	}
}

func (c *clicker) resetCondStatus(enabled bool) {
	c.statusMu.Lock()
	c.condStatus = ocrConditionRunStatus{Enabled: enabled, Running: enabled}
	c.statusMu.Unlock()
	c.notifyCondStatus()
}

func (c *clicker) setCondPhase(p ocrConditionPhase) {
	c.statusMu.Lock()
	changed := false
	if c.condStatus.Enabled && c.condStatus.Running && c.condStatus.Phase != p {
		c.condStatus.Phase = p
		changed = true
	}
	c.statusMu.Unlock()
	if changed {
		c.notifyCondStatus()
	}
}

func (c *clicker) applyCondResult(res ocrCheckResult) {
	c.statusMu.Lock()
	st := &c.condStatus
	st.Phase = ocrCondPhaseIdle
	switch res.Outcome {
	case ocrCheckMatched:
		st.HasEval = true
		st.Passed = res.Eval.Passed
		st.Total = res.Eval.Total
		st.Failures = cloneStringSlice(res.Eval.Failures)
		st.Matches = cloneStringSlice(res.Eval.Matches)
		st.EmptyOCR = res.EmptyOCR
		st.StopKind = ocrCondStopMatched
		st.FailureReason = ""
	case ocrCheckFailed:
		st.HasEval = false
		st.Passed = 0
		st.Total = 0
		st.Failures = nil
		st.EmptyOCR = false
		st.StopKind = ocrCondStopFailed
		st.FailureReason = res.Reason
		st.Matches = nil
	case ocrCheckContinue:
		st.HasEval = true
		st.Passed = res.Eval.Passed
		st.Total = res.Eval.Total
		st.Failures = cloneStringSlice(res.Eval.Failures)
		st.Matches = cloneStringSlice(res.Eval.Matches)
		st.EmptyOCR = res.EmptyOCR
		st.StopKind = ocrCondStopNone
		st.FailureReason = ""
	}
	c.statusMu.Unlock()
	c.notifyCondStatus()
}

func (c *clicker) markCondRunStopped() {
	c.statusMu.Lock()
	c.condStatus.Running = false
	c.condStatus.Phase = ocrCondPhaseIdle
	c.statusMu.Unlock()
	c.notifyCondStatus()
}

// markCondManualStop 手动停止：保留条件命中/失败结果；没有自然停止结果时清掉上次未满足详情。
func (c *clicker) markCondManualStop() {
	c.statusMu.Lock()
	st := &c.condStatus
	st.Running = false
	st.Phase = ocrCondPhaseIdle
	if st.StopKind == ocrCondStopNone {
		st.HasEval = false
		st.Passed = 0
		st.Total = 0
		st.Failures = nil
		st.Matches = nil
		st.EmptyOCR = false
		st.FailureReason = ""
	}
	c.statusMu.Unlock()
	c.notifyCondStatus()
}

// ocrConditionStatus 返回当前运行状态副本（切片已复制）。
func (c *clicker) ocrConditionStatus() ocrConditionRunStatus {
	c.statusMu.Lock()
	defer c.statusMu.Unlock()
	st := c.condStatus
	st.Failures = cloneStringSlice(st.Failures)
	st.Matches = cloneStringSlice(st.Matches)
	return st
}

// clearOCRConditionStatus 在用户进行下一次操作时清掉残留的命中/失败提示；运行中不清理。
func (c *clicker) clearOCRConditionStatus() {
	c.statusMu.Lock()
	changed := false
	if !c.condStatus.Running {
		c.condStatus = ocrConditionRunStatus{}
		changed = true
	}
	c.statusMu.Unlock()
	if changed {
		c.notifyCondStatus()
	}
}

func sleepFor(stop <-chan struct{}, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-stop:
		return false
	case <-timer.C:
		return true
	}
}

func sleepUntil(stop <-chan struct{}, t time.Time) bool {
	d := time.Until(t)
	if d <= 0 {
		return true
	}
	return sleepFor(stop, d)
}
