package app

import (
	"fmt"
	"math"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

const (
	moveProbePx      = 110  // 校准探针相对锚点的像素偏移
	moveMaxStepPx    = 420  // 单次点击离角色锚点的最大半径（点远一点，减少来回认坐标的次数）
	moveClickHoldMs  = 40   // 走位点击按住时长
	movePollMs       = 100  // 兜底点按模式的走动轮询间隔
	moveHoldTickMs   = 120  // 按住走位：读坐标/换方向档的节拍
	moveHoldStuckMs  = 1000 // 按住后坐标多久不变就认为被挡
	moveEscapeTryMs  = 1800 // 卡住后单个方向的试走时长（够它放开跑一段）
	moveNearWaitMs   = 700  // 精确点击后盯坐标变化的最长时间（走动立即继续，不干等）
	moveRunDistUnits = 3    // 坐标差大于它用右键「跑」，否则左键「走」微调
	moveRunBackUnits = 4    // 从「走」回「跑」的滞回（坐标格），避免边界来回换键
	moveCursorAimPx  = 110  // 光标离角色身体中心约 110 像素
	moveAimLiftPx    = 24   // 准星围绕“身体中心”而不是脚点：向上抬约 24px，上下方向视觉距离才对称
	movePollTimeout  = 4500 * time.Millisecond
	moveMarginPx     = 24 // 点击点离窗口边缘的最小距离
	calibSleepChunk  = 40 * time.Millisecond
	calibProbeWaitMs = 3200
)

// moveEscapeOrder 卡住后 8 方向探测的顺序：先目标方向两侧各一档（+45°、-45°），
// 再逐档外扩。哪边通先走哪边，不用像单向绕行那样最多试满 7 个方向才轮到另一侧。
var moveEscapeOrder = [8]int{1, -1, 2, -2, 3, -3, 4, -4}

// ---------- 校准任务 ----------

type calibResult struct {
	vis visionConfig
	err string
}

// calibJob 走位校准任务：在 goroutine 里点击游戏地面测 4 个方向的坐标变化，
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

// calibrateVision 测 4 个方向（右、上、左、下）的点击位移，最小二乘解出矩阵与锚点：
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
		{0, moveProbePx},
	}
	dirNames := []string{"右", "上", "左", "下"}
	var got [4][2]float64
	prevX, prevY := x0, y0
	walkBtn := v.moveButton()
	probeWaitMs := calibProbeWaitMs
	if v.useOCR() {
		probeWaitMs = 5500 // OCR 单次识别较慢，给点击寻路留足移动+稳定时间
	}
	for i, p := range probes {
		j.setStatus(fmt.Sprintf("校准 %d/4：点击角色%s侧探针…", i+1, dirNames[i]))
		if !messageModeCanRun() && !foregroundIsWindow(hwnd) {
			return fail("校准中止：游戏不在前台，请切到游戏窗口再校准")
		}
		if ok, reason := clickClientPoint(j, hwnd, gx+p[0], gy+p[1], walkBtn); !ok {
			return fail(reason)
		}
		nx, ny, changed, ok := waitCoordsChange(j, v, prevX, prevY, probeWaitMs)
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
			nx, ny, changed, ok = waitCoordsChange(j, v, prevX, prevY, probeWaitMs)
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

	// 探针一致性：四个方向的位移应相近；某个方向明显偏小/偏大通常是被墙、
	// NPC 或水面挡住，或者点击后走了弯路。坏数据直接拒绝，别硬解矩阵。
	mags := make([]float64, len(got))
	for k := range got {
		mags[k] = math.Hypot(got[k][0], got[k][1])
	}
	sorted := append([]float64(nil), mags...)
	sort.Float64s(sorted)
	median := sorted[len(sorted)/2]
	if median < 0.5 {
		return fail("校准探针几乎没有移动：把角色移到开阔地面，远离墙/NPC/水面再校准")
	}
	for k, m := range mags {
		if m < median*0.35 || m > median*2.2 {
			return fail(fmt.Sprintf("校准探针「%s」方向位移异常（%.1f 格，其它方向约 %.1f 格）：角色可能被挡住或走了弯路，换开阔地重试", dirNames[k], m, median))
		}
	}

	// 最小二乘拟合 T：每针 d_i = T*(P_i - q)，用与第一针的差消掉 q：
	// v_k = got[k]-got[0] = T*u_k，u_k = P_k-P_0；4 针比 3 针多一路约束。
	// 锚点 q 再对每一针求一次后取平均，压低格子量化带来的锚点误差（就是
	// “某些方向光标离角色偏近/偏远”的根源）。
	var a11, a12, a22 float64
	var b11, b12, b21, b22 float64
	for k := 1; k < len(probes); k++ {
		ukx := float64(probes[k][0] - probes[0][0])
		uky := float64(probes[k][1] - probes[0][1])
		vkx := got[k][0] - got[0][0]
		vky := got[k][1] - got[0][1]
		a11 += ukx * ukx
		a12 += ukx * uky
		a22 += uky * uky
		b11 += vkx * ukx
		b12 += vkx * uky
		b21 += vky * ukx
		b22 += vky * uky
	}
	detA := a11*a22 - a12*a12
	if math.Abs(detA) < 1e-9 {
		return fail("校准探针异常，请重试")
	}
	ia11, ia12, ia21, ia22 := a22/detA, -a12/detA, -a12/detA, a11/detA
	t := [4]float64{
		b11*ia11 + b12*ia21,
		b11*ia12 + b12*ia22,
		b21*ia11 + b22*ia21,
		b21*ia12 + b22*ia22,
	}
	if !matrixSane(t) {
		return fail("算出的移动比例异常：角色可能被挡住或原地打转，换个开阔位置再校准")
	}

	// q = P_i - T^-1 * d_i（每针各求一次取平均），锚点 = 猜测锚点 + q
	detT := matrixDet(t)
	inv := [4]float64{t[3] / detT, -t[1] / detT, -t[2] / detT, t[0] / detT}
	var qx, qy float64
	for k := 0; k < len(probes); k++ {
		qx += float64(probes[k][0]) - (inv[0]*got[k][0] + inv[1]*got[k][1])
		qy += float64(probes[k][1]) - (inv[2]*got[k][0] + inv[3]*got[k][1])
	}
	qx /= float64(len(probes))
	qy /= float64(len(probes))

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

// execMove 自动走到坐标入口：真实输入用「连点走位」（不停点地面、实时纠方向，
// 不等每一段走完），消息模式用逐点模式
func (r *runner) execMove(stop <-chan struct{}, st seqStep) bool {
	v := r.vision
	if v.Process == "" && v.Pid == 0 {
		r.moveFail("还没绑定游戏窗口（先在「输入方式」行点『绑定窗口』）")
		return false
	}
	if !v.coordsReady() {
		r.moveFail("坐标区还没准备好（先『框选坐标位置』）")
		return false
	}
	if !v.Calibrated {
		r.moveFail("还没做移动校准（按『校准移动』）")
		return false
	}
	if !st.hasPos() {
		r.moveFail("目标坐标无效（X/Y 未设置），先编辑这一步再运行")
		return false
	}
	if v.useOCR() {
		return r.execMoveOCR(stop, st, v)
	}
	if inputRouteCurrent() == routeReal {
		return r.execMoveHold(stop, st, v)
	}
	return r.execMoveClick(stop, st)
}

// execMoveHold 按住走位（真实输入的唯一走位机制）：
// 坐标差 >3 格按住右键「跑」，≤3 格按住左键「走」；光标始终保持在角色周围
// 8 方向档位的约 110 像素处（围绕身体中心：脚点上方 24px），每 120ms 按最新坐标纠方向；到位松手复核。
// 全程不点按、不反复松开，只有换键/到位/卡住重试/中止时才抬键。
func (r *runner) execMoveHold(stop <-chan struct{}, st seqStep, v visionConfig) bool {
	tol := st.Param
	if tol < 0 {
		tol = 0
	}
	tol32 := int32(tol)

	curX, curY, ok0 := r.moveCoordsSettled(stop, v, 20)
	if !ok0 {
		return false
	}
	timeoutText := "不限"
	if st.MoveTimeoutSec > 0 {
		timeoutText = fmt.Sprintf("%ds", st.MoveTimeoutSec)
	}
	slogf("自动走到坐标（按住走位）：当前 (%d,%d) → 目标 (%d,%d)，误差±%d，超时=%s", curX, curY, st.X, st.Y, tol, timeoutText)
	startAt := time.Now()
	timeout := time.Duration(st.MoveTimeoutSec) * time.Second

	var hwnd uintptr
	var cw, ch int32
	held := false
	holdBtn := btnRight // 远距离默认按住右键跑
	pressCount := 0     // 按压次数（用于验证是否被中途松开）
	lowStreak := 0      // 连续两拍“3 格内”才从跑切换到走
	// 卡住时的 8 方向探测：escTrial=正在试某个方向；escActive=该方向能走、沿它继续绕；
	// escIdx=当前方向档（0=右，顺时针每档 45°）；escStep=本轮探测已试的偏移档序号
	escTrial := false
	escActive := false
	escIdx := 0
	escStep := 0
	escBase := 0 // 本轮探测的基准档（卡住时的目标方向）
	var escDeadline time.Time
	nearStalls := 0         // 目标附近连续卡住次数（走动即清零）
	clickTries := 0         // 连续精确点击后坐标没动几次（走动即清零；2 次没动就改走 8 方向探测）
	bestDist := math.Inf(1) // 走到现在离目标最近的距离（坐标格）
	bestSame := 0           // 连续多少次卡住没有刷新最近距离（绕圈=净进展为零）
	var lastSX, lastSY int32
	lastMoveAt := time.Now()
	errStreak := 0
	lastErr := ""

	release := func() bool {
		if !held {
			return true
		}
		held = false
		slogf("松开按住键（第 %d 次按压结束）", pressCount)
		if !pointerUpAt(holdBtn, lastSX, lastSY) {
			r.moveFail("走位抬起失败：" + injectFailHint())
			return false
		}
		return true
	}
	defer func() {
		if held {
			pointerUpAt(holdBtn, lastSX, lastSY)
		}
	}()

	// 在【游戏坐标空间】取 8 方向（与客户端判定一致），再经校准矩阵换算成像素摆光标：
	// 校准矩阵可能非等比（X、Y 每格像素不同），按屏幕角度取方向会偏。
	// 方向本身就是 45° 量化档，量化即平滑，不再加「保持上一档」的滞回，否则转向会迟一整档。
	// 返回屏幕像素方向角，供每拍推 4px 真实鼠标用，与准星方向严格一致。
	aimPoint := func(dxu, dyu float64) (int32, int32, float64, bool) {
		step := math.Pi / 4
		var k float64
		if escTrial || escActive {
			k = float64(escIdx) * step // 绕行：绝对方向档（坐标空间），不看目标
		} else {
			k = math.Round(math.Atan2(dyu, dxu)/step) * step
		}
		pux, puy, ok := v.worldToScreen(math.Cos(k), math.Sin(k))
		if !ok {
			return 0, 0, k, false
		}
		unitLen := math.Hypot(pux, puy)
		if unitLen < 1e-6 {
			return 0, 0, k, false
		}
		scale := moveCursorAimPx / unitLen // 光标离身体中心固定约 110 像素
		cx := v.AnchorX + pux*scale
		cy := v.AnchorY - moveAimLiftPx + puy*scale
		cx = math.Max(moveMarginPx, math.Min(float64(cw-moveMarginPx), cx))
		cy = math.Max(moveMarginPx, math.Min(float64(ch-moveMarginPx), cy))
		return int32(math.Round(cx)), int32(math.Round(cy)), math.Atan2(puy, pux), true
	}

	for iter := 0; ; iter++ {
		if timeout > 0 && time.Since(startAt) >= timeout {
			release()
			r.moveFail(fmt.Sprintf("超过 %d 秒仍未到达：当前 (%d,%d)，目标 (%d,%d)", st.MoveTimeoutSec, curX, curY, st.X, st.Y))
			return false
		}
		if !r.runDeadline.IsZero() && time.Now().After(r.runDeadline) {
			release()
			r.stopReason.Store(int32(limitDuration))
			return false
		}
		if code := stopCode(stop); code != guardOK {
			release()
			r.setStopReason(code)
			return false
		}
		if iter%8 == 0 || hwnd == 0 {
			h, err := findProcessWindow(v.Process, v.Pid)
			if err != nil {
				release()
				r.moveFail(err.Error())
				return false
			}
			hwnd = h
			w, hh, okc := clientSize(hwnd)
			if !okc {
				release()
				r.moveFail("游戏窗口消失了")
				return false
			}
			cw, ch = w, hh
		}
		// 每拍都核对前台窗口（查一次 API 很便宜）：焦点被抢后最多 1 拍（120ms）就停，
		// 不会像原来那样最长 1 秒都在往别的窗口发点击
		if !messageModeCanRun() && !foregroundIsWindow(hwnd) {
			release()
			r.moveFail("游戏不在前台，自动走到坐标中止（避免把点击发给别的窗口）")
			return false
		}
		x, y, _, err := readScreenCoords(v)
		if err == nil {
			errStreak = 0
			if x != curX || y != curY {
				curX, curY = x, y
				lastMoveAt = time.Now()
				nearStalls = 0
				clickTries = 0
				if escTrial {
					// 试探方向能走：锁定这个方向继续绕，直到它也走不动
					escTrial = false
					escActive = true
					slogf("方向 %d° 通了，沿该方向继续绕行", escIdx*45)
				}
			}
		} else {
			errStreak++
			lastErr = err.Error()
			if errStreak > 50 {
				release()
				r.moveFail(lastErr)
				return false
			}
		}
		dx := float64(st.X - curX)
		dy := float64(st.Y - curY)
		if abs32(st.X-curX) <= tol32 && abs32(st.Y-curY) <= tol32 {
			if !release() {
				return false
			}
			if code := sleepGuard(stop, 400*time.Millisecond); code != guardOK {
				r.setStopReason(code)
				return false
			}
			nx, ny, okc := r.moveCoordsSettled(stop, v, 8)
			if !okc {
				return false
			}
			if abs32(st.X-nx) <= tol32 && abs32(st.Y-ny) <= tol32 {
				slogf("自动走到坐标完成：已到达 (%d,%d)", st.X, st.Y)
				r.setMoveInfo(fmt.Sprintf("已到达 (%d,%d)", st.X, st.Y))
				r.clickCnt.Add(1)
				return true
			}
			curX, curY = nx, ny
			lastMoveAt = time.Now()
			continue
		}
		// 换键距离：X、Y 一起算（欧氏距离）。连续两拍确认才从跑切到走，
		// 避免一次误读把整段远路锁成走路；回到 4 格外立即恢复跑。
		cdist := math.Hypot(dx, dy)
		if cdist <= float64(moveRunDistUnits) {
			lowStreak++
		} else {
			lowStreak = 0
		}
		desired := btnRight
		if held && holdBtn == btnLeft {
			if cdist <= moveRunBackUnits {
				desired = btnLeft
			}
		} else if lowStreak >= 2 {
			desired = btnLeft
		}
		if held && holdBtn != desired {
			if !release() {
				return false
			}
		}
		stuck := false
		if held {
			if escTrial {
				stuck = time.Now().After(escDeadline) // 试走给足时间，超时才算不通
			} else {
				stuck = time.Since(lastMoveAt) >= moveHoldStuckMs
			}
		}
		if stuck {
			release()
			// 净进展检测：绕障碍不刷新“最近距离”说明在绕圈（净进展为零），别无限兜圈
			if cdist < bestDist-0.01 {
				bestDist = cdist
				bestSame = 1
			} else {
				bestSame++
			}
			if abs32(st.X-curX) <= 1 && abs32(st.Y-curY) <= 1 && bestSame >= 2 {
				slogf("自动走到坐标完成：已到目标附近，当前 (%d,%d)，目标 (%d,%d)（最后 1 格内视为到达）", curX, curY, st.X, st.Y)
				r.setMoveInfo(fmt.Sprintf("已到达附近 (%d,%d)", curX, curY))
				r.clickCnt.Add(1)
				return true
			}
			if bestSame >= 10 {
				r.moveFail("连续多次尝试都没有更靠近目标：目标周围可能被挡，或校准有偏差；可把这一步的误差改成 1 再试")
				return false
			}
			switch {
			case escTrial:
				// 该方向试走超时仍没动：换下一个偏移档（+45°、-45°、+90°、-90°…交替向外）
				escStep++
				if escStep >= len(moveEscapeOrder) {
					if abs32(st.X-curX) <= 1 && abs32(st.Y-curY) <= 1 {
						slogf("自动走到坐标完成：已到目标附近，当前 (%d,%d)，目标 (%d,%d)（八个方向都被挡）", curX, curY, st.X, st.Y)
						r.setMoveInfo(fmt.Sprintf("已到达附近 (%d,%d)", curX, curY))
						r.clickCnt.Add(1)
						return true
					}
					r.moveFail("八个方向都走不动：角色周围被挡住了，换个位置或挪开障碍再试")
					return false
				}
				escIdx = ((escBase+moveEscapeOrder[escStep])%8 + 8) % 8
				escDeadline = time.Now().Add(moveEscapeTryMs)
				slogf("该方向不通，改试 %d°（相对目标 %+d 档）", escIdx*45, moveEscapeOrder[escStep])
			case escActive:
				// 这条绕行路走到头了：回目标方向重新判断
				escActive = false
				slogf("绕行方向走不动了，回到目标方向")
			default:
				nearStalls++
				// 最后 3 格：贴脸时按住方向常踏不进目标格（表现为绕圈），
				// 改为精确点击收尾：直接点向目标像素（客户端会自己寻路），点完马上盯坐标变化，
				// 走动就立刻进下一拍，不用再干等 1 秒的按住卡住判定。
				// 连续两次点击都没走动就不再硬点，落到下面的 8 方向探测绕过去。
				if cdist <= float64(moveRunDistUnits) && clickTries < 2 {
					if tpx, tpy, okw := v.worldToScreen(dx, dy); okw {
						ccx := v.AnchorX + tpx
						ccy := v.AnchorY + tpy
						ccx = math.Max(moveMarginPx, math.Min(float64(cw-moveMarginPx), ccx))
						ccy = math.Max(moveMarginPx, math.Min(float64(ch-moveMarginPx), ccy))
						if sx, sy, okc := clientToScreenPoint(hwnd, int32(math.Round(ccx)), int32(math.Round(ccy))); okc {
							pointerMoveTo(sx, sy)
							if code := sleepGuard(stop, cursorSettleDelay); code != guardOK {
								r.setStopReason(code)
								return false
							}
							if pointerDownAt(btnLeft, sx, sy) {
								if code := sleepGuard(stop, moveClickHoldMs*time.Millisecond); code != guardOK {
									pointerUpAt(btnLeft, sx, sy)
									r.setStopReason(code)
									return false
								}
								if !pointerUpAt(btnLeft, sx, sy) {
									r.moveFail("精确点击抬起失败：" + injectFailHint())
									return false
								}
								slogf("目标附近精确点击：(%d,%d) → (%d,%d)，点击屏幕 (%d,%d)", curX, curY, st.X, st.Y, sx, sy)
								lastMoveAt = time.Now()
								moved := false
								waitTill := time.Now().Add(moveNearWaitMs * time.Millisecond)
								for time.Now().Before(waitTill) {
									if code := sleepGuard(stop, 100*time.Millisecond); code != guardOK {
										r.setStopReason(code)
										return false
									}
									nx, ny, _, ierr := readScreenCoords(v)
									if ierr == nil && (nx != curX || ny != curY) {
										curX, curY = nx, ny
										lastMoveAt = time.Now()
										nearStalls = 0
										clickTries = 0
										moved = true
										break
									}
								}
								if !moved {
									clickTries++
								}
								continue
							}
						}
					}
				}
				if cdist <= float64(moveRunDistUnits)+1 && nearStalls >= 3 &&
					abs32(st.X-curX) <= 1 && abs32(st.Y-curY) <= 1 {
					slogf("自动走到坐标完成：已到目标附近，当前 (%d,%d)，目标 (%d,%d)（附近被挡）", curX, curY, st.X, st.Y)
					r.setMoveInfo(fmt.Sprintf("已到达附近 (%d,%d)", curX, curY))
					r.clickCnt.Add(1)
					return true
				}
				step := math.Pi / 4
				escBase = int(math.Round(math.Atan2(dy, dx) / step))
				escStep = 0
				escIdx = ((escBase+moveEscapeOrder[0])%8 + 8) % 8
				escTrial = true
				escDeadline = time.Now().Add(moveEscapeTryMs)
				slogf("被挡住：开始 8 方向探测（±45° 两侧交替向外，每个方向最多试 1.8 秒），先试 %d°", escIdx*45)
			}
			if code := sleepGuard(stop, 150*time.Millisecond); code != guardOK {
				r.setStopReason(code)
				return false
			}
			lastMoveAt = time.Now()
			continue
		}
		mode := "跑"
		if desired == btnLeft {
			mode = "走"
		}
		cx, cy, dirK, okp := aimPoint(dx, dy)
		if !okp {
			release()
			r.moveFail("移动校准数据无效，请重新校准")
			return false
		}
		sx, sy, okc := clientToScreenPoint(hwnd, cx, cy)
		if !okc {
			release()
			r.moveFail("窗口位置取不到")
			return false
		}
		if !held {
			pointerMoveTo(sx, sy)
			if code := sleepGuard(stop, cursorSettleDelay); code != guardOK {
				r.setStopReason(code)
				return false
			}
			if !pointerDownAt(desired, sx, sy) {
				r.moveFail("走位按住失败：" + injectFailHint())
				return false
			}
			held = true
			holdBtn = desired
			pressCount++
			lastSX, lastSY = sx, sy
			lastMoveAt = time.Now()
			slogf("开始按住%s（第 %d 次）：当前 (%d,%d) → 目标 (%d,%d)", mode, pressCount, curX, curY, st.X, st.Y)
		} else {
			// 每拍先归位到 110px 准星（身体中心），再推 4px 真实鼠标移动：
			// 8 个方向的鼠标距离都稳定在 110~114px；真实输入流里是连续向前推
			setCursorPos(sx, sy)
			rdx := int32(math.Round(math.Cos(dirK) * 4))
			rdy := int32(math.Round(math.Sin(dirK) * 4))
			if rdx == 0 && rdy == 0 {
				rdx = 1
			}
			if !moveMouseRelative(rdx, rdy) {
				pointerMoveTo(sx, sy) // 注入失败才退回直接定位
			}
			lastSX, lastSY = sx, sy
		}
		r.setMoveInfo(fmt.Sprintf("按住%s#%d：当前 (%d,%d) → 目标 (%d,%d)", mode, pressCount, curX, curY, st.X, st.Y))
		if code := sleepGuard(stop, moveHoldTickMs*time.Millisecond); code != guardOK {
			release()
			r.setStopReason(code)
			return false
		}
	}
}

// execMoveClick 点按走位（消息模式）：读坐标 → 点地面 → 等变化 → 复核，直到到位
func (r *runner) execMoveClick(stop <-chan struct{}, st seqStep) bool {
	v := r.vision
	if v.Process == "" && v.Pid == 0 {
		r.moveFail("还没绑定游戏窗口（先在「输入方式」行点『绑定窗口』）")
		return false
	}
	if !v.coordsReady() {
		r.moveFail("坐标区还没准备好（先『框选坐标位置』）")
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
	r.moveFail(lastErr)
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
