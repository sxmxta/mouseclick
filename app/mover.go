package app

import (
	"fmt"
	"math"
	"sync"
	"sync/atomic"
	"time"
)

const (
	moveProbePx      = 110 // 校准探针相对锚点的像素偏移
	moveMaxStepPx    = 180 // 单次点击离角色锚点的最大半径
	moveClickHoldMs  = 40  // 走位点击按住时长
	movePollMs       = 220 // 等角色走动的轮询间隔
	movePollTimeout  = 4500 * time.Millisecond
	moveMarginPx     = 24 // 点击点离窗口边缘的最小距离
	calibSleepChunk  = 40 * time.Millisecond
	calibProbeWaitMs = 3200
)

// ---------- 校准任务 ----------

type calibResult struct {
	vis visionConfig
	err string
}

// calibJob 走位校准任务：在 goroutine 里点击游戏地面测 3 个方向的坐标变化，
// 解出「屏幕像素→坐标」矩阵和角色锚点；界面定时器轮询状态并回填结果。
type calibJob struct {
	mu      sync.Mutex
	running bool
	done    bool
	applied bool
	status  string
	result  calibResult
	cancel  atomic.Bool
}

func (j *calibJob) setStatus(s string) {
	j.mu.Lock()
	j.status = s
	j.mu.Unlock()
}

func (j *calibJob) statusText() string {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.status == "" {
		return "校准中…"
	}
	return j.status
}

func (j *calibJob) finish(res calibResult) {
	j.mu.Lock()
	j.running = false
	j.done = true
	j.result = res
	j.mu.Unlock()
}

// takeResult 界面线程取走一次性结果；返回 vis, err, ok
func (j *calibJob) takeResult() (visionConfig, string, bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if !j.done || j.applied {
		return visionConfig{}, "", false
	}
	j.applied = true
	return j.result.vis, j.result.err, true
}

func startCalibration(v visionConfig) *calibJob {
	j := &calibJob{running: true, status: "正在读取初始坐标…"}
	go func() {
		res := calibrateVision(j, v)
		j.finish(res)
	}()
	return j
}

// calibSleep 可取消、可被 Esc 打断的等待
func calibSleep(j *calibJob, d time.Duration) bool {
	deadline := time.Now().Add(d)
	for {
		if j.cancel.Load() || escapePressed() {
			return false
		}
		remain := time.Until(deadline)
		if remain <= 0 {
			return true
		}
		chunk := calibSleepChunk
		if remain < chunk {
			chunk = remain
		}
		time.Sleep(chunk)
	}
}

