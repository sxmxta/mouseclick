package app

import (
	"fmt"
	"image"
	"time"
)

// ---------- 连点 OCR 停止条件检查器（严格串行、依赖可注入） ----------

type ocrCheckOutcome int

const (
	ocrCheckContinue   ocrCheckOutcome = iota // 未满足，继续点击
	ocrCheckMatched                           // 全部规则满足，停止连点
	ocrCheckFailed                            // 功能失败，停止连点并提示
	ocrCheckNoResponse                        // 点击后超时画面仍无变化（由连点循环决定重试/停止）
	ocrCheckCanceled                          // 等待/截图/OCR 期间收到停止请求
)

type ocrCaptureFunc func(x, y, w, h int32) (*image.Gray, error)
type ocrRecognizeFunc func(img image.Image) ([]OCRLine, error)
type ocrLineRecognizeFunc func(img image.Image) (OCRLine, error)
type ocrSleepFunc func(stop <-chan struct{}, d time.Duration) bool

// ocrConditionPhase 用于主界面显示当前检查进行到哪一步。
type ocrConditionPhase int

const (
	ocrCondPhaseIdle ocrConditionPhase = iota
	ocrCondPhaseCapture
	ocrCondPhaseWaitChange
	ocrCondPhaseWaitRetry
	ocrCondPhaseOCR
)

func ocrConditionPhaseLabel(p ocrConditionPhase) string {
	switch p {
	case ocrCondPhaseCapture:
		return "截图中"
	case ocrCondPhaseWaitChange:
		return "等待画面变化"
	case ocrCondPhaseWaitRetry:
		return "等待稳定"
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

	// 以下时序只使用内置默认值（测试可缩短）；如需调整行为直接改常量即可。
	responseTimeout time.Duration // 点击后等待画面变化的上限
	pollInterval    time.Duration // 等待画面变化/稳定的轮询间隔
	stableMax       time.Duration // 画面一直抖动时最多等多久再做 OCR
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
	if ck.responseTimeout <= 0 {
		ck.responseTimeout = 5 * time.Second
	}
	if ck.pollInterval <= 0 {
		ck.pollInterval = 50 * time.Millisecond
	}
	if ck.stableMax <= 0 {
		ck.stableMax = 1500 * time.Millisecond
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
// 点击完成后立即截图 → 等待画面变化（默认最多 5 秒）→
// 等待画面稳定（连续 RetryDelayMs 无变化）→ 指纹缓存 / OCR → 规则评估。
func (ck *ocrConditionChecker) Check(stop <-chan struct{}) ocrCheckResult {
	if ck == nil {
		return ocrCheckResult{Outcome: ocrCheckFailed, Reason: "OCR 条件检查器未初始化"}
	}
	ck.ensureDefaults()
	if ocrCheckStopped(stop) {
		return ocrCheckCanceledResult()
	}

	// 1. 点击完成后立即截取当前区域（失败重试一次）
	ck.reportPhase(ocrCondPhaseCapture)
	frame, failRes := ck.captureWithRetry(stop)
	if failRes != nil {
		return *failRes
	}

	// 2. 首次检查直接识别作为基线
	if ck.last == nil {
		return ck.recognizeAndEvaluate(stop, frame)
	}

	// 3. 与上一张检查图比较；没变化就等服务器/客户端更新，最多 responseTimeout。
	//    等待期间只截图并比较指纹，不跑 OCR，也不允许连点循环发下一次点击。
	baselineKey := ck.lastKey
	if frame.key == baselineKey {
		ck.reportPhase(ocrCondPhaseWaitChange)
		deadline := time.Now().Add(ck.responseTimeout)
		for {
			if !ck.sleep(stop, ck.pollInterval) || ocrCheckStopped(stop) {
				return ocrCheckCanceledResult()
			}
			next, failRes := ck.captureWithRetry(stop)
			if failRes != nil {
				return *failRes
			}
			if next.key != baselineKey {
				frame = next
				break
			}
			if !time.Now().Before(deadline) {
				return ocrCheckResult{
					Outcome: ocrCheckNoResponse,
					Key:     frame.key,
					Reason:  fmt.Sprintf("点击后 %.1f 秒画面仍无变化：服务器可能卡顿或点击未生效", ck.responseTimeout.Seconds()),
				}
			}
		}
	}

	// 4. 画面变化后等稳定：连续 RetryDelayMs 指纹不变再 OCR；一直抖动则 stableMax 后兜底识别。
	return ck.waitStableAndRecognize(stop, frame)
}

func (ck *ocrConditionChecker) waitStableAndRecognize(stop <-chan struct{}, frame *ocrConditionFrame) ocrCheckResult {
	ck.reportPhase(ocrCondPhaseWaitRetry)
	quiet := time.Duration(ck.cfg.RetryDelayMs) * time.Millisecond
	if quiet < ck.pollInterval*2 {
		quiet = ck.pollInterval * 2
	}
	start := time.Now()
	stableSince := start
	lastKey := frame.key
	for {
		if !ck.sleep(stop, ck.pollInterval) || ocrCheckStopped(stop) {
			return ocrCheckCanceledResult()
		}
		next, failRes := ck.captureWithRetry(stop)
		if failRes != nil {
			return *failRes
		}
		now := time.Now()
		if next.key != lastKey {
			lastKey = next.key
			frame = next
			stableSince = now
		} else if now.Sub(stableSince) >= quiet {
			return ck.recognizeAndEvaluate(stop, frame)
		}
		if now.Sub(start) >= ck.stableMax {
			return ck.recognizeAndEvaluate(stop, frame)
		}
	}
}
