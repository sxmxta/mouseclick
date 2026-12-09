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

// verifyShotChanged 两帧差异是否达到“生效”阈值
func verifyShotChanged(a, b *verifyShot) bool {
	if a == nil || b == nil || a.w != b.w || a.h != b.h || len(a.pix) == 0 || len(a.pix) != len(b.pix) {
		return false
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
	return float64(diff)/float64(len(a.pix)) >= verifyMinRatio
}

// waitVerifyChanged 执行后轮询校验区，画面出现足够变化返回 changed=true；
// ok=false 表示被停止 / Esc 急停
func (r *runner) waitVerifyChanged(stop <-chan struct{}, st seqStep, base *verifyShot) (changed bool, ok bool) {
	deadline := time.Now().Add(verifyTimeout)
	for {
		if code := stopCode(stop); code != guardOK {
			r.setStopReason(code)
			return false, false
		}
		if cur, err := grabVerifyShot(st); err == nil && verifyShotChanged(base, cur) {
			return true, true
		}
		if time.Now().After(deadline) {
			return false, true
		}
		if code := sleepGuard(stop, verifyPollMs*time.Millisecond); code != guardOK {
			r.setStopReason(code)
			return false, false
		}
	}
}