// calibrateVision 测 3 个方向的点击位移，解出矩阵与锚点：
//
//	d = T*(P - q)，其中 d 是坐标变化、P 是相对初始锚点猜测的像素偏移、q=真实锚点-猜测锚点。
//	用 d1-d2 和 d1-d3 消掉 q 求 T，再由 d1 求 q。
func calibrateVision(j *calibJob, v visionConfig) calibResult {
	fail := func(msg string) calibResult { return calibResult{err: msg} }

	x0, y0, ok := readCoordsSettled(j, v, "读取初始坐标")
	if !ok {
		return fail("读不到当前坐标，先确认框选/字形都正常、游戏没被遮挡")
	}

	hwnd, err := findProcessWindow(v.Process, v.Pid)
	if err != nil {
		return fail(err.Error())
	}
	cw, ch, ok := clientSize(hwnd)
	if !ok {
		return fail("取不到游戏客户区大小")
	}
	gx, gy := cw/2, ch/2

	probes := [][2]int32{
		{moveProbePx, 0},
		{0, -moveProbePx},
		{-moveProbePx, 0},
	}
	var got [3][2]float64
	prevX, prevY := x0, y0
	walkBtn := v.moveButton()
	for i, p := range probes {
		j.setStatus(fmt.Sprintf("校准 %d/3：点击角色右侧/上方/左侧探针…", i+1))
		if !messageModeCanRun() && !foregroundIsWindow(hwnd) {
			return fail("校准中止：游戏不在前台，请切到游戏窗口再校准")
		}
		if ok, reason := clickClientPoint(j, hwnd, gx+p[0], gy+p[1], walkBtn); !ok {
			return fail(reason)
		}
		nx, ny, changed, ok := waitCoordsChange(j, v, prevX, prevY, calibProbeWaitMs)
		if !ok {
			return fail("探针后读不到坐标，检查游戏是否切走/被遮挡")
		}
		if !changed {
			// 第一针没走动：部分传奇服用右键走路，换另一个键再探一次，能走就记住
			if i > 0 {
				return fail("点击后角色没有移动：把角色移到开阔地面（远离墙、水、NPC、怪物）再校准")
			}
			other := btnRight
			if walkBtn == btnRight {
				other = btnLeft
			}
			j.setStatus("没有走动，换另一个鼠标键重试…")
			if ok, reason := clickClientPoint(j, hwnd, gx+p[0], gy+p[1], other); !ok {
				return fail(reason)
			}
			nx, ny, changed, ok = waitCoordsChange(j, v, prevX, prevY, calibProbeWaitMs)
			if !ok {
				return fail("探针后读不到坐标，检查游戏是否切走/被遮挡")
			}
			if !changed {
				return fail("点击后角色没有移动（左键、右键都试过）：把角色移到开阔地面（远离墙、水、NPC、怪物）再校准")
			}
			walkBtn = other
			slogf("移动校准：左键没走动，改记右键为走位键")
		}
		got[i] = [2]float64{float64(nx - x0), float64(ny - y0)}
		prevX, prevY = nx, ny
	}

	// delta_i = c_i - c_{i-1}：每次点击单独造成的坐标变化
	delta1 := got[0]
	delta2 := [2]float64{got[1][0] - got[0][0], got[1][1] - got[0][1]}
	delta3 := [2]float64{got[2][0] - got[1][0], got[2][1] - got[1][1]}
	// T = D * U^-1：D 的两列是 (delta1-delta2)、(delta1-delta3)，U 的两列是 (P1-P2)、(P1-P3)
	d12 := [2]float64{delta1[0] - delta2[0], delta1[1] - delta2[1]}
	d13 := [2]float64{delta1[0] - delta3[0], delta1[1] - delta3[1]}

	u11 := float64(probes[0][0] - probes[1][0])
	u12 := float64(probes[0][0] - probes[2][0])
	u21 := float64(probes[0][1] - probes[1][1])
	u22 := float64(probes[0][1] - probes[2][1])
	detU := u11*u22 - u12*u21
	if math.Abs(detU) < 1e-9 {
		return fail("校准探针异常，请重试")
	}
	iu11, iu12 := u22/detU, -u12/detU
	iu21, iu22 := -u21/detU, u11/detU

	t := [4]float64{
		d12[0]*iu11 + d13[0]*iu21,
		d12[0]*iu12 + d13[0]*iu22,
		d12[1]*iu11 + d13[1]*iu21,
		d12[1]*iu12 + d13[1]*iu22,
	}
	if !matrixSane(t) {
		return fail("算出的移动比例异常：角色可能被挡住或原地打转，换个开阔位置再校准")
	}

	// q = P1 - T^-1 * delta1，锚点 = 猜测锚点 + q
	detT := matrixDet(t)
	inv := [4]float64{t[3] / detT, -t[1] / detT, -t[2] / detT, t[0] / detT}
	qx := float64(probes[0][0]) - (inv[0]*delta1[0] + inv[1]*delta1[1])
	qy := float64(probes[0][1]) - (inv[2]*delta1[0] + inv[3]*delta1[1])

	out := v
	out.Matrix = t
	out.AnchorX = float64(gx) + qx
	out.AnchorY = float64(gy) + qy
	if walkBtn == btnRight {
		out.MoveButton = "right"
	} else {
		out.MoveButton = ""
	}
	out.Calibrated = true
	j.setStatus("校准完成")
	return calibResult{vis: out.normalized()}
}

