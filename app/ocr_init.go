package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// OCR 一次性初始化流程：
//   - 程序启动时不释放任何内嵌资源；
//   - 首次真正使用 OCR 时检查初始化完成标记和文件完整性，未初始化则按阶段释放模型、
//     准备运行时、校验文件并加载模型，界面进程会显示置顶的初始化提示窗口；
//   - 成功后写入初始化完成标记，后续启动或后续调用只直接加载引擎，不再重复释放或弹窗；
//   - 初始化失败或用户取消不会写入标记，下次使用时可以重试。
const (
	ocrInitMarkerFileName = ".ocr-init.json"
	ocrInitMarkerFormat   = 1
)

type ocrInitMarkerFile struct {
	Path string `json:"path"`
	Size int64  `json:"size"`
}

type ocrInitMarker struct {
	FormatVersion int                 `json:"formatVersion"`
	AssetVersion  string              `json:"assetVersion"`
	ConfigKey     string              `json:"configKey"`
	Files         []ocrInitMarkerFile `json:"files"`
}

type ocrInitFlight struct {
	done chan struct{}
	err  error
}

var (
	// ocrInitFlightMu 协调同进程并发的首次初始化：只允许一次初始化流程处于进行中，
	// 其余调用等待并共享其结果（成功后再各自加载引擎，失败则返回同一错误，之后的调用可重试）。
	ocrInitFlightMu  sync.Mutex
	ocrInitFlightCur *ocrInitFlight

	ocrAssetVersion    = ocrComputeAssetVersion()
	errOCRInitCanceled = errors.New("OCR 初始化已取消")

	// ocrInitTestHook 仅供同包单元测试观察初始化进入/结束；生产代码保持 nil。
	ocrInitTestHook func(stage string)
)

func ocrNotifyInitHook(stage string) {
	if ocrInitTestHook != nil {
		ocrInitTestHook(stage)
	}
}

func ocrComputeAssetVersion() string {
	var b strings.Builder
	fmt.Fprintf(&b, "v%d:det=%d:rec=%d:dict=%d",
		ocrInitMarkerFormat, len(ocrEmbeddedDetBytes), len(ocrEmbeddedRecBytes), len(ocrEmbeddedDictBytes))
	for _, f := range ocrEmbeddedRuntimeFiles {
		fmt.Fprintf(&b, ":%s=%d", f.Name, len(f.Data))
	}
	return b.String()
}

func ocrInitMarkerPath() string {
	return filepath.Join(OCRDefaultRuntimeDir(), ocrInitMarkerFileName)
}

// ocrRuntimePreference 返回用户显式配置的 onnxruntime.dll 路径（配置字段优先，其次环境变量）。
func ocrRuntimePreference(cfg OCRConfig) string {
	if cfg.RuntimePath != "" {
		return cfg.RuntimePath
	}
	envPath := strings.TrimSpace(os.Getenv(ocrEnvRuntimePath))
	if envPath == "" {
		return ""
	}
	if st, err := os.Stat(envPath); err == nil && st.IsDir() {
		envPath = filepath.Join(envPath, ocrRuntimeDLLFileName)
	}
	return filepath.Clean(envPath)
}

// ocrInitConfigKey 描述影响初始化文件的配置；路径或运行库选择变化时需要重新初始化。
func ocrInitConfigKey(cfg OCRConfig) string {
	dict := cfg.DictPath
	if dict != "" {
		dict = filepath.Clean(dict)
	}
	return strings.Join([]string{
		"modelDir=" + filepath.Clean(cfg.ModelDir),
		"det=" + filepath.Clean(cfg.DetModel),
		"rec=" + filepath.Clean(cfg.RecModel),
		"dict=" + dict,
		"runtime=" + ocrRuntimePreference(cfg),
	}, "\n")
}

