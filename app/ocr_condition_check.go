package app

import (
	"fmt"
	"image"
	"time"
)

// ---------- 连点 OCR 停止条件检查器（严格串行、依赖可注入） ----------

type ocrCheckOutcome int

const (
	ocrCheckContinue ocrCheckOutcome = iota // 未满足，继续点击
	ocrCheckMatched                         // 全部规则满足，停止连点
	ocrCheckFailed                          // 功能失败，停止连点并提示
	ocrCheckCanceled                        // 等待/截图/OCR 期间收到停止请求
)

type ocrCaptureFunc func(x, y, w, h int32) (*image.Gray, error)
type ocrRecognizeFunc func(img image.Image) ([]OCRLine, error)
type ocrLineRecognizeFunc func(img image.Image) (OCRLine, error)
type ocrSleepFunc func(stop <-chan struct{}, d time.Duration) bool

// ocrConditionPhase 用于主界面显示当前检查进行到哪一步。
type ocrConditionPhase int

const (
	ocrCondPhaseIdle ocrConditionPhase = iota
	ocrCondPhaseWaitCapture
	ocrCondPhaseCapture
	ocrCondPhaseWaitRetry
	ocrCondPhaseOCR
)

func ocrConditionPhaseLabel(p ocrConditionPhase) string {
	switch p {
	case ocrCondPhaseWaitCapture:
		return "等待截图"
	case ocrCondPhaseCapture:
		return "截图中"
	case ocrCondPhaseWaitRetry:
		return "补偿等待"
	case ocrCondPhaseOCR:
		return "识别中"
	default:
		return "检查中"
	}
}

// ocrCheckResult 是一次 Check 的完整结果。
type ocrCheckResult struct {
	Outcome  ocrCheckOutcome
	Eval     ocrConditionEval
	Reason   string // 功能失败原因（Outcome=failed 时）
	Key      string // 当前截图指纹
	OCRUsed  bool   // 本次是否真的调用了 OCR（缓存命中为 false）
	CacheHit bool
	EmptyOCR bool // OCR 正常返回但没有识别到任何文字
}

// ocrConditionChecker 每轮连点运行创建一个；配置和区域在创建时固定为快照。
type ocrConditionChecker struct {
	cfg           ocrConditionConfig
	region        ocrRegion
	capture       ocrCaptureFunc
	recognize     ocrRecognizeFunc
	recognizeLine ocrLineRecognizeFunc
	sleep         ocrSleepFunc
	cache         *ocrConditionCache
	onPhase       func(ocrConditionPhase)

	last    *verifyShot // 上一张用于变化比较的图，只保留一张
	lastKey string
}

func newOCRConditionChecker(cfg ocrConditionConfig, region ocrRegion, capture ocrCaptureFunc, recognize ocrRecognizeFunc) *ocrConditionChecker {
	ck := &ocrConditionChecker{
		cfg:       cfg.normalized(),
		region:    region,
		capture:   capture,
		recognize: recognize,
		sleep:     sleepFor,
		cache:     newOCRConditionCache(),
	}
	ck.ensureDefaults()
	return ck
}

func (ck *ocrConditionChecker) ensureDefaults() {
	if ck.capture == nil {
		ck.capture = captureScreenRect
	}
	if ck.recognize == nil {
		ck.recognize = OCRRecognizeImage
	}
	if ck.sleep == nil {
		ck.sleep = sleepFor
	}
	if ck.cache == nil {
		ck.cache = newOCRConditionCache()
	}
	if ck.region.ID == "" {
		ck.region.ID = "region"
	}
}

func (ck *ocrConditionChecker) reportPhase(p ocrConditionPhase) {
	if ck != nil && ck.onPhase != nil {
		ck.onPhase(p)
	}
}

// reset 清空基线和 OCR 缓存（手动停止 / 重新开始时调用）。
func (ck *ocrConditionChecker) reset() {
	if ck == nil {
		return
	}
	if ck.cache != nil {
		ck.cache.clear()
	}
	ck.last = nil
	ck.lastKey = ""
}

func ocrCheckStopped(stop <-chan struct{}) bool {
	if stop == nil {
		return false
	}
	select {
	case <-stop:
		return true
	default:
		return false
	}
}

func ocrCheckCanceledResult() ocrCheckResult {
	return ocrCheckResult{Outcome: ocrCheckCanceled}
}