// matrixSane 每像素最多走 1.5 个坐标单位，矩阵元素不能过大，避免把识别错误当校准结果
func matrixSane(m [4]float64) bool {
	for _, x := range m {
		if math.IsNaN(x) || math.IsInf(x, 0) || math.Abs(x) > 1.5 {
			return false
		}
	}
	return math.Abs(matrixDet(m)) > 1e-6
}

// clickClientPoint 在客户区坐标处注入一次走位点击；ok=false 时 reason 说明原因
func clickClientPoint(j *calibJob, hwnd uintptr, cx, cy int32, btn clickButton) (ok bool, reason string) {
	sx, sy, convOK := clientToScreenPoint(hwnd, cx, cy)
	if !convOK {
		return false, "取不到探针的屏幕坐标"
	}
	pointerMoveTo(sx, sy)
	if !calibSleep(j, cursorSettleDelay) {
		return false, "校准被取消"
	}
	if !pointerDownAt(btn, sx, sy) {
		return false, "校准点击注入失败：" + injectFailHint()
	}
	if !calibSleep(j, moveClickHoldMs*time.Millisecond) {
		pointerUpAt(btn, sx, sy)
		return false, "校准被取消"
	}
	if !pointerUpAt(btn, sx, sy) {
		return false, "校准点击抬起失败：" + injectFailHint()
	}
	return true, ""
}

// readCoordsSettled 连续两次识别结果一致才采纳，避免切帧时读到半边数字
func readCoordsSettled(j *calibJob, v visionConfig, what string) (int32, int32, bool) {
	j.setStatus(what + "…")
	lastX, lastY := int32(-1), int32(-1)
	got := false
	for i := 0; i < 24; i++ {
		x, y, _, err := readScreenCoords(v)
		if err == nil {
			if got && x == lastX && y == lastY {
				return x, y, true
			}
			lastX, lastY, got = x, y, true
		} else {
			got = false
		}
		if !calibSleep(j, 150*time.Millisecond) {
			return 0, 0, false
		}
	}
	return 0, 0, false
}

// waitCoordsChange 点完之后等坐标变化并稳定两次
func waitCoordsChange(j *calibJob, v visionConfig, prevX, prevY int32, timeoutMs int) (int32, int32, bool, bool) {
	deadline := time.Now().Add(time.Duration(timeoutMs) * time.Millisecond)
	lastX, lastY := prevX, prevY
	gotNew := false
	for {
		if j.cancel.Load() || escapePressed() {
			return 0, 0, false, false
		}
		x, y, _, err := readScreenCoords(v)
		if err == nil {
			if x != prevX || y != prevY {
				if gotNew && x == lastX && y == lastY {
					return x, y, true, true
				}
				gotNew = true
				lastX, lastY = x, y
			}
		}
		if time.Now().After(deadline) {
			return prevX, prevY, false, true
		}
		time.Sleep(movePollMs * time.Millisecond)
	}
}

// messageModeCanRun 消息模式且已绑定目标进程时，可以后台操作，不要求游戏在前台
func messageModeCanRun() bool {
	return inputRouteCurrent() == routeMessage && messageTargetBound()
}

// ---------- 走到坐标步骤执行 ----------