func ocrPrecheckExplicitFiles(cfg OCRConfig, detExplicit, recExplicit bool) error {
	if detExplicit {
		if err := ocrEnsureModelFile(cfg.DetModel, true, ocrEmbeddedDetBytes, "检测模型"); err != nil {
			return err
		}
	}
	if recExplicit {
		if err := ocrEnsureModelFile(cfg.RecModel, true, ocrEmbeddedRecBytes, "识别模型"); err != nil {
			return err
		}
	}
	if cfg.DictPath != "" {
		if err := ocrCheckRequiredFile(cfg.DictPath, "字典"); err != nil {
			return err
		}
		if err := ocrCheckNonEmptyFile(cfg.DictPath, "字典"); err != nil {
			return err
		}
	}
	if pref := ocrRuntimePreference(cfg); pref != "" {
		if err := ocrCheckNonEmptyFile(pref, "运行时"); err != nil {
			return fmt.Errorf("%v。请检查 RuntimePath / ONNXRUNTIME_LIB_PATH，或留空自动下载/使用默认运行时", err)
		}
	}
	return nil
}

func ocrCheckNonEmptyFile(path, label string) error {
	st, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("OCR %s文件不存在或不可读：%s（%v）", label, path, err)
	}
	if st.IsDir() {
		return fmt.Errorf("OCR %s路径是目录而不是文件：%s", label, path)
	}
	if st.Size() <= 0 {
		return fmt.Errorf("OCR %s文件为空：%s", label, path)
	}
	return nil
}

func ocrInitMarkerValid(cfg OCRConfig) bool {
	data, err := os.ReadFile(ocrInitMarkerPath())
	if err != nil {
		return false
	}
	var m ocrInitMarker
	if err := json.Unmarshal(data, &m); err != nil {
		return false
	}
	if m.FormatVersion != ocrInitMarkerFormat || m.AssetVersion != ocrAssetVersion ||
		m.ConfigKey != ocrInitConfigKey(cfg) || len(m.Files) == 0 {
		return false
	}
	for _, f := range m.Files {
		if f.Path == "" || f.Size <= 0 {
			return false
		}
		st, err := os.Stat(f.Path)
		if err != nil || st.IsDir() || st.Size() != f.Size {
			return false
		}
	}
	return true
}

