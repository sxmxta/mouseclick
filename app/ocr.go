package app

import (
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// 本地通用 OCR（PP-OCRv6 ONNX，纯 Go 调用 onnxruntime.dll，不联网）。
//
// 默认模型目录为 %LOCALAPPDATA%\mouseclick\ocr（可用环境变量 MOUSECLICK_OCR_DIR 覆盖）。
// PP-OCRv6 small 的 det.onnx、rec.onnx、字典以及 ONNX Runtime 及其依赖 DLL 都内嵌在
// 程序中，首次使用时自动释放到模型目录 / 运行时目录并写入一次性初始化完成标记；
// 初始化过且文件完整时直接加载，不再重复释放或弹出提示窗口。模型目录与运行时目录中
// 的同名非空文件会优先作为外部文件覆盖。
//
// 预处理、DB 后处理与 CTC 解码逻辑参考并改写了 github.com/lib-x/ppocr-v6-go
// （Apache-2.0）及 PaddleOCR/PaddleX（Apache-2.0）的公开实现。

const (
	ocrDefaultMaxSideLen   = 960
	ocrDefaultDetThreshold = float32(0.2)
	ocrDefaultDetBoxThresh = float32(0.45)
	ocrDefaultDetUnclip    = float32(1.4)
	ocrDefaultDetMinArea   = 10
	ocrDefaultDetMinSide   = 3
	ocrDefaultRecMaxWidth  = 3200
	ocrRecHeight           = 48
	ocrModelInputName      = "x"
	ocrModelOutputName     = "fetch_name_0"
	ocrEnvDir              = "MOUSECLICK_OCR_DIR"
	ocrEnvRuntimePath      = "ONNXRUNTIME_LIB_PATH"
	ocrSetupHint           = "请确认默认缓存目录可写，或用 OCRConfig.ModelDir / RuntimePath 指定可用目录（详见 README 的“本地 OCR”章节）"
	ocrDictFileName        = "ppocrv6_dict.txt"
	ocrDetModelFileName    = "det.onnx"
	ocrRecModelFileName    = "rec.onnx"
	ocrRuntimeDLLFileName  = "onnxruntime.dll"
	ocrRecProbeWidth       = 32
)

// OCRLine 是识别出的一行文字及其位置。
// Box 使用输入图像内的局部坐标（原点为 img.Bounds().Min，Max 为开区间）。
type OCRLine struct {
	Text  string
	Score float32
	Box   image.Rectangle
}

// OCRConfig 配置本地 OCR 引擎；零值即使用默认模型目录和默认参数。
type OCRConfig struct {
	// ModelDir 是模型与字典所在目录，也是内嵌模型的释放缓存目录；空值使用
	// MOUSECLICK_OCR_DIR 或 %LOCALAPPDATA%\mouseclick\ocr。
	ModelDir string
	// DetModel / RecModel 是检测、识别 ONNX 模型路径；空值分别使用
	// ModelDir/det.onnx、ModelDir/rec.onnx，文件不存在时自动释放内嵌的
	// PP-OCRv6 small 模型。显式填写路径时不会回退到内嵌模型，文件缺失会报错。
	DetModel string
	RecModel string
	// DictPath 是识别字典路径；空值时优先使用 ModelDir/ppocrv6_dict.txt，
	// 不存在则使用内置的 PP-OCRv6 small/medium 字典（tiny 模型需显式提供自己的字典）。
	DictPath string
	// RuntimePath 是 onnxruntime.dll 路径；空值优先使用环境变量
	// ONNXRUNTIME_LIB_PATH，否则在 exe 同目录、模型目录、默认 OCR 目录等处查找，
	// 都找不到时自动释放内嵌的 ONNX Runtime 到 OCRDefaultRuntimeDir()。
	RuntimePath string
	// Threads > 0 时设置 ONNX Runtime 单算子线程数；<= 0 使用运行时默认值。
	Threads int
	// MaxSideLen 是检测输入的最长边上限，默认 960。
	MaxSideLen int
	// DetThreshold 是检测概率图二值化阈值，默认 0.2。
	DetThreshold float32
	// DetBoxThresh 是候选框内平均概率阈值，默认 0.45；设为负数关闭该过滤。
	DetBoxThresh float32
	// DetUnclipRatio 是 DB 框扩张比例，默认 1.4。
	DetUnclipRatio float32
	// DetMinBoxArea 是候选连通域最小面积（输出概率图坐标），默认 10。
	DetMinBoxArea int
	// DetMinBoxSide 是候选框最小边（输出概率图坐标），默认 3；设为负数关闭该过滤。
	DetMinBoxSide int
	// RecMaxWidth 是识别输入最大宽度，默认 3200。
	RecMaxWidth int
	// UseDirectML 为 true 时尝试给检测/识别会话附加 DirectML 执行提供器。
	// 仅当 RuntimePath 指向带 DirectML 的 ONNX Runtime 时生效；不可用时自动回退 CPU。
	UseDirectML bool
}

// OCREngine 持有检测与识别两个 ONNX Runtime 会话，可复用多次识别。
type OCREngine struct {
	cfg  OCRConfig
	dict *ocrDict
	det  *ortSession
	rec  *ortSession

	mu     sync.RWMutex
	closed bool
}

// OCRDefaultDir 返回默认本地 OCR 目录（优先 MOUSECLICK_OCR_DIR）。
func OCRDefaultDir() string {
	if d := strings.TrimSpace(os.Getenv(ocrEnvDir)); d != "" {
		return filepath.Clean(d)
	}
	return filepath.Join(appDataDir(), "ocr")
}

// OCRDefaultRuntimeDir 返回内嵌 ONNX Runtime 的默认释放目录：
// %LOCALAPPDATA%\mouseclick\runtime。
func OCRDefaultRuntimeDir() string {
	return filepath.Join(appDataDir(), "runtime")
}

func ocrNormalizeConfig(in OCRConfig) (OCRConfig, error) {
	cfg := in
	if strings.TrimSpace(cfg.ModelDir) == "" {
		cfg.ModelDir = OCRDefaultDir()
	}
	cfg.ModelDir = filepath.Clean(cfg.ModelDir)

	cfg.DetModel = strings.TrimSpace(cfg.DetModel)
	if cfg.DetModel == "" {
		cfg.DetModel = filepath.Join(cfg.ModelDir, ocrDetModelFileName)
	} else {
		cfg.DetModel = filepath.Clean(cfg.DetModel)
	}
	cfg.RecModel = strings.TrimSpace(cfg.RecModel)
	if cfg.RecModel == "" {
		cfg.RecModel = filepath.Join(cfg.ModelDir, ocrRecModelFileName)
	} else {
		cfg.RecModel = filepath.Clean(cfg.RecModel)
	}
	cfg.DictPath = strings.TrimSpace(cfg.DictPath)
	if cfg.DictPath != "" {
		cfg.DictPath = filepath.Clean(cfg.DictPath)
	} else {
		candidate := filepath.Join(cfg.ModelDir, ocrDictFileName)
		if st, err := os.Stat(candidate); err == nil && !st.IsDir() {
			cfg.DictPath = candidate
		}
	}
	cfg.RuntimePath = strings.TrimSpace(cfg.RuntimePath)
	if cfg.RuntimePath != "" {
		cfg.RuntimePath = filepath.Clean(cfg.RuntimePath)
		if st, err := os.Stat(cfg.RuntimePath); err == nil && st.IsDir() {
			cfg.RuntimePath = filepath.Join(cfg.RuntimePath, ocrRuntimeDLLFileName)
		}
	}

	if cfg.MaxSideLen <= 0 {
		cfg.MaxSideLen = ocrDefaultMaxSideLen
	}
	if cfg.DetThreshold <= 0 {
		cfg.DetThreshold = ocrDefaultDetThreshold
	}
	if cfg.DetThreshold > 1 {
		return cfg, fmt.Errorf("OCR 配置非法：DetThreshold=%v，必须在 (0, 1] 范围内", cfg.DetThreshold)
	}
	if cfg.DetBoxThresh == 0 {
		cfg.DetBoxThresh = ocrDefaultDetBoxThresh
	} else if cfg.DetBoxThresh < 0 {
		cfg.DetBoxThresh = 0
	} else if cfg.DetBoxThresh > 1 {
		return cfg, fmt.Errorf("OCR 配置非法：DetBoxThresh=%v，必须在 [0, 1] 范围内（负数表示关闭）", cfg.DetBoxThresh)
	}
	if cfg.DetUnclipRatio <= 0 {
		cfg.DetUnclipRatio = ocrDefaultDetUnclip
	}
	if cfg.DetMinBoxArea <= 0 {
		cfg.DetMinBoxArea = ocrDefaultDetMinArea
	}
	if cfg.DetMinBoxSide < 0 {
		cfg.DetMinBoxSide = 0
	} else if cfg.DetMinBoxSide == 0 {
		cfg.DetMinBoxSide = ocrDefaultDetMinSide
	}
	if cfg.RecMaxWidth <= 0 {
		cfg.RecMaxWidth = ocrDefaultRecMaxWidth
	}
	return cfg, nil
}

func ocrCheckRequiredFile(path, what string) error {
	st, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("OCR %s文件不存在或不可读：%s（%v）。%s", what, path, err, ocrSetupHint)
	}
	if st.IsDir() {
		return fmt.Errorf("OCR %s路径是目录而不是文件：%s。%s", what, path, ocrSetupHint)
	}
	return nil
}

