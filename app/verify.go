package app

import (
	"fmt"
	"time"
)

// 画面校验：步骤执行前后对比校验区截图，变化超过阈值才算“动作生效”
const (
	verifyTimeout   = 1200 * time.Millisecond // 执行后等待画面反应的最长时间
	verifyPollMs    = 150                     // 轮询间隔
	verifyPixelDiff = 24                      // 单像素灰度差超过该值算变化
	verifyMinRatio  = 0.02                    // 变化像素占比超过 2% 判为生效
	// 小区域小笔迹的现实场景：画图里一个点可能只有 2×2 像素，占比不到 2%。
	// 绝对变化像素够多且占比不低于 0.1% 也算生效（大区域仍需 2%，防止零星噪点误判）。
	verifyTinyRatio = 0.001
	verifyMinCount  = 4
)

// verifyShot 校验区的一帧灰度快照
type verifyShot struct {
	w, h int32
	pix  []byte
}

func grabVerifyShot(st seqStep) (*verifyShot, error) {
	if st.VerifyW < 4 || st.VerifyH < 4 {
		return nil, fmt.Errorf("还没框选校验区（点「框选校验区」）")
	}
	img, err := captureScreenRect(st.VerifyX, st.VerifyY, st.VerifyW, st.VerifyH)
	if err != nil {
		return nil, err
	}
	shot := &verifyShot{w: int32(img.Rect.Dx()), h: int32(img.Rect.Dy())}
	shot.pix = make([]byte, 0, shot.w*shot.h)
	for y := int32(0); y < shot.h; y++ {
		row := img.Pix[int(y)*img.Stride:]
		shot.pix = append(shot.pix, row[:shot.w]...)
	}
	if len(shot.pix) == 0 {
		return nil, fmt.Errorf("校验区为空")
	}
	return shot, nil
}

// verifyShotDiff 返回变化像素数与占比
func verifyShotDiff(a, b *verifyShot) (int, float64) {
	if a == nil || b == nil || a.w != b.w || a.h != b.h || len(a.pix) == 0 || len(a.pix) != len(b.pix) {
		return 0, 0
	}
	diff := 0
	for i := range a.pix {
		d := int(a.pix[i]) - int(b.pix[i])
		if d < 0 {
			d = -d
		}
		if d > verifyPixelDiff {
			diff++
		}
	}
	return diff, float64(diff) / float64(len(a.pix))
}

// verifyShotChanged 两帧差异是否达到“生效”阈值
func verifyShotChanged(a, b *verifyShot) bool {
	diff, ratio := verifyShotDiff(a, b)
	return ratio >= verifyMinRatio || (diff >= verifyMinCount && ratio >= verifyTinyRatio)
}

// waitVerifyChanged 执行后轮询校验区，画面出现足够变化返回 changed=true；
// ok=false 表示被停止 / Esc 急停。errMsg 非空表示始终截不到图（应直接失败而不是当作“无变化”）。
func (r *runner) waitVerifyChanged(stop <-chan struct{}, st seqStep, base *verifyShot) (changed bool, ok bool, errMsg string) {
	deadline := time.Now().Add(verifyTimeout)
	success := 0
	lastErr := ""
	for {
		if code := stopCode(stop); code != guardOK {
			r.setStopReason(code)
			return false, false, ""
		}
		cur, err := grabVerifyShot(st)
		if err == nil {
			success++
			diff, ratio := verifyShotDiff(base, cur)
			if ratio >= verifyMinRatio || (diff >= verifyMinCount && ratio >= verifyTinyRatio) {
				if ratio < verifyMinRatio {
					// 小区域小笔迹：复核一次，排除光标闪烁/瞬态动画造成的假通过
					if code := sleepGuard(stop, 120*time.Millisecond); code != guardOK {
						r.setStopReason(code)
						return false, false, ""
					}
					if again, e2 := grabVerifyShot(st); e2 == nil && verifyShotChanged(base, again) {
						return true, true, ""
					}
				} else {
					return true, true, ""
				}
			}
		} else {
			lastErr = err.Error()
		}
		if time.Now().After(deadline) {
			if success == 0 && lastErr != "" {
				return false, true, "校验区截图失败：" + lastErr
			}
			return false, true, ""
		}
		if code := sleepGuard(stop, verifyPollMs*time.Millisecond); code != guardOK {
			r.setStopReason(code)
			return false, false, ""
		}
	}
}