func ocrWriteInitMarker(m *ocrInitMarker) error {
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return fmt.Errorf("保存 OCR 初始化标记失败：%v", err)
	}
	data = append(data, '\n')

	path := ocrInitMarkerPath()
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("创建 OCR 运行时目录失败：%s（%v）", dir, err)
	}
	tmp, err := os.CreateTemp(dir, ".ocr-init-*.tmp")
	if err != nil {
		return fmt.Errorf("保存 OCR 初始化标记失败：无法在 %s 创建临时文件（%v）", dir, err)
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("保存 OCR 初始化标记失败：写入 %s 出错（%v）", tmpName, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("保存 OCR 初始化标记失败：关闭 %s 出错（%v）", tmpName, err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		// 某些 Windows 文件系统上重命名不能覆盖已有目标；移除旧标记后再试一次。
		if rmErr := os.Remove(path); rmErr == nil || os.IsNotExist(rmErr) {
			if retryErr := os.Rename(tmpName, path); retryErr == nil {
				return nil
			} else {
				err = retryErr
			}
		}
		return fmt.Errorf("保存 OCR 初始化标记失败：%s（%v）", path, err)
	}
	return nil
}

func ocrBuildInitMarker(cfg OCRConfig) (*ocrInitMarker, error) {
	seen := make(map[string]bool)
	files := make([]ocrInitMarkerFile, 0, len(ocrEmbeddedRuntimeFiles)+3)
	add := func(path, label string) error {
		if err := ocrCheckNonEmptyFile(path, label); err != nil {
			return err
		}
		cleaned := filepath.Clean(path)
		key := strings.ToLower(cleaned)
		if seen[key] {
			return nil
		}
		seen[key] = true
		st, err := os.Stat(cleaned)
		if err != nil {
			return fmt.Errorf("OCR %s文件不可读：%s（%v）", label, cleaned, err)
		}
		files = append(files, ocrInitMarkerFile{Path: cleaned, Size: st.Size()})
		return nil
	}

	if err := add(cfg.DetModel, "检测模型"); err != nil {
		return nil, err
	}
	if err := add(cfg.RecModel, "识别模型"); err != nil {
		return nil, err
	}
	if cfg.DictPath != "" {
		if err := add(cfg.DictPath, "字典"); err != nil {
			return nil, err
		}
	}

	runtimePath := ocrRuntimeLoadedPath()
	if runtimePath == "" {
		return nil, fmt.Errorf("OCR 未能确认已加载的 ONNX Runtime 文件路径")
	}
	if err := add(runtimePath, "ONNX Runtime"); err != nil {
		return nil, err
	}
	rtDir := filepath.Clean(filepath.Dir(runtimePath))
	if strings.EqualFold(rtDir, filepath.Clean(OCRDefaultRuntimeDir())) {
		for _, f := range ocrEmbeddedRuntimeFiles {
			p := filepath.Join(rtDir, f.Name)
			if st, err := os.Stat(p); err == nil && !st.IsDir() && st.Size() > 0 {
				if err := add(p, f.Label); err != nil {
					return nil, err
				}
				continue
			}
			if len(f.Data) > 0 {
				return nil, fmt.Errorf("OCR 运行时文件缺失：%s", p)
			}
		}
	} else {
		// 外部运行时（常见是 DirectML 版 ONNX Runtime）：把同目录的 companion DLL
		// 一并记入标记，避免 DirectML.dll/VC++ 运行库缺失时标记仍然“有效”。
		companions := []struct {
			name  string
			label string
		}{
			{"onnxruntime_providers_shared.dll", "ONNX Runtime providers_shared"},
			{"DirectML.dll", "DirectML"},
			{"msvcp140.dll", "VC++ 运行时 msvcp140.dll"},
			{"msvcp140_1.dll", "VC++ 运行时 msvcp140_1.dll"},
			{"vcruntime140.dll", "VC++ 运行时 vcruntime140.dll"},
			{"vcruntime140_1.dll", "VC++ 运行时 vcruntime140_1.dll"},
		}
		for _, c := range companions {
			p := filepath.Join(rtDir, c.name)
			if st, err := os.Stat(p); err == nil && !st.IsDir() && st.Size() > 0 {
				if err := add(p, c.label); err != nil {
					return nil, err
				}
			}
		}
	}

	return &ocrInitMarker{
		FormatVersion: ocrInitMarkerFormat,
		AssetVersion:  ocrAssetVersion,
		ConfigKey:     ocrInitConfigKey(cfg),
		Files:         files,
	}, nil
}

func ocrVerifyInitializedFiles(cfg OCRConfig) error {
	if err := ocrCheckNonEmptyFile(cfg.DetModel, "检测模型"); err != nil {
		return err
	}
	if err := ocrCheckNonEmptyFile(cfg.RecModel, "识别模型"); err != nil {
		return err
	}
	if cfg.DictPath != "" {
		if err := ocrCheckNonEmptyFile(cfg.DictPath, "字典"); err != nil {
			return err
		}
	} else if len(ocrEmbeddedDictBytes) == 0 {
		return fmt.Errorf("OCR 内置字典为空")
	}

	runtimePath := ocrRuntimeLoadedPath()
	if runtimePath == "" {
		return fmt.Errorf("OCR 未能确认已加载的 ONNX Runtime 文件路径")
	}
	if err := ocrCheckNonEmptyFile(runtimePath, "ONNX Runtime"); err != nil {
		return err
	}
	rtDir := filepath.Clean(filepath.Dir(runtimePath))
	if strings.EqualFold(rtDir, filepath.Clean(OCRDefaultRuntimeDir())) {
		for _, f := range ocrEmbeddedRuntimeFiles {
			p := filepath.Join(rtDir, f.Name)
			st, err := os.Stat(p)
			if err != nil {
				return fmt.Errorf("OCR 运行时文件不可读：%s（%v）", p, err)
			}
			if st.IsDir() || st.Size() <= 0 {
				return fmt.Errorf("OCR 运行时文件为空：%s", p)
			}
			if len(f.Data) > 0 && st.Size() != int64(len(f.Data)) {
				return fmt.Errorf("OCR 运行时文件与内嵌版本不一致：%s（大小 %d，期望 %d）", p, st.Size(), len(f.Data))
			}
		}
	}
	return nil
}

func ocrNewEngineWithInit(in OCRConfig) (*OCREngine, error) {
	detExplicit := strings.TrimSpace(in.DetModel) != ""
	recExplicit := strings.TrimSpace(in.RecModel) != ""
	cfg, err := ocrNormalizeConfig(in)
	if err != nil {
		return nil, err
	}
	if err := ocrPrecheckExplicitFiles(cfg, detExplicit, recExplicit); err != nil {
		return nil, err
	}

	for {
		// 常见路径：初始化标记有效（之后的启动/调用）时直接加载引擎，不进入初始化，也不弹提示窗口。
		if ocrInitMarkerValid(cfg) {
			if engine, err := ocrLoadEngine(cfg); err == nil {
				return engine, nil
			}
		}

		ocrInitFlightMu.Lock()
		if fl := ocrInitFlightCur; fl != nil {
			ocrInitFlightMu.Unlock()
			ocrNotifyInitHook("wait")
			<-fl.done
			if fl.err != nil {
				return nil, fl.err
			}
			// 初始化已由并发调用完成；循环回到标记检查，成功时只加载本调用自己的引擎。
			continue
		}
		// 等待锁期间可能已有并发初始化完成；在锁内复查并尝试加载，失败则直接从初始化开始（避免无限重试）。
		if ocrInitMarkerValid(cfg) {
			if engine, err := ocrLoadEngine(cfg); err == nil {
				ocrInitFlightMu.Unlock()
				return engine, nil
			}
		}
		fl := &ocrInitFlight{done: make(chan struct{})}
		ocrInitFlightCur = fl
		ocrInitFlightMu.Unlock()

		engine, err := ocrRunInitialization(cfg, detExplicit, recExplicit)

		fl.err = err
		ocrInitFlightMu.Lock()
		if ocrInitFlightCur == fl {
			ocrInitFlightCur = nil
		}
		ocrInitFlightMu.Unlock()
		close(fl.done)
		return engine, err
	}
}

// ocrRepairFailedModel 仅在默认模型（非显式路径）加载失败时修复对应的损坏缓存。
func ocrRepairFailedModel(cfg OCRConfig, detExplicit, recExplicit bool, loadErr error) (bool, error) {
	var stageErr *ocrLoadError
	if !errors.As(loadErr, &stageErr) {
		return false, nil
	}
	switch stageErr.stage {
	case ocrLoadStageDet:
		return ocrRepairDefaultModelFile(cfg.DetModel, detExplicit, ocrEmbeddedDetBytes, "检测模型")
	case ocrLoadStageRec:
		return ocrRepairDefaultModelFile(cfg.RecModel, recExplicit, ocrEmbeddedRecBytes, "识别模型")
	default:
		return false, nil
	}
}

// ocrManagedRuntimeNeedsRepair 判断当前进程已加载的默认运行时目录是否缺文件或大小异常。
// 即使 ONNX Runtime 已在进程内加载，初始化阶段也需要把缺损坏的 DLL 缓存补齐后再写标记。
func ocrManagedRuntimeNeedsRepair() bool {
	if len(ocrEmbeddedORTBytes) == 0 {
		return false // 默认构建没有内嵌运行时，损坏时由用户重新下载/导入
	}
	runtimePath := ocrRuntimeLoadedPath()
	if runtimePath == "" {
		return false
	}
	rtDir := filepath.Clean(filepath.Dir(runtimePath))
	if !strings.EqualFold(rtDir, filepath.Clean(OCRDefaultRuntimeDir())) {
		return false
	}
	for _, f := range ocrEmbeddedRuntimeFiles {
		st, err := os.Stat(filepath.Join(rtDir, f.Name))
		if err != nil || st.IsDir() || st.Size() != int64(len(f.Data)) {
			return true
		}
	}
	return false
}

func ocrRunInitialization(cfg OCRConfig, detExplicit, recExplicit bool) (*OCREngine, error) {
	ocrNotifyInitHook("begin")
	// 初始化开始即移除旧标记：本次失败时不会留下一个看似有效的旧标记。
	_ = os.Remove(ocrInitMarkerPath())

	showUI := ocrPromptAvailable()
	if showUI {
		ocrPromptBegin()
	}

	fail := func(err error) (*OCREngine, error) {
		if err == nil {
			return nil, nil
		}
		if errors.Is(err, errOCRInitCanceled) {
			if showUI {
				ocrPromptCancel()
			}
		} else if showUI {
			ocrPromptFail(err)
		}
		ocrNotifyInitHook("fail")
		return nil, err
	}
	checkCanceled := func() error {
		if showUI && ocrPromptCancelRequested() {
			return fmt.Errorf("%w：本次不执行识别，下次使用时会重新初始化", errOCRInitCanceled)
		}
		return nil
	}
	report := func(percent int, title, detail string) {
		if showUI {
			ocrPromptUpdate(percent, title, detail)
		}
	}

	report(4, "正在检查 OCR 组件…", "检查模型与运行库；缺失时会自动下载，也可在 OCR 引擎设置里手动导入…")
	if err := checkCanceled(); err != nil {
		return fail(err)
	}
	if err := ocrInstallMissingComponents(&cfg, detExplicit, recExplicit, report, checkCanceled); err != nil {
		return fail(err)
	}

	report(64, "正在准备 OCR 模型…", "检查并释放/校验 PP-OCRv6 检测与识别模型…")
	if err := checkCanceled(); err != nil {
		return fail(err)
	}
	if err := ocrEnsureModelFile(cfg.DetModel, detExplicit, ocrEmbeddedDetBytes, "检测模型"); err != nil {
		return fail(err)
	}
	report(66, "正在准备 OCR 模型…", "检测模型已就绪，正在准备识别模型…")
	if err := checkCanceled(); err != nil {
		return fail(err)
	}
	if err := ocrEnsureModelFile(cfg.RecModel, recExplicit, ocrEmbeddedRecBytes, "识别模型"); err != nil {
		return fail(err)
	}
	if err := checkCanceled(); err != nil {
		return fail(err)
	}

	report(68, "正在准备运行库…", "检查并释放 ONNX Runtime 及 VC++ 运行库，请稍候…")
	if _, err := getORTRuntime(ocrRuntimePreference(cfg), cfg.ModelDir); err != nil {
		return fail(err)
	}
	if ocrManagedRuntimeNeedsRepair() {
		if _, err := ocrExtractEmbeddedRuntime(); err != nil {
			return fail(err)
		}
	}
	if err := checkCanceled(); err != nil {
		return fail(err)
	}

	report(70, "正在校验 OCR 文件…", "检查模型、字典与运行时文件是否完整…")
	if err := ocrVerifyInitializedFiles(cfg); err != nil {
		return fail(err)
	}
	if err := checkCanceled(); err != nil {
		return fail(err)
	}

	report(72, "正在加载 OCR 模型…", "创建检测、识别会话并校验模型与字典匹配…")
	engine, err := ocrLoadEngineWithProgress(cfg, func(percent int, detail string) {
		report(percent, "正在加载 OCR 模型…", detail)
	})
	for attempt := 0; err != nil && attempt < 2; attempt++ {
		repaired, repairErr := ocrRepairFailedModel(cfg, detExplicit, recExplicit, err)
		if repairErr != nil {
			return fail(fmt.Errorf("OCR 模型缓存修复失败：%v（原加载错误：%v）", repairErr, err))
		}
		if !repaired {
			break
		}
		if err := checkCanceled(); err != nil {
			return fail(err)
		}
		report(88, "正在修复 OCR 模型缓存…", "检测到模型缓存损坏，已重新释放内嵌模型，正在重试加载…")
		engine, err = ocrLoadEngineWithProgress(cfg, func(percent int, detail string) {
			report(percent, "正在加载 OCR 模型…", detail)
		})
	}
	if err != nil {
		return fail(err)
	}
	if err := checkCanceled(); err != nil {
		_ = engine.Close()
		return fail(err)
	}

	report(98, "正在保存初始化状态…", "写入一次性初始化完成标记，以后使用不再重复初始化…")
	marker, err := ocrBuildInitMarker(cfg)
	if err != nil {
		_ = engine.Close()
		return fail(err)
	}
	if err := ocrWriteInitMarker(marker); err != nil {
		_ = engine.Close()
		return fail(err)
	}
	if showUI {
		ocrPromptSuccess()
	}
	ocrNotifyInitHook("success")
	return engine, nil
}