// NewOCREngine 加载本地字典与 PP-OCRv6 检测/识别 ONNX 模型，创建可复用的 OCR 引擎。
// 首次使用会先执行一次性初始化（释放内嵌模型/运行时并写入完成标记；界面进程会显示
// 初始化提示窗口），已经初始化且文件完整时直接加载，不再重复初始化。
// 使用完毕后应调用 Close 释放会话。
func NewOCREngine(in OCRConfig) (*OCREngine, error) {
	return ocrNewEngineWithInit(in)
}

// ocrLoadStage 标识 OCR 引擎加载失败所处的阶段，用于首次初始化时判断能否修复默认模型缓存。
type ocrLoadStage int

const (
	ocrLoadStageDict ocrLoadStage = iota + 1
	ocrLoadStageRuntime
	ocrLoadStageDet
	ocrLoadStageRec
	ocrLoadStageProbe
)

type ocrLoadError struct {
	stage ocrLoadStage
	err   error
}

func (e *ocrLoadError) Error() string { return e.err.Error() }
func (e *ocrLoadError) Unwrap() error { return e.err }

func ocrWrapLoadError(stage ocrLoadStage, err error) error {
	if err == nil {
		return nil
	}
	return &ocrLoadError{stage: stage, err: err}
}

// ocrLoadEngine 加载字典、运行时并创建检测与识别会话。
// 调用前模型文件与运行时文件应已就绪（一次性初始化已完成或本次刚释放/校验）。
func ocrLoadEngine(cfg OCRConfig) (*OCREngine, error) {
	return ocrLoadEngineWithProgress(cfg, nil)
}