// ocrConditionImageBlank 判断截图是否为纯色 / 近纯色无效帧（与校验区的 notBlank 判定一致，
// 但不依赖 Windows 专用截图文件，保证跨平台编译）。
func ocrConditionImageBlank(img *image.Gray) bool {
	if img == nil || len(img.Pix) == 0 {
		return true
	}
	lo, hi := uint8(255), uint8(0)
	for _, v := range img.Pix {
		if v < lo {
			lo = v
		}
		if v > hi {
			hi = v
		}
	}
	return int(hi)-int(lo) < 6
}

// ocrConditionShotFromGray 把截图灰度图转成 verifyShot，并校验尺寸与内容。
func ocrConditionShotFromGray(img *image.Gray, w, h int32) (*verifyShot, error) {
	if img == nil {
		return nil, fmt.Errorf("截图失败：没有返回图像")
	}
	if w < 4 || h < 4 {
		return nil, fmt.Errorf("截图失败：区域尺寸太小（%d×%d）", w, h)
	}
	b := img.Bounds()
	if b.Dx() != int(w) || b.Dy() != int(h) {
		return nil, fmt.Errorf("截图失败：尺寸异常 %d×%d（期望 %d×%d）", b.Dx(), b.Dy(), w, h)
	}
	shot := &verifyShot{w: w, h: h}
	shot.pix = make([]byte, 0, int(w)*int(h))
	for y := 0; y < int(h); y++ {
		off := img.PixOffset(b.Min.X, b.Min.Y+y)
		row := img.Pix[off : off+int(w)]
		shot.pix = append(shot.pix, row...)
	}
	if len(shot.pix) == 0 {
		return nil, fmt.Errorf("截图失败：图像为空")
	}
	return shot, nil
}

// ocrConditionGrayFromShot 把 verifyShot 还原成灰度图交给 OCR（Recognize 只读）。
func ocrConditionGrayFromShot(shot *verifyShot) *image.Gray {
	if shot == nil || shot.w <= 0 || shot.h <= 0 {
		return nil
	}
	img := image.NewGray(image.Rect(0, 0, int(shot.w), int(shot.h)))
	if img.Stride == int(shot.w) && len(img.Pix) == len(shot.pix) {
		copy(img.Pix, shot.pix)
		return img
	}
	for y := 0; y < int(shot.h); y++ {
		src := shot.pix[y*int(shot.w) : (y+1)*int(shot.w)]
		dst := img.Pix[y*img.Stride:]
		copy(dst[:int(shot.w)], src)
	}
	return img
}

type ocrConditionFrame struct {
	shot *verifyShot
	key  string
}

// captureFrame 单次截图；错误、纯色帧、尺寸异常都算截图失败。
func (ck *ocrConditionChecker) captureFrame() (*ocrConditionFrame, error) {
	img, err := ck.capture(ck.region.X, ck.region.Y, ck.region.W, ck.region.H)
	if err != nil {
		return nil, fmt.Errorf("截图失败：%v", err)
	}
	if img == nil {
		return nil, fmt.Errorf("截图失败：没有返回图像")
	}
	shot, err := ocrConditionShotFromGray(img, ck.region.W, ck.region.H)
	if err != nil {
		return nil, err
	}
	if ocrConditionImageBlank(img) {
		return nil, fmt.Errorf("截图是纯色帧（无效画面）")
	}
	return &ocrConditionFrame{
		shot: shot,
		key:  ocrConditionFingerprint(ck.region.ID, shot),
	}, nil
}

// captureWithRetry 截图失败（含纯色帧）立即重试一次；仍失败或用户停止则返回对应结果。
func (ck *ocrConditionChecker) captureWithRetry(stop <-chan struct{}) (*ocrConditionFrame, *ocrCheckResult) {
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		if ocrCheckStopped(stop) {
			res := ocrCheckCanceledResult()
			return nil, &res
		}
		frame, err := ck.captureFrame()
		if err == nil {
			return frame, nil
		}
		lastErr = err
	}
	if ocrCheckStopped(stop) {
		res := ocrCheckCanceledResult()
		return nil, &res
	}
	res := ocrCheckResult{
		Outcome: ocrCheckFailed,
		Reason:  fmt.Sprintf("连续两次截图失败：%v", lastErr),
	}
	return nil, &res
}