// execMove 识图闭环走位：读当前坐标 → 算点击偏移 → 点地面 → 复核，直到到位
func (r *runner) execMove(stop <-chan struct{}, st seqStep) bool {
	v := r.vision
	if v.Process == "" && v.Pid == 0 {
		r.moveFail("还没绑定游戏窗口（先在「输入方式」行点『绑定窗口』）")
		return false
	}
	if !v.regionReady() || len(v.Glyphs) == 0 {
		r.moveFail("坐标区或字形还没准备好（先『框选坐标位置』）")
		return false
	}
	if !v.Calibrated {
		r.moveFail("还没做移动校准（按『校准移动』）")
		return false
	}
	tol := st.Param
	if tol < 0 {
		tol = 0
	}
	tol32 := int32(tol)
	if !st.hasPos() {
		r.moveFail("目标坐标无效（X/Y 未设置），先编辑这一步再运行")
		return false
	}

	curX, curY, ok := r.moveCoordsSettled(stop, v, 20)
	if !ok {
		return false
	}
	timeoutText := "不限"
	if st.MoveTimeoutSec > 0 {
		timeoutText = fmt.Sprintf("%ds", st.MoveTimeoutSec)
	}
	slogf("自动走到坐标：当前 (%d,%d) → 目标 (%d,%d)，误差±%d，超时=%s", curX, curY, st.X, st.Y, tol, timeoutText)
	startAt := time.Now()
	timeout := time.Duration(st.MoveTimeoutSec) * time.Second
	stuck := 0
	for iter := 0; ; iter++ {
		if timeout > 0 && time.Since(startAt) >= timeout {
			r.moveFail(fmt.Sprintf("超过 %d 秒仍未到达：当前 (%d,%d)，目标 (%d,%d)", st.MoveTimeoutSec, curX, curY, st.X, st.Y))
			return false
		}
		if !r.runDeadline.IsZero() && time.Now().After(r.runDeadline) {
			r.stopReason.Store(int32(limitDuration))
			return false
		}
		if code := stopCode(stop); code != guardOK {
			r.setStopReason(code)
			return false
		}
		dx := float64(st.X - curX)
		dy := float64(st.Y - curY)
		if abs32(st.X-curX) <= tol32 && abs32(st.Y-curY) <= tol32 {
			// 到位后再静置复核一次，防止惯性/相机回正后飘出误差范围
			if code := sleepGuard(stop, 400*time.Millisecond); code != guardOK {
				r.setStopReason(code)
				return false
			}
			nx, ny, ok := r.moveCoordsSettled(stop, v, 8)
			if !ok {
				return false
			}
			if abs32(st.X-nx) <= tol32 && abs32(st.Y-ny) <= tol32 {
				slogf("自动走到坐标完成：已到达 (%d,%d)", st.X, st.Y)
				r.setMoveInfo(fmt.Sprintf("已到达 (%d,%d)", st.X, st.Y))
				r.clickCnt.Add(1)
				return true
			}
			curX, curY = nx, ny
			continue
		}
		px, py, ok := v.worldToScreen(dx, dy)
		if !ok {
			r.moveFail("移动校准数据无效，请重新校准")
			return false
		}
		dist := math.Hypot(px, py)
		if dist < 6 && dist > 0 {
			px = px * 6 / dist
			py = py * 6 / dist
			dist = 6
		} else if dist > moveMaxStepPx {
			px = px * moveMaxStepPx / dist
			py = py * moveMaxStepPx / dist
			dist = moveMaxStepPx
		}
		if stuck > 0 && dist > 0 {
			// 连续没走动：沿垂直方向轮流左右偏移点击，绕过墙角 / 贴边 NPC
			perpX, perpY := -py/dist, px/dist
			jitter := float64(18 + 6*minInt(stuck, 4))
			if stuck%2 == 0 {
				jitter = -jitter
			}
			px += perpX * jitter
			py += perpY * jitter
		}
		// 每轮重新找窗口：游戏重启/换句柄后还能继续走
		hwnd, err := findProcessWindow(v.Process, v.Pid)
		if err != nil {
			r.moveFail(err.Error())
			return false
		}
		if !messageModeCanRun() && !foregroundIsWindow(hwnd) {
			r.moveFail("游戏不在前台，自动走到坐标中止（避免把点击发给别的窗口）")
			return false
		}
		cw, ch, ok := clientSize(hwnd)
		if !ok {
			r.moveFail("游戏窗口消失了")
			return false
		}
		cx := v.AnchorX + px
		cy := v.AnchorY + py
		cx = math.Max(moveMarginPx, math.Min(float64(cw-moveMarginPx), cx))
		cy = math.Max(moveMarginPx, math.Min(float64(ch-moveMarginPx), cy))
		sx, sy, ok := clientToScreenPoint(hwnd, int32(math.Round(cx)), int32(math.Round(cy)))
		if !ok {
			r.moveFail("窗口位置取不到")
			return false
		}
		r.setMoveInfo(fmt.Sprintf("当前 (%d,%d) → 目标 (%d,%d)，点击屏幕 (%d,%d)", curX, curY, st.X, st.Y, sx, sy))
		slogf("走位点击：(%d,%d) → 目标 (%d,%d)，点击屏幕 (%d,%d)", curX, curY, st.X, st.Y, sx, sy)
		pointerMoveTo(sx, sy)
		if code := sleepGuard(stop, cursorSettleDelay); code != guardOK {
			r.setStopReason(code)
			return false
		}
		walkBtn := v.moveButton()
		if !pointerDownAt(walkBtn, sx, sy) {
			r.moveFail("走位点击注入失败：" + injectFailHint())
			return false
		}
		if code := sleepGuard(stop, moveClickHoldMs*time.Millisecond); code != guardOK {
			pointerUpAt(walkBtn, sx, sy)
			r.setStopReason(code)
			return false
		}
		if !pointerUpAt(walkBtn, sx, sy) {
			r.moveFail("走位点击抬起失败：" + injectFailHint())
			return false
		}

		// 连续没走动时逐步延长等待时间，容忍网络卡顿
		waitTimeout := movePollTimeout + time.Duration(minInt(stuck, 3))*movePollTimeout
		nx, ny, changed, ok := r.waitMoveCoords(stop, v, curX, curY, waitTimeout)
		if !ok {
			return false
		}
		if !changed {
			stuck++
			note := ""
			if _, _, _, rerr := readScreenCoords(v); rerr != nil {
				note = "（识别不到坐标：" + rerr.Error() + "）"
			}
			slogf("走位未移动（第 %d 次）%s", stuck, note)
			r.setMoveInfo(fmt.Sprintf("角色暂未移动%s（第 %d 次），继续尝试：当前 (%d,%d) 目标 (%d,%d)", note, stuck, curX, curY, st.X, st.Y))
			if code := sleepGuard(stop, 300*time.Millisecond); code != guardOK {
				r.setStopReason(code)
				return false
			}
			continue
		}
		stuck = 0
		curX, curY = nx, ny
	}
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func (r *runner) setMoveInfo(s string) {
	r.moveInfo.Store(s)
}

// moveCoordsSettled 连续两次识别一致才采纳当前坐标
func (r *runner) moveCoordsSettled(stop <-chan struct{}, v visionConfig, attempts int) (int32, int32, bool) {
	lastX, lastY := int32(-1), int32(-1)
	got := false
	lastErr := ""
	for i := 0; i < attempts; i++ {
		if code := stopCode(stop); code != guardOK {
			r.setStopReason(code)
			return 0, 0, false
		}
		x, y, _, err := readScreenCoords(v)
		if err == nil {
			if got && x == lastX && y == lastY {
				return x, y, true
			}
			lastX, lastY, got = x, y, true
		} else {
			got = false
			lastErr = err.Error()
		}
		if code := sleepGuard(stop, 150*time.Millisecond); code != guardOK {
			r.setStopReason(code)
			return 0, 0, false
		}
	}
	if lastErr == "" {
		lastErr = "读不到当前坐标"
	}
	r.moveFail("自动走到坐标失败：" + lastErr)
	return 0, 0, false
}

// waitMoveCoords 点完之后等待坐标变化并稳定；changed=false 表示超时没动
func (r *runner) waitMoveCoords(stop <-chan struct{}, v visionConfig, prevX, prevY int32, timeout time.Duration) (int32, int32, bool, bool) {
	deadline := time.Now().Add(timeout)
	lastX, lastY := prevX, prevY
	gotNew := false
	for {
		if code := stopCode(stop); code != guardOK {
			r.setStopReason(code)
			return 0, 0, false, false
		}
		x, y, _, err := readScreenCoords(v)
		if err == nil {
			if x != prevX || y != prevY {
				if gotNew && x == lastX && y == lastY {
					return x, y, true, true
				}
				gotNew = true
				lastX, lastY = x, y
			}
		}
		if time.Now().After(deadline) {
			return prevX, prevY, false, true
		}
		if code := sleepGuard(stop, movePollMs*time.Millisecond); code != guardOK {
			r.setStopReason(code)
			return 0, 0, false, false
		}
	}
}