// ocrLoadEngineWithProgress 同 ocrLoadEngine，可在各加载步骤通过 progress 汇报进度。
func ocrLoadEngineWithProgress(cfg OCRConfig, progress func(percent int, detail string)) (*OCREngine, error) {
	report := func(percent int, detail string) {
		if progress != nil {
			progress(percent, detail)
		}
	}

	var dict *ocrDict
	var err error
	if cfg.DictPath != "" {
		if err := ocrCheckRequiredFile(cfg.DictPath, "字典"); err != nil {
			return nil, ocrWrapLoadError(ocrLoadStageDict, err)
		}
		dict, err = ocrLoadDictFile(cfg.DictPath)
		if err != nil {
			return nil, ocrWrapLoadError(ocrLoadStageDict, err)
		}
	} else {
		dict, err = ocrLoadEmbeddedDict()
		if err != nil {
			return nil, ocrWrapLoadError(ocrLoadStageDict, fmt.Errorf("加载内置 OCR 字典失败：%v", err))
		}
	}

	report(74, "字典已加载，正在准备 ONNX Runtime…")
	rt, err := getORTRuntime(ocrRuntimePreference(cfg), cfg.ModelDir)
	if err != nil {
		return nil, ocrWrapLoadError(ocrLoadStageRuntime, err)
	}

	report(78, "ONNX Runtime 已就绪，正在加载检测模型…")
	setOCRExecutionProvider("", "")
	det, detProvider, detNote, err := newORTSession(rt, cfg.DetModel, ocrModelInputName, ocrModelOutputName, cfg.Threads, cfg.UseDirectML)
	if err != nil {
		return nil, ocrWrapLoadError(ocrLoadStageDet, fmt.Errorf("加载 OCR 检测模型失败：%v", err))
	}

	report(86, "检测模型已加载，正在加载识别模型…")
	rec, recProvider, recNote, err := newORTSession(rt, cfg.RecModel, ocrModelInputName, ocrModelOutputName, cfg.Threads, cfg.UseDirectML)
	if err != nil {
		_ = det.Close()
		return nil, ocrWrapLoadError(ocrLoadStageRec, fmt.Errorf("加载 OCR 识别模型失败：%v", err))
	}
	provider := detProvider
	if recProvider != "" && recProvider != detProvider {
		provider = detProvider + "/" + recProvider
	}
	setOCRExecutionProvider(provider, ocrJoinProviderNotes(detNote, recNote))

	engine := &OCREngine{cfg: cfg, dict: dict, det: det, rec: rec}
	report(93, "识别模型已加载，正在校验模型输出…")
	if err := engine.probeRecModel(); err != nil {
		_ = engine.Close()
		return nil, ocrWrapLoadError(ocrLoadStageProbe, err)
	}
	report(97, "模型校验通过")
	return engine, nil
}