// recognizeAndEvaluate 查缓存或调用 OCR，重建视觉行并评估规则；成功后更新基线。
func (ck *ocrConditionChecker) recognizeAndEvaluate(stop <-chan struct{}, frame *ocrConditionFrame) ocrCheckResult {
	if ocrCheckStopped(stop) {
		return ocrCheckCanceledResult()
	}
	if frame == nil || frame.shot == nil {
		return ocrCheckResult{Outcome: ocrCheckFailed, Reason: "截图数据无效"}
	}

	ck.reportPhase(ocrCondPhaseOCR)
	var cached ocrConditionCached
	cacheHit := false
	if val, ok := ck.cache.get(frame.key); ok {
		cached = val
		cacheHit = true
	} else {
		img := ocrConditionGrayFromShot(frame.shot)
		if img == nil {
			return ocrCheckResult{Outcome: ocrCheckFailed, Reason: "截图数据无效", Key: frame.key}
		}
		raw, err := ck.recognize(img)
		if err != nil {
			if ocrCheckStopped(stop) {
				return ocrCheckResult{Outcome: ocrCheckCanceled, Key: frame.key, OCRUsed: true}
			}
			return ocrCheckResult{
				Outcome: ocrCheckFailed,
				Reason:  fmt.Sprintf("OCR 识别失败：%v", err),
				Key:     frame.key,
				OCRUsed: true,
			}
		}
		if ocrCheckStopped(stop) {
			// OCR 调用不可中断；返回后停止请求已到，不应用本次结果。
			return ocrCheckResult{Outcome: ocrCheckCanceled, Key: frame.key, OCRUsed: true}
		}
		lines := ocrBuildVisualLines(raw)
		lines = ocrSupplementVisualLines(img, lines, ck.cfg.Rules, ck.recognizeLine)
		cached = ocrConditionCached{
			raw:   append([]OCRLine(nil), raw...),
			lines: lines,
		}
		ck.cache.put(frame.key, cached)
	}

	eval := ocrEvaluateVisualLines(cached.lines, ck.cfg.Rules)
	ck.last = frame.shot
	ck.lastKey = frame.key

	if ocrCheckStopped(stop) {
		return ocrCheckResult{
			Outcome:  ocrCheckCanceled,
			Eval:     eval,
			Key:      frame.key,
			OCRUsed:  !cacheHit,
			CacheHit: cacheHit,
		}
	}
	outcome := ocrCheckContinue
	if eval.Matched {
		outcome = ocrCheckMatched
	}
	return ocrCheckResult{
		Outcome:  outcome,
		Eval:     eval,
		Key:      frame.key,
		OCRUsed:  !cacheHit,
		CacheHit: cacheHit,
		EmptyOCR: len(cached.raw) == 0,
	}
}

// Check 执行一次严格串行的条件检查：
// 等待点击后截图延迟 → 截图 → 与上一张比较 → 未变化则补偿等待再补拍 →
// 指纹缓存 / OCR → 规则评估。
func (ck *ocrConditionChecker) Check(stop <-chan struct{}) ocrCheckResult {
	if ck == nil {
		return ocrCheckResult{Outcome: ocrCheckFailed, Reason: "OCR 条件检查器未初始化"}
	}
	ck.ensureDefaults()
	if ocrCheckStopped(stop) {
		return ocrCheckCanceledResult()
	}

	// 1. 点击后截图延迟（可被 stop 打断）
	ck.reportPhase(ocrCondPhaseWaitCapture)
	if !ck.sleep(stop, time.Duration(ck.cfg.CaptureDelayMs)*time.Millisecond) || ocrCheckStopped(stop) {
		return ocrCheckCanceledResult()
	}

	// 2. 截取当前区域（失败重试一次）
	ck.reportPhase(ocrCondPhaseCapture)
	frame, failRes := ck.captureWithRetry(stop)
	if failRes != nil {
		return *failRes
	}

	// 3. 首次检查直接识别作为基线
	if ck.last == nil {
		return ck.recognizeAndEvaluate(stop, frame)
	}

	// 4/5. 与上一张检查图比较；有变化立即识别，不做稳定等待
	if verifyShotChanged(ck.last, frame.shot) {
		return ck.recognizeAndEvaluate(stop, frame)
	}

	// 6. 没变化：等待补偿延迟后补拍一次（可被 stop 打断）
	ck.reportPhase(ocrCondPhaseWaitRetry)
	if !ck.sleep(stop, time.Duration(ck.cfg.RetryDelayMs)*time.Millisecond) || ocrCheckStopped(stop) {
		return ocrCheckCanceledResult()
	}

	// 7/8. 补拍；与 current 指纹相同会命中缓存，不再重复 OCR
	ck.reportPhase(ocrCondPhaseCapture)
	frame2, failRes := ck.captureWithRetry(stop)
	if failRes != nil {
		return *failRes
	}
	return ck.recognizeAndEvaluate(stop, frame2)
}
