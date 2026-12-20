package app

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

func ocrTestSetAppData(t *testing.T, dir string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Setenv("LOCALAPPDATA", dir)
		return
	}
	t.Setenv("XDG_CONFIG_HOME", dir)
}

func ocrTestNormalizedConfig(t *testing.T, in OCRConfig) OCRConfig {
	t.Helper()
	cfg, err := ocrNormalizeConfig(in)
	if err != nil {
		t.Fatalf("ocrNormalizeConfig: %v", err)
	}
	return cfg
}

func ocrTestWriteMarker(t *testing.T, m ocrInitMarker) {
	t.Helper()
	if err := ocrWriteInitMarker(&m); err != nil {
		t.Fatalf("ocrWriteInitMarker: %v", err)
	}
}

func TestOCRPromptHeadlessDisabled(t *testing.T) {
	if ocrPromptAvailable() {
		t.Fatal("OCR 初始化提示窗口在无界面测试进程中不应启用")
	}
	if ocrPromptCancelRequested() {
		t.Fatal("OCR 初始化取消标记应默认关闭")
	}
}

func TestOCRInitMarkerValidation(t *testing.T) {
	root := t.TempDir()
	local := filepath.Join(root, "local")
	modelDir := filepath.Join(root, "models")
	ocrTestSetAppData(t, local)
	t.Setenv("MOUSECLICK_OCR_DIR", modelDir)
	t.Setenv("ONNXRUNTIME_LIB_PATH", "")
	if err := os.MkdirAll(modelDir, 0o755); err != nil {
		t.Fatal(err)
	}

	cfg := ocrTestNormalizedConfig(t, OCRConfig{})
	detPath, recPath := cfg.DetModel, cfg.RecModel
	detData := []byte("det-model-bytes")
	recData := []byte("rec-model-bytes")
	if err := os.WriteFile(detPath, detData, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(recPath, recData, 0o644); err != nil {
		t.Fatal(err)
	}

	validMarker := func() ocrInitMarker {
		return ocrInitMarker{
			FormatVersion: ocrInitMarkerFormat,
			AssetVersion:  ocrAssetVersion,
			ConfigKey:     ocrInitConfigKey(cfg),
			Files: []ocrInitMarkerFile{
				{Path: detPath, Size: int64(len(detData))},
				{Path: recPath, Size: int64(len(recData))},
			},
		}
	}

	if ocrInitMarkerValid(cfg) {
		t.Fatal("marker should be invalid before it is written")
	}
	ocrTestWriteMarker(t, validMarker())
	if !ocrInitMarkerValid(cfg) {
		t.Fatal("fresh marker should be valid")
	}
	if _, err := os.Stat(ocrInitMarkerPath()); err != nil {
		t.Fatalf("marker not written to expected path: %v", err)
	}

	// 文件缺失 / 大小变化都会使标记失效。
	if err := os.Remove(recPath); err != nil {
		t.Fatal(err)
	}
	if ocrInitMarkerValid(cfg) {
		t.Fatal("marker should be invalid when a listed file is missing")
	}
	if err := os.WriteFile(recPath, recData, 0o644); err != nil {
		t.Fatal(err)
	}
	if !ocrInitMarkerValid(cfg) {
		t.Fatal("restoring the file should make marker valid again")
	}
	if err := os.WriteFile(detPath, append(append([]byte{}, detData...), 'x'), 0o644); err != nil {
		t.Fatal(err)
	}
	if ocrInitMarkerValid(cfg) {
		t.Fatal("marker should be invalid when a listed file size changed")
	}
	if err := os.WriteFile(detPath, detData, 0o644); err != nil {
		t.Fatal(err)
	}

	// 资源版本变化使标记失效。
	m := validMarker()
	m.AssetVersion = "old-asset-version"
	ocrTestWriteMarker(t, m)
	if ocrInitMarkerValid(cfg) {
		t.Fatal("marker should be invalid for another asset version")
	}

	// 格式版本、空文件列表、损坏 JSON 均视为无效。
	m = validMarker()
	m.FormatVersion++
	ocrTestWriteMarker(t, m)
	if ocrInitMarkerValid(cfg) {
		t.Fatal("marker should be invalid for another format version")
	}
	m = validMarker()
	m.Files = nil
	ocrTestWriteMarker(t, m)
	if ocrInitMarkerValid(cfg) {
		t.Fatal("marker without files should be invalid")
	}
	m = validMarker()
	m.Files[0].Size = 0
	ocrTestWriteMarker(t, m)
	if ocrInitMarkerValid(cfg) {
		t.Fatal("marker with zero file size should be invalid")
	}
	if err := os.WriteFile(ocrInitMarkerPath(), []byte("{broken"), 0o644); err != nil {
		t.Fatal(err)
	}
	if ocrInitMarkerValid(cfg) {
		t.Fatal("broken marker JSON should be invalid")
	}

	// 配置变化（模型目录、字典、运行时选择）使标记失效。
	ocrTestWriteMarker(t, validMarker())
	otherDir := filepath.Join(root, "other-models")
	cfgOtherDir := ocrTestNormalizedConfig(t, OCRConfig{ModelDir: otherDir})
	if ocrInitConfigKey(cfgOtherDir) == ocrInitConfigKey(cfg) {
		t.Fatal("different ModelDir should change config key")
	}
	if ocrInitMarkerValid(cfgOtherDir) {
		t.Fatal("marker should be invalid for another ModelDir")
	}

	dictPath := filepath.Join(modelDir, ocrDictFileName)
	if err := os.WriteFile(dictPath, []byte("a\nb\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfgWithDict := ocrTestNormalizedConfig(t, OCRConfig{})
	if cfgWithDict.DictPath != dictPath {
		t.Fatalf("DictPath = %q, want %q", cfgWithDict.DictPath, dictPath)
	}
	if ocrInitMarkerValid(cfgWithDict) {
		t.Fatal("marker should be invalid when an external dict appears")
	}

	// 显式运行库配置或环境变量变化同样改变配置键。
	rtEnv := filepath.Join(root, "custom", "onnxruntime.dll")
	if err := os.MkdirAll(filepath.Dir(rtEnv), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(rtEnv, []byte("dll"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ONNXRUNTIME_LIB_PATH", rtEnv)
	if ocrInitMarkerValid(cfg) {
		t.Fatal("marker should be invalid after changing runtime preference")
	}
	t.Setenv("ONNXRUNTIME_LIB_PATH", "")
	cfgExplicitRT := ocrTestNormalizedConfig(t, OCRConfig{RuntimePath: rtEnv})
	m = validMarker()
	m.ConfigKey = ocrInitConfigKey(cfgExplicitRT)
	ocrTestWriteMarker(t, m)
	if !ocrInitMarkerValid(cfgExplicitRT) {
		t.Fatal("marker should be valid for matching explicit runtime config")
	}
	if ocrInitMarkerValid(cfg) {
		t.Fatal("marker should be invalid for differing runtime config")
	}
	m.ConfigKey = ocrInitConfigKey(cfg)
	ocrTestWriteMarker(t, m)
	if !ocrInitMarkerValid(cfg) {
		t.Fatal("restored marker should be valid")
	}
}

const (
	ocrLifecycleHelperEnv = "MOUSECLICK_OCR_LIFECYCLE_HELPER"
	ocrLifecycleRootEnv   = "MOUSECLICK_OCR_TEST_ROOT"
)

// TestOCRInitLifecycle 在子进程中执行真实的内嵌模型 / ONNX Runtime 初始化生命周期：
// Windows 加载后的 DLL 会被进程锁定，子进程退出后父测试才能干净清理临时目录。
func TestOCRInitLifecycle(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("本地 OCR 运行时仅支持 Windows")
	}
	if !ocrEmbeddedModelsAvailable() || !ocrEmbeddedRuntimeAvailable() {
		t.Skip("默认构建不内嵌模型/运行时；使用 go test -tags embedocr 覆盖")
	}
	if testing.Short() {
		t.Skip("skip real embedded OCR initialization in -short mode")
	}
	if os.Getenv(ocrLifecycleHelperEnv) == "1" {
		ocrTestRunInitLifecycle(t)
		return
	}
	if ocrPromptAvailable() {
		t.Fatal("headless test process must not enable the OCR init prompt window")
	}

	root := t.TempDir()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("resolve test executable: %v", err)
	}
	cmd := exec.Command(exe, "-test.run=^TestOCRInitLifecycle$", "-test.count=1", "-test.timeout=120s")
	cmd.Env = append(os.Environ(), ocrLifecycleHelperEnv+"=1", ocrLifecycleRootEnv+"="+root)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("OCR init lifecycle helper failed: %v\n%s", err, out)
	}
}

func ocrTestRunInitLifecycle(t *testing.T) {
	if ocrPromptAvailable() {
		t.Fatal("headless test process must not enable the OCR init prompt window")
	}
	root := os.Getenv(ocrLifecycleRootEnv)
	if root == "" {
		t.Fatal("missing lifecycle test root directory")
	}
	localDir := filepath.Join(root, "localappdata")
	modelDir := filepath.Join(root, "models")
	ocrTestSetAppData(t, localDir)
	t.Setenv("MOUSECLICK_OCR_DIR", modelDir)
	t.Setenv("ONNXRUNTIME_LIB_PATH", "")

	var hookMu sync.Mutex
	begins := 0
	var hookFn func(stage string)
	prevHook := ocrInitTestHook
	ocrInitTestHook = func(stage string) {
		hookMu.Lock()
		if stage == "begin" {
			begins++
		}
		fn := hookFn
		hookMu.Unlock()
		if fn != nil {
			fn(stage)
		}
	}
	t.Cleanup(func() { ocrInitTestHook = prevHook })

	initCount := func() int {
		hookMu.Lock()
		defer hookMu.Unlock()
		return begins
	}
	setHook := func(fn func(stage string)) {
		hookMu.Lock()
		hookFn = fn
		hookMu.Unlock()
	}

	cfgDefault := ocrTestNormalizedConfig(t, OCRConfig{})
	detPath := cfgDefault.DetModel
	recPath := cfgDefault.RecModel
	markerPath := ocrInitMarkerPath()

	// 首次使用：释放模型和运行时，加载引擎并写入完成标记。
	if _, err := os.Stat(markerPath); !os.IsNotExist(err) {
		t.Fatalf("marker should not exist before first use: %v", err)
	}
	eng, err := NewOCREngine(OCRConfig{})
	if err != nil {
		t.Fatalf("first NewOCREngine: %v", err)
	}
	if err := eng.Close(); err != nil {
		t.Fatalf("close first engine: %v", err)
	}
	if got := initCount(); got != 1 {
		t.Fatalf("initialization runs after first use = %d, want 1", got)
	}
	if !ocrInitMarkerValid(cfgDefault) {
		t.Fatal("marker should be valid after first use")
	}
	if st, err := os.Stat(detPath); err != nil || st.Size() != int64(len(ocrEmbeddedDetBytes)) {
		t.Fatalf("det model not extracted correctly: st=%v err=%v", st, err)
	}
	if st, err := os.Stat(recPath); err != nil || st.Size() != int64(len(ocrEmbeddedRecBytes)) {
		t.Fatalf("rec model not extracted correctly: st=%v err=%v", st, err)
	}
	rtPath := ocrRuntimeLoadedPath()
	if rtPath == "" {
		t.Fatal("ONNX Runtime should be loaded after initialization")
	}
	if _, err := os.Stat(rtPath); err != nil {
		t.Fatalf("loaded runtime path missing: %s (%v)", rtPath, err)
	}
	markerBytes, err := os.ReadFile(markerPath)
	if err != nil {
		t.Fatal(err)
	}
	var marker ocrInitMarker
	if err := json.Unmarshal(markerBytes, &marker); err != nil {
		t.Fatalf("decode marker: %v", err)
	}
	if marker.AssetVersion != ocrAssetVersion || marker.ConfigKey != ocrInitConfigKey(cfgDefault) {
		t.Fatalf("unexpected marker content: %+v", marker)
	}
	if len(marker.Files) < 3 {
		t.Fatalf("marker files = %+v, want models and runtime", marker.Files)
	}

	// 再次使用（等同下次启动且标记有效）：不再执行初始化、不改写标记。
	if eng, err := NewOCREngine(OCRConfig{}); err != nil {
		t.Fatalf("second NewOCREngine: %v", err)
	} else if err := eng.Close(); err != nil {
		t.Fatalf("close second engine: %v", err)
	}
	if got := initCount(); got != 1 {
		t.Fatalf("valid marker should skip initialization, runs=%d", got)
	}
	againBytes, err := os.ReadFile(markerPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(againBytes) != string(markerBytes) {
		t.Fatal("marker was rewritten even though initialization was skipped")
	}

	// 标记中的资源版本不匹配会触发重新初始化。
	oldVersion := marker
	oldVersion.AssetVersion = "stale-version"
	ocrTestWriteMarker(t, oldVersion)
	if ocrInitMarkerValid(cfgDefault) {
		t.Fatal("stale marker should be invalid")
	}
	if eng, err := NewOCREngine(OCRConfig{}); err != nil {
		t.Fatalf("NewOCREngine after version mismatch: %v", err)
	} else if err := eng.Close(); err != nil {
		t.Fatal(err)
	}
	if got := initCount(); got != 2 {
		t.Fatalf("version mismatch should reinitialize, runs=%d want 2", got)
	}
	if !ocrInitMarkerValid(cfgDefault) {
		t.Fatal("marker should be refreshed after version mismatch")
	}

	// 默认模型缓存被截断（非空但损坏）时，重新初始化并修复内嵌模型。
	if err := os.Truncate(detPath, 1024); err != nil {
		t.Fatal(err)
	}
	if ocrInitMarkerValid(cfgDefault) {
		t.Fatal("marker should detect truncated model file size")
	}
	if eng, err := NewOCREngine(OCRConfig{}); err != nil {
		t.Fatalf("NewOCREngine with truncated det model: %v", err)
	} else if err := eng.Close(); err != nil {
		t.Fatal(err)
	}
	if got := initCount(); got != 3 {
		t.Fatalf("truncated model should trigger one initialization, runs=%d want 3", got)
	}
	if !ocrInitMarkerValid(cfgDefault) {
		t.Fatal("marker should be valid after repairing truncated model")
	}
	if st, err := os.Stat(detPath); err != nil || st.Size() != int64(len(ocrEmbeddedDetBytes)) {
		t.Fatalf("truncated det model was not repaired: st=%v err=%v", st, err)
	}
	if !ocrFileEqualsBytes(detPath, ocrEmbeddedDetBytes) {
		t.Fatal("repaired det model bytes differ from embedded model")
	}

	// 模型文件缺失时重新释放。
	if err := os.Remove(recPath); err != nil {
		t.Fatal(err)
	}
	if ocrInitMarkerValid(cfgDefault) {
		t.Fatal("marker should be invalid when rec model is missing")
	}
	if eng, err := NewOCREngine(OCRConfig{}); err != nil {
		t.Fatalf("NewOCREngine with missing rec model: %v", err)
	} else if err := eng.Close(); err != nil {
		t.Fatal(err)
	}
	if got := initCount(); got != 4 {
		t.Fatalf("missing rec model should trigger one initialization, runs=%d want 4", got)
	}
	if !ocrInitMarkerValid(cfgDefault) {
		t.Fatal("marker should be valid after re-extracting rec model")
	}
	if st, err := os.Stat(recPath); err != nil || st.Size() != int64(len(ocrEmbeddedRecBytes)) {
		t.Fatalf("missing rec model was not re-extracted: st=%v err=%v", st, err)
	}

	// 默认模型缓存被同大小损坏时，标记仍按大小视为有效，但加载失败会自动转入重新初始化并修复模型。
	corruptedDet := append([]byte(nil), ocrEmbeddedDetBytes...)
	for i := 0; i < 512 && i < len(corruptedDet); i++ {
		corruptedDet[i] = 0xFF
	}
	if err := os.WriteFile(detPath, corruptedDet, 0o644); err != nil {
		t.Fatal(err)
	}
	if !ocrInitMarkerValid(cfgDefault) {
		t.Fatal("same-size corruption should still pass the marker size check")
	}
	if eng, err := NewOCREngine(OCRConfig{}); err != nil {
		t.Fatalf("NewOCREngine with same-size corrupted det model: %v", err)
	} else if err := eng.Close(); err != nil {
		t.Fatal(err)
	}
	if got := initCount(); got != 5 {
		t.Fatalf("same-size corrupted model should trigger one reinitialization, runs=%d want 5", got)
	}
	if !ocrInitMarkerValid(cfgDefault) {
		t.Fatal("marker should be valid after repairing same-size corrupted model")
	}
	if !ocrFileEqualsBytes(detPath, ocrEmbeddedDetBytes) {
		t.Fatal("same-size corrupted det model was not repaired from embedded bytes")
	}

	// 配置变化（换 ModelDir，显式复用已有模型）：重新初始化并更新标记配置。
	otherModelDir := filepath.Join(root, "other-models")
	cfgOther := OCRConfig{ModelDir: otherModelDir, DetModel: detPath, RecModel: recPath}
	cfgOtherNorm := ocrTestNormalizedConfig(t, cfgOther)
	if ocrInitMarkerValid(cfgOtherNorm) {
		t.Fatal("marker should be invalid for different ModelDir config")
	}
	if eng, err := NewOCREngine(cfgOther); err != nil {
		t.Fatalf("NewOCREngine with changed config: %v", err)
	} else if err := eng.Close(); err != nil {
		t.Fatal(err)
	}
	if got := initCount(); got != 6 {
		t.Fatalf("config change should trigger one initialization, runs=%d want 6", got)
	}
	if !ocrInitMarkerValid(cfgOtherNorm) {
		t.Fatal("marker should match changed config after reinitialization")
	}
	if ocrInitMarkerValid(cfgDefault) {
		t.Fatal("old config marker should be invalid after config change")
	}

	// 并发首次使用共享同一次初始化：只进入初始化一次，两个调用都成功。
	localConc := filepath.Join(root, "local-concurrent")
	modelConc := filepath.Join(root, "models-concurrent")
	ocrTestSetAppData(t, localConc)
	t.Setenv("MOUSECLICK_OCR_DIR", modelConc)

	beginOnce := make(chan struct{})
	waitOnce := make(chan struct{})
	releaseInit := make(chan struct{})
	var onceMu sync.Mutex
	firstBlocked := false
	waitSignaled := false
	setHook(func(stage string) {
		onceMu.Lock()
		if stage == "wait" && !waitSignaled {
			waitSignaled = true
			close(waitOnce)
		}
		if stage != "begin" || firstBlocked {
			onceMu.Unlock()
			return
		}
		firstBlocked = true
		close(beginOnce)
		onceMu.Unlock()
		<-releaseInit
	})
	concBefore := initCount()
	type result struct {
		engine *OCREngine
		err    error
	}
	results := make(chan result, 2)
	go func() {
		e, err := NewOCREngine(OCRConfig{})
		results <- result{e, err}
	}()
	<-beginOnce
	go func() {
		e, err := NewOCREngine(OCRConfig{})
		results <- result{e, err}
	}()
	// 等第二个调用确认加入正在进行中的初始化，再放行第一次初始化。
	<-waitOnce
	close(releaseInit)
	for i := 0; i < 2; i++ {
		res := <-results
		if res.err != nil {
			t.Fatalf("concurrent NewOCREngine: %v", res.err)
		}
		if res.engine != nil {
			if err := res.engine.Close(); err != nil {
				t.Fatalf("close concurrent engine: %v", err)
			}
		}
	}
	setHook(nil)
	if got := initCount() - concBefore; got != 1 {
		t.Fatalf("concurrent initialization runs = %d, want 1", got)
	}
	cfgConc := ocrTestNormalizedConfig(t, OCRConfig{})
	if !ocrInitMarkerValid(cfgConc) {
		t.Fatal("concurrent initialization should finish with a valid marker")
	}

	// 初始化失败不写标记，允许后续重试；修复文件后同一配置可成功初始化。
	failDir := filepath.Join(root, "fail")
	if err := os.MkdirAll(failDir, 0o755); err != nil {
		t.Fatal(err)
	}
	badDet := filepath.Join(failDir, "bad-det.onnx")
	if err := os.WriteFile(badDet, []byte("not-an-onnx-model"), 0o644); err != nil {
		t.Fatal(err)
	}
	failCfg := OCRConfig{DetModel: badDet, RecModel: recPath}
	failCfgNorm := ocrTestNormalizedConfig(t, failCfg)
	if ocrInitMarkerValid(failCfgNorm) {
		t.Fatal("marker should be invalid for failure config")
	}
	failMarkerPath := ocrInitMarkerPath()
	for attempt := 0; attempt < 2; attempt++ {
		before := initCount()
		if eng, err := NewOCREngine(failCfg); err == nil {
			_ = eng.Close()
			t.Fatalf("attempt %d: NewOCREngine should fail for corrupt explicit det model", attempt+1)
		} else if !strings.Contains(err.Error(), "检测模型") {
			t.Fatalf("attempt %d: unexpected error: %v", attempt+1, err)
		}
		if got := initCount() - before; got != 1 {
			t.Fatalf("attempt %d: failed initialization should run once, got %d", attempt+1, got)
		}
		if _, err := os.Stat(failMarkerPath); !os.IsNotExist(err) {
			t.Fatalf("attempt %d: failed initialization must not leave a marker: %v", attempt+1, err)
		}
		if ocrInitMarkerValid(failCfgNorm) {
			t.Fatalf("attempt %d: failed initialization must not be considered initialized", attempt+1)
		}
	}
	if err := os.WriteFile(badDet, ocrEmbeddedDetBytes, 0o644); err != nil {
		t.Fatalf("repair bad det model: %v", err)
	}
	beforeRetry := initCount()
	if eng, err := NewOCREngine(failCfg); err != nil {
		t.Fatalf("retry after fixing det model: %v", err)
	} else if err := eng.Close(); err != nil {
		t.Fatal(err)
	}
	if got := initCount() - beforeRetry; got != 1 {
		t.Fatalf("retry initialization runs = %d, want 1", got)
	}
	if !ocrInitMarkerValid(failCfgNorm) {
		t.Fatal("marker should be valid after successful retry")
	}

	// 并发调用遇到初始化失败时共享同一次尝试与错误，不重复初始化，也不写标记；后续调用仍可重试成功。
	concFailDet := filepath.Join(failDir, "concurrent-bad-det.onnx")
	if err := os.WriteFile(concFailDet, []byte("still-not-an-onnx-model"), 0o644); err != nil {
		t.Fatal(err)
	}
	concFailCfg := OCRConfig{DetModel: concFailDet, RecModel: recPath}
	concFailCfgNorm := ocrTestNormalizedConfig(t, concFailCfg)
	if ocrInitMarkerValid(concFailCfgNorm) {
		t.Fatal("marker should be invalid for concurrent failure config")
	}

	beginFail := make(chan struct{})
	waitFail := make(chan struct{})
	releaseFail := make(chan struct{})
	var failOnceMu sync.Mutex
	failFirstBlocked := false
	failWaitSignaled := false
	setHook(func(stage string) {
		failOnceMu.Lock()
		if stage == "wait" && !failWaitSignaled {
			failWaitSignaled = true
			close(waitFail)
		}
		if stage != "begin" || failFirstBlocked {
			failOnceMu.Unlock()
			return
		}
		failFirstBlocked = true
		close(beginFail)
		failOnceMu.Unlock()
		<-releaseFail
	})
	failBefore := initCount()
	failResults := make(chan result, 2)
	go func() {
		e, err := NewOCREngine(concFailCfg)
		failResults <- result{e, err}
	}()
	<-beginFail
	go func() {
		e, err := NewOCREngine(concFailCfg)
		failResults <- result{e, err}
	}()
	<-waitFail
	close(releaseFail)
	var firstFailErr error
	for i := 0; i < 2; i++ {
		res := <-failResults
		if res.err == nil {
			if res.engine != nil {
				_ = res.engine.Close()
			}
			t.Fatal("concurrent failing initialization unexpectedly succeeded")
		}
		if !strings.Contains(res.err.Error(), "检测模型") {
			t.Fatalf("concurrent failure error = %v, want model load failure", res.err)
		}
		if firstFailErr == nil {
			firstFailErr = res.err
		} else if res.err != firstFailErr {
			t.Fatalf("concurrent waiters should share the same initialization error")
		}
		if res.engine != nil {
			_ = res.engine.Close()
		}
	}
	setHook(nil)
	if got := initCount() - failBefore; got != 1 {
		t.Fatalf("concurrent failing initialization runs = %d, want 1", got)
	}
	if _, err := os.Stat(failMarkerPath); !os.IsNotExist(err) {
		t.Fatalf("concurrent failed initialization must not leave a marker: %v", err)
	}
	if ocrInitMarkerValid(concFailCfgNorm) {
		t.Fatal("concurrent failed initialization must not be considered initialized")
	}
	if err := os.WriteFile(concFailDet, ocrEmbeddedDetBytes, 0o644); err != nil {
		t.Fatalf("repair concurrent bad det model: %v", err)
	}
	retryBefore := initCount()
	if eng, err := NewOCREngine(concFailCfg); err != nil {
		t.Fatalf("retry after concurrent failure: %v", err)
	} else if err := eng.Close(); err != nil {
		t.Fatal(err)
	}
	if got := initCount() - retryBefore; got != 1 {
		t.Fatalf("retry after concurrent failure runs = %d, want 1", got)
	}
	if !ocrInitMarkerValid(concFailCfgNorm) {
		t.Fatal("marker should be valid after retrying concurrent failure config")
	}
}
