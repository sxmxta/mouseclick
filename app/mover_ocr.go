package app

import (
	"fmt"
	"math"
	"time"
)

// execMoveOCR 是 OCR 坐标模式下的点击走位：
// 读坐标 → 点击目标方向上的一个点 → 等坐标变化 → 重新计算，直到进入误差范围。
// 不依赖“按住鼠标连续推光标”，更适合点击寻路的游戏；每一步都由 OCR 复核。
func (r *runner) execMoveOCR(stop <-chan struct{}, st seqStep, v visionConfig) bool {
	if v.Process == "" && v.Pid == 0 {
		r.moveFail("还没绑定游戏窗口（先在「输入方式」行点『绑定窗口』）")
		return false
	}
	if !v.coordsReady() {
		r.moveFail("坐标区还没准备好（先「框选坐标位置」）")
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
	tol := st.Param
	if tol < 0 {
		tol = 0
	}
	tol32 := int32(tol)

	curX, curY, ok := r.moveCoordsSettled(stop, v, 16)
	if !ok {
		return false
	}
	timeoutText := "不限"
	if st.MoveTimeoutSec > 0 {
		timeoutText = fmt.Sprintf("%ds", st.MoveTimeoutSec)
	}
	slogf("自动走到坐标（OCR 点击）：当前 (%d,%d) → 目标 (%d,%d)，误差±%d，超时=%s",
		curX, curY, st.X, st.Y, tol, timeoutText)
	startAt := time.Now()
	timeout := time.Duration(st.MoveTimeoutSec) * time.Second

	var hwnd uintptr
	var cw, ch int32
	stuck := 0
	bestDist := math.Inf(1)
	bestSame := 0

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
		if iter%4 == 0 || hwnd == 0 {
			h, err := findProcessWindow(v.Process, v.Pid)
			if err != nil {
				r.moveFail(err.Error())
				return false
			}
			hwnd = h
			w, hh, okc := clientSize(hwnd)
			if !okc {
				r.moveFail("游戏窗口消失了")
				return false
			}
			cw, ch = w, hh
		}
		if !messageModeCanRun() && !foregroundIsWindow(hwnd) {
			r.moveFail("游戏不在前台，自动走到坐标中止（避免把点击发给别的窗口）")
			return false
		}

		dx := float64(st.X - curX)
		dy := float64(st.Y - curY)
		if abs32(st.X-curX) <= tol32 && abs32(st.Y-curY) <= tol32 {
			if code := sleepGuard(stop, 600*time.Millisecond); code != guardOK {
				r.setStopReason(code)
				return false
			}
			nx, ny, okc := r.moveCoordsSettled(stop, v, 10)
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
			continue
		}

		px, py, okw := v.worldToScreen(dx, dy)
		if !okw {
			r.moveFail("移动校准数据无效，请重新校准")
			return false
		}
		dist := math.Hypot(px, py)
		if dist < 6 {
			if dist <= 0 {
				px, py, dist = 6, 0, 6
			} else {
				px, py = px*6/dist, py*6/dist
				dist = 6
			}
		} else if dist > moveMaxStepPx {
			px, py = px*moveMaxStepPx/dist, py*moveMaxStepPx/dist
			dist = moveMaxStepPx
		}
		if stuck > 0 {
			// 连续没走动：左右交替偏转点击方向，绕过墙角/贴边 NPC
			ang := math.Atan2(py, px)
			sign := 1.0
			if stuck%2 == 0 {
				sign = -1
			}
			ang += sign * math.Min(0.9, 0.3+0.15*float64(stuck))
			px, py = math.Cos(ang)*dist, math.Sin(ang)*dist
		}
		cx := v.AnchorX + px
		cy := v.AnchorY + py
		cx = math.Max(moveMarginPx, math.Min(float64(cw-moveMarginPx), cx))
		cy = math.Max(moveMarginPx, math.Min(float64(ch-moveMarginPx), cy))
		sx, sy, okc := clientToScreenPoint(hwnd, int32(math.Round(cx)), int32(math.Round(cy)))
		if !okc {
			r.moveFail("窗口位置取不到")
			return false
		}
		r.setMoveInfo(fmt.Sprintf("OCR 走位：当前 (%d,%d) → 目标 (%d,%d)", curX, curY, st.X, st.Y))
		slogf("OCR 走位点击：(%d,%d) → (%d,%d)，点击屏幕 (%d,%d)", curX, curY, st.X, st.Y, sx, sy)
		pointerMoveTo(sx, sy)
		if code := sleepGuard(stop, cursorSettleDelay); code != guardOK {
			r.setStopReason(code)
			return false
		}
		btn := v.moveButton()
		if !pointerDownAt(btn, sx, sy) {
			r.moveFail("走位点击注入失败：" + injectFailHint())
			return false
		}
		holdMs := moveClickHoldMs
		if stuck > 0 {
			// 点击寻路没反应时，逐步延长按住时间，兼容“按住才走”的客户端；
			// 坐标闭环会在下一轮重新判断方向，不会一直按住跑偏。
			holdMs = 250 + 150*minInt(stuck, 3)
			slogf("OCR 走位：连续未移动，本次按住 %d ms 尝试推进", holdMs)
		}
		if code := sleepGuard(stop, time.Duration(holdMs)*time.Millisecond); code != guardOK {
			pointerUpAt(btn, sx, sy)
			r.setStopReason(code)
			return false
		}
		if !pointerUpAt(btn, sx, sy) {
			r.moveFail("走位点击抬起失败：" + injectFailHint())
			return false
		}

		nx, ny, changed, okc := r.waitOCRMoveCoords(stop, v, curX, curY, movePollTimeout+1500*time.Millisecond)
		if !okc {
			return false
		}
		if !changed {
			stuck++
			slogf("OCR 走位未移动（第 %d 次）：当前 (%d,%d) 目标 (%d,%d)", stuck, curX, curY, st.X, st.Y)
			r.setMoveInfo(fmt.Sprintf("角色暂未移动（第 %d 次），继续尝试：当前 (%d,%d)", stuck, curX, curY))
			if stuck >= 6 {
				r.moveFail("连续多次点击都没有移动：目标/角色可能被挡，或校准方向不对；换开阔位置重试或重新校准")
				return false
			}
			if code := sleepGuard(stop, 300*time.Millisecond); code != guardOK {
				r.setStopReason(code)
				return false
			}
			continue
		}
		newDist := math.Hypot(float64(st.X-nx), float64(st.Y-ny))
		if newDist < bestDist-0.5 {
			bestDist = newDist
			bestSame = 1
		} else {
			bestSame++
		}
		if bestSame >= 12 {
			r.moveFail("连续多次尝试都没有更靠近目标：目标周围可能被挡，或校准有偏差；可把误差改成 1 再试")
			return false
		}
		curX, curY = nx, ny
		stuck = 0
	}
}

// waitOCRMoveCoords 点击后等坐标变化；OCR 读数较慢，只要连续两次读到不同的
// 新坐标就认为已经在走，不要求角色先停稳（点击寻路时坐标会连续变化）。
func (r *runner) waitOCRMoveCoords(stop <-chan struct{}, v visionConfig, prevX, prevY int32, timeout time.Duration) (x, y int32, changed, ok bool) {
	deadline := time.Now().Add(timeout)
	gotDifferent := false
	for {
		if code := stopCode(stop); code != guardOK {
			r.setStopReason(code)
			return 0, 0, false, false
		}
		nx, ny, _, err := readScreenCoords(v)
		if err == nil {
			if nx != prevX || ny != prevY {
				if gotDifferent {
					return nx, ny, true, true
				}
				gotDifferent = true
			} else {
				gotDifferent = false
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