// probeRecModel 用一张极小零输入跑一次识别模型，校验输出形状和字典类别数，
// 避免字典与模型档位不匹配（如 tiny 模型配 small 字典）到真正识别时才报错。
func (e *OCREngine) probeRecModel() error {
	shape := []int64{1, 3, ocrRecHeight, ocrRecProbeWidth}
	data := make([]float32, 3*ocrRecHeight*ocrRecProbeWidth)
	outShape, _, err := runORTFloat32(e.rec, shape, data)
	if err != nil {
		return fmt.Errorf("校验 OCR 识别模型失败：%v", err)
	}
	if len(outShape) != 3 || outShape[0] != 1 || outShape[1] <= 0 || outShape[2] <= 0 {
		return fmt.Errorf("OCR 识别模型输出形状异常：%v（期望 [1, T, 类别数]）", outShape)
	}
	classes := int(outShape[2])
	if err := e.dict.Validate(classes); err != nil {
		return err
	}
	return nil
}

// Recognize 对整张图片执行文本检测 + 逐行识别，按从上到下、从左到右的阅读顺序返回。
func (e *OCREngine) Recognize(img image.Image) ([]OCRLine, error) {
	if e == nil {
		return nil, fmt.Errorf("OCR 引擎为空")
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	if e.closed {
		return nil, fmt.Errorf("OCR 引擎已关闭")
	}

	rgba, err := ocrToRGBA(img)
	if err != nil {
		return nil, err
	}
	boxes, err := e.detectRGBA(rgba)
	if err != nil {
		return nil, err
	}
	ocrSortBoxes(boxes)

	lines := make([]OCRLine, 0, len(boxes))
	for _, b := range boxes {
		crop := ocrCropRGBA(rgba, b)
		if crop == nil {
			continue
		}
		text, score, err := e.recognizeRGBA(crop)
		if err != nil {
			return nil, fmt.Errorf("OCR 识别文本框 %v 失败：%v", image.Rect(b.MinX, b.MinY, b.MaxX, b.MaxY), err)
		}
		if text == "" {
			continue
		}
		lines = append(lines, OCRLine{
			Text:  text,
			Score: score,
			Box:   image.Rect(b.MinX, b.MinY, b.MaxX, b.MaxY),
		})
	}
	return lines, nil
}

// RecognizeLine 对已经裁好的单行文字图片做方向无关的整行识别（不跑检测模型）。
func (e *OCREngine) RecognizeLine(img image.Image) (OCRLine, error) {
	if e == nil {
		return OCRLine{}, fmt.Errorf("OCR 引擎为空")
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	if e.closed {
		return OCRLine{}, fmt.Errorf("OCR 引擎已关闭")
	}

	rgba, err := ocrToRGBA(img)
	if err != nil {
		return OCRLine{}, err
	}
	text, score, err := e.recognizeRGBA(rgba)
	if err != nil {
		return OCRLine{}, err
	}
	b := rgba.Bounds()
	return OCRLine{
		Text:  text,
		Score: score,
		Box:   image.Rect(0, 0, b.Dx(), b.Dy()),
	}, nil
}

func (e *OCREngine) detectRGBA(rgba *image.RGBA) ([]ocrBox, error) {
	srcW, srcH := rgba.Rect.Dx(), rgba.Rect.Dy()
	data, rw, rh, err := ocrPrepareDetInput(rgba, e.cfg.MaxSideLen)
	if err != nil {
		return nil, err
	}
	outShape, outData, err := runORTFloat32(e.det, []int64{1, 3, int64(rh), int64(rw)}, data)
	if err != nil {
		return nil, fmt.Errorf("OCR 检测推理失败：%v", err)
	}
	if len(outShape) != 4 || outShape[0] != 1 || outShape[1] != 1 || outShape[2] <= 0 || outShape[3] <= 0 {
		return nil, fmt.Errorf("OCR 检测模型输出形状异常：%v（期望 [1, 1, H, W]）", outShape)
	}
	outH, outW := int(outShape[2]), int(outShape[3])
	if len(outData) < outH*outW {
		return nil, fmt.Errorf("OCR 检测模型输出数据不足：形状 %v，实际 %d 个 float32", outShape, len(outData))
	}
	prob := outData[:outH*outW]

	boxes := ocrExtractBoxes(prob, outH, outW, e.cfg.DetThreshold, e.cfg.DetMinBoxArea)
	if e.cfg.DetMinBoxSide > 0 || e.cfg.DetBoxThresh > 0 {
		boxes = ocrFilterBoxes(prob, outW, boxes, e.cfg.DetMinBoxSide, e.cfg.DetBoxThresh)
	}
	for i := range boxes {
		boxes[i] = ocrUnclipBox(boxes[i], e.cfg.DetUnclipRatio)
	}
	// 检测预处理直接把原图缩放到 rw×rh，再送入模型；概率图可能因模型 stride 与输入尺寸
	// 不同，因此统一按输出概率图坐标 -> 原图坐标缩放：x_orig = x_out * srcW / outW。
	ocrScaleBoxesToOriginal(boxes, float64(srcW)/float64(outW), float64(srcH)/float64(outH), srcW, srcH)
	return boxes, nil
}

func (e *OCREngine) recognizeRGBA(rgba *image.RGBA) (string, float32, error) {
	data, width, err := ocrPrepareRecInput(rgba, e.cfg.RecMaxWidth)
	if err != nil {
		return "", 0, err
	}
	outShape, outData, err := runORTFloat32(e.rec, []int64{1, 3, ocrRecHeight, int64(width)}, data)
	if err != nil {
		return "", 0, fmt.Errorf("OCR 识别推理失败：%v", err)
	}
	if len(outShape) != 3 || outShape[0] != 1 || outShape[1] <= 0 || outShape[2] <= 0 {
		return "", 0, fmt.Errorf("OCR 识别模型输出形状异常：%v（期望 [1, T, 类别数]）", outShape)
	}
	seqLen := int(outShape[1])
	classes := int(outShape[2])
	if err := e.dict.Validate(classes); err != nil {
		return "", 0, err
	}
	if len(outData) < seqLen*classes {
		return "", 0, fmt.Errorf("OCR 识别模型输出数据不足：形状 %v，实际 %d 个 float32", outShape, len(outData))
	}
	return ocrDecodeCTC(outData, seqLen, classes, e.dict)
}

// Close 释放引擎持有的 ONNX Runtime 会话，可重复调用。
// 关闭后不可再调用 Recognize / RecognizeLine。
func (e *OCREngine) Close() error {
	if e == nil {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return nil
	}
	e.closed = true
	var first error
	if e.rec != nil {
		if err := e.rec.Close(); err != nil && first == nil {
			first = err
		}
		e.rec = nil
	}
	if e.det != nil {
		if err := e.det.Close(); err != nil && first == nil {
			first = err
		}
		e.det = nil
	}
	return first
}

func (e *OCREngine) isClosed() bool {
	if e == nil {
		return true
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.closed
}

// 默认引擎：首次调用时按默认配置/环境变量懒加载，成功后复用；失败不缓存，便于补齐模型后重试。
var (
	defaultOCRMu     sync.Mutex
	defaultOCREngine *OCREngine
	defaultOCRConfig OCRConfig

	ocrProviderMu   sync.Mutex
	ocrProviderName string
	ocrProviderNote string
)

// DefaultOCREngine 返回进程共享的默认 OCR 引擎；配置来自 SetDefaultOCREngineConfig（未设置时为零值+环境变量）。
func DefaultOCREngine() (*OCREngine, error) {
	defaultOCRMu.Lock()
	defer defaultOCRMu.Unlock()
	if defaultOCREngine != nil && !defaultOCREngine.isClosed() {
		return defaultOCREngine, nil
	}
	e, err := NewOCREngine(defaultOCRConfig)
	if err != nil {
		return nil, err
	}
	defaultOCREngine = e
	return e, nil
}

// SetDefaultOCREngineConfig 设置默认引擎的加载参数，并关闭已加载的旧默认引擎。
// 必须在没有 OCR 识别正在进行时调用（例如连点已停止）；运行中的检查器可能持有旧引擎。
// 切换 RuntimePath 需要重启进程后才会真正生效（ONNX Runtime 已在进程内加载）。
func SetDefaultOCREngineConfig(cfg OCRConfig) error {
	if _, err := ocrNormalizeConfig(cfg); err != nil {
		return err
	}
	if loaded := ocrRuntimeLoadedPath(); loaded != "" && strings.TrimSpace(cfg.RuntimePath) != "" &&
		!strings.EqualFold(filepath.Clean(loaded), filepath.Clean(cfg.RuntimePath)) {
		return fmt.Errorf("ONNX Runtime 已加载（%s），切换运行时路径需重启程序", loaded)
	}
	defaultOCRMu.Lock()
	e := defaultOCREngine
	defaultOCREngine = nil
	defaultOCRConfig = cfg
	defaultOCRMu.Unlock()
	setOCRExecutionProvider("", "")
	if e != nil {
		return e.Close()
	}
	return nil
}

// CloseDefaultOCREngine 关闭并清除进程共享的默认 OCR 引擎，下次调用会重新加载。
func CloseDefaultOCREngine() error {
	defaultOCRMu.Lock()
	e := defaultOCREngine
	defaultOCREngine = nil
	defaultOCRMu.Unlock()
	setOCRExecutionProvider("", "")
	if e != nil {
		return e.Close()
	}
	return nil
}

func setOCRExecutionProvider(name, note string) {
	ocrProviderMu.Lock()
	ocrProviderName = strings.TrimSpace(name)
	ocrProviderNote = strings.TrimSpace(note)
	ocrProviderMu.Unlock()
}

// OCRExecutionProviderInfo 返回最近一次加载的默认/本地 OCR 引擎使用的执行提供器与回退说明。
func OCRExecutionProviderInfo() (provider, note string) {
	ocrProviderMu.Lock()
	defer ocrProviderMu.Unlock()
	return ocrProviderName, ocrProviderNote
}

func ocrJoinProviderNotes(a, b string) string {
	a, b = strings.TrimSpace(a), strings.TrimSpace(b)
	switch {
	case a == "":
		return b
	case b == "":
		return a
	default:
		return a + "；" + b
	}
}

// OCRRecognizeImage 用默认引擎识别整张图片（首次调用会自动加载本地模型）。
func OCRRecognizeImage(img image.Image) ([]OCRLine, error) {
	e, err := DefaultOCREngine()
	if err != nil {
		return nil, err
	}
	return e.Recognize(img)
}

// OCRRecognizeLine 用默认引擎识别单行文字图片。
func OCRRecognizeLine(img image.Image) (OCRLine, error) {
	e, err := DefaultOCREngine()
	if err != nil {
		return OCRLine{}, err
	}
	return e.RecognizeLine(img)
}

// OCRRecognizeFile 读取本地图片文件（PNG/JPEG/GIF）并用默认引擎识别。
func OCRRecognizeFile(path string) ([]OCRLine, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("打开图片失败：%s（%v）", path, err)
	}
	defer f.Close()
	img, _, err := image.Decode(f)
	if err != nil {
		return nil, fmt.Errorf("解码图片失败：%s（%v）", path, err)
	}
	return OCRRecognizeImage(img)
}
