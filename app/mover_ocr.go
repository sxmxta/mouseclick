package app

import (
	"fmt"
	"math"
	"time"
)

// moveOCRWaitTimeout 点击后等待坐标开始变化的上限；像素轮询能快速发现移动，
// 不需要像“每拍 OCR”那样等满 6 秒。
const moveOCRWaitTimeout = 2600 * time.Millisecond

// execMoveOCR 是 OCR 坐标模式下的点击走位：
// 读坐标 → 点击目标方向上的一个点 → 等坐标变化 → 重新计算，直到进入误差范围。
// 不依赖“按住鼠标连续推光标”，更适合点击寻路的游戏；每一步都由 OCR 复核。
func (r *runner) execMoveOCR(stop <-chan struct{}, st seqStep, v visionConfig) bool {
	if v.Process == "" && v.Pid == 0 {
		r.moveFail("还没绑定游戏窗口（先在「输入方式」行点『绑定窗口』）")
		return false
	}
	if !v.regionReady() {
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
	var blockedUntil [8]time.Time // 本次运行内“点了不走”的方向冷却，避免反复撞墙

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

		aimX, aimY := dx, dy
		attemptIdx := ocrDirectionIndex(dx, dy)
		if stuck > 0 {
			// 连续没走动：在游戏坐标空间里按 +45°/-45° 交替向外挑一个
			// 近期没被挡住的方向点击，绕过墙角/贴边 NPC。
			aimX, aimY, attemptIdx = ocrEscapeAim(dx, dy, &blockedUntil, attemptIdx)
		}
		px, py, okw := v.worldToScreen(aimX, aimY)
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

		nx, ny, changed, okc := r.waitOCRMoveCoords(stop, v, curX, curY, moveOCRWaitTimeout)
		if !okc {
			return false
		}
		if !changed {
			blockedUntil[attemptIdx] = time.Now().Add(5 * time.Second)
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
		blockedUntil = [8]time.Time{} // 走动成功：清空障碍方向记忆
	}
}

// waitOCRMoveCoords 点击后先轮询坐标区像素（不跑 OCR）：画面开始变化并稳定下来后
// 只识别一次。画面一直抖动时最多每 900ms 兜底识别一次，避免每拍都跑模型。
func (r *runner) waitOCRMoveCoords(stop <-chan struct{}, v visionConfig, prevX, prevY int32, timeout time.Duration) (x, y int32, changed, ok bool) {
	startAt := time.Now()
	deadline := startAt.Add(timeout)
	start, err := captureCoordsImage(v)
	if err != nil {
		return prevX, prevY, false, true
	}
	// 点击后角色可能已经走了一段：首帧优先复用指纹缓存判读一次（画面没变时命中缓存，
	// 不会真的跑模型），避免把“已经变化”的坐标当成基线而漏掉移动。
	if nx, ny, _, rerr := recognizeCoordsOCRImage(start, v); rerr == nil && (nx != prevX || ny != prevY) {
		return nx, ny, true, true
	}
	startKey := ocrCoordFingerprint(start, v)
	lastKey := startKey
	stable := 0
	moved := false
	lastAttempt := startAt
	for {
		if code := stopCode(stop); code != guardOK {
			r.setStopReason(code)
			return 0, 0, false, false
		}
		img, err := captureCoordsImage(v)
		if err == nil {
			key := ocrCoordFingerprint(img, v)
			if key != startKey {
				moved = true
			}
			if moved {
				if key == lastKey {
					stable++
				} else {
					stable = 0
				}
				lastKey = key
				settled := stable >= 1 && time.Since(lastAttempt) >= 150*time.Millisecond
				unstableDue := time.Since(lastAttempt) >= 900*time.Millisecond
				if settled || unstableDue {
					lastAttempt = time.Now()
					nx, ny, _, rerr := recognizeCoordsOCRImage(img, v)
					if rerr == nil {
						if nx != prevX || ny != prevY {
							return nx, ny, true, true
						}
						// 画面变了但坐标没变：以当前帧为新基线，等下一次变化。
						startKey = key
						moved = false
						stable = 0
					}
				}
			}
		}
		if time.Now().After(deadline) {
			// 超时前再兜底判读一次：坐标可能在首帧之前就已经变了。
			if img, err := captureCoordsImage(v); err == nil {
				if nx, ny, _, rerr := recognizeCoordsOCRImage(img, v); rerr == nil && (nx != prevX || ny != prevY) {
					return nx, ny, true, true
				}
			}
			return prevX, prevY, false, true
		}
		if code := sleepGuard(stop, 40*time.Millisecond); code != guardOK {
			r.setStopReason(code)
			return 0, 0, false, false
		}
	}
}

// ocrDirectionIndex 把游戏坐标方向量化成 0..7（0=右，顺时针每档 45°）。
func ocrDirectionIndex(dx, dy float64) int {
	idx := int(math.Round(math.Atan2(dy, dx) / (math.Pi / 4)))
	return ((idx % 8) + 8) % 8
}

// ocrEscapeAim 在游戏坐标空间里选绕行方向：先 ±45°、再 ±90°…向外，
// 跳过 5 秒内试过且没走动的方向；8 个方向都在冷却时清空记忆重新开始。
func ocrEscapeAim(dx, dy float64, blocked *[8]time.Time, base int) (ax, ay float64, idx int) {
	length := math.Hypot(dx, dy)
	if length < 1e-6 {
		return dx, dy, base
	}
	now := time.Now()
	for _, off := range moveEscapeOrder {
		i := ((base+off)%8 + 8) % 8
		if blocked[i].After(now) {
			continue
		}
		ang := float64(i) * (math.Pi / 4)
		return math.Cos(ang) * length, math.Sin(ang) * length, i
	}
	*blocked = [8]time.Time{}
	i := ((base+1)%8 + 8) % 8
	ang := float64(i) * (math.Pi / 4)
	return math.Cos(ang) * length, math.Sin(ang) * length, i
}
