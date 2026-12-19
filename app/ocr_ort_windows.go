//go:build windows

package app

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"github.com/ebitengine/purego"
)

// 本文件通过 purego 动态加载 onnxruntime.dll，并只声明 OCR 用到的
// ONNX Runtime C API 函数（不需要 CGO，兼容 Go 1.20）。
// OrtApi 的函数表布局来自 onnxruntime_c_api.h，按函数声明顺序追加，
// 下方索引即 pure-onnx generated 代码里的 Function 编号（从 1 开始）。

const (
	ocrORTLoggingLevelError = 3
	ocrORTGraphOptimizeAll  = 99
	ocrORTTensorTypeFloat32 = 1
	ocrORTAPIVersionMax     = 22
	ocrORTAPIVersionMin     = 15
)

var (
	ocrORTMu       sync.Mutex
	ocrORTInstance *ortRuntime

	// CreateEnv 的 logid 必须是 NUL 结尾的 C 字符串；包级变量保证一直存活。
	ocrORTLogID = []byte("mouseclick-ocr\x00")
)

// ortAPIBase 对应 C 结构体 OrtApiBase。
type ortAPIBase struct {
	GetApi           uintptr
	GetVersionString uintptr
}

// ortRuntime 是进程内共享的 ONNX Runtime 环境。
// env 与默认 allocator 在进程生命周期内保持有效；各 OCREngine 只释放自己的会话。
type ortRuntime struct {
	dllHandle uintptr
	path      string
	api       unsafe.Pointer
	env       uintptr
	alloc     uintptr

	version    string
	apiVersion int

	fnGetErrorCode                   func(uintptr) int32
	fnGetErrorMessage                func(uintptr) *byte
	fnCreateEnv                      func(uintptr, *byte, *uintptr) uintptr
	fnCreateSession                  func(uintptr, *uint16, uintptr, *uintptr) uintptr
	fnRun                            func(uintptr, uintptr, *uintptr, *uintptr, uintptr, *uintptr, uintptr, *uintptr) uintptr
	fnCreateSessionOptions           func(*uintptr) uintptr
	fnSetGraphOptimizationLevel      func(uintptr, uintptr) uintptr
	fnSetIntraOpNumThreads           func(uintptr, uintptr) uintptr
	fnCreateTensorAsOrtValue         func(uintptr, *int64, uintptr, uintptr, *uintptr) uintptr
	fnGetTensorMutableData           func(uintptr, *unsafe.Pointer) uintptr
	fnGetDimensionsCount             func(uintptr, *uintptr) uintptr
	fnGetDimensions                  func(uintptr, *int64, uintptr) uintptr
	fnGetTensorTypeAndShape          func(uintptr, *uintptr) uintptr
	fnGetAllocatorWithDefaultOptions func(*uintptr) uintptr
	fnReleaseStatus                  func(uintptr)
	fnReleaseSession                 func(uintptr)
	fnReleaseValue                   func(uintptr)
	fnReleaseTensorTypeAndShapeInfo  func(uintptr)
	fnReleaseSessionOptions          func(uintptr)
	fnAppendDML                      func(uintptr, uintptr) uintptr // SessionOptionsAppendExecutionProvider_DML（GPU 版运行时才有）
}

// ortSession 封装一个 ONNX Runtime 推理会话。
type ortSession struct {
	rt *ortRuntime
	// handle 是 OrtSession*（C 指针以 uintptr 保存并原样传回 runtime）。
	handle      uintptr
	inputNameC  []byte
	outputNameC []byte
}

func ocrORTErrorf(format string, args ...interface{}) error {
	return fmt.Errorf(format, args...)
}

// getORTRuntime 懒加载 onnxruntime.dll。preferredPath 非空时只使用该路径
// （调用方已从配置或环境变量取出）；否则按 exe 目录、模型目录、默认 OCR
// 目录等顺序搜索，仍未找到时自动释放内嵌的运行时 DLL 再加载。
func getORTRuntime(preferredPath, modelDir string) (*ortRuntime, error) {
	ocrORTMu.Lock()
	defer ocrORTMu.Unlock()
	if ocrORTInstance != nil {
		if preferredPath != "" && ocrORTInstance.path != "" &&
			!strings.EqualFold(filepath.Clean(preferredPath), filepath.Clean(ocrORTInstance.path)) {
			return nil, ocrORTErrorf("ONNX Runtime 已加载（%s），切换运行时路径需重启程序", ocrORTInstance.path)
		}
		return ocrORTInstance, nil
	}

	if preferredPath != "" {
		rt, err := ocrLoadORTRuntimeFile(preferredPath)
		if err != nil {
			return nil, ocrORTErrorf("加载 ONNX Runtime 失败（%s）：%v", preferredPath, err)
		}
		ocrORTInstance = rt
		return rt, nil
	}

	var candidates []string
	seen := make(map[string]bool)
	addDir := func(dir string) {
		if strings.TrimSpace(dir) == "" {
			return
		}
		p := filepath.Join(dir, "onnxruntime.dll")
		key := strings.ToLower(filepath.Clean(p))
		if seen[key] {
			return
		}
		seen[key] = true
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			candidates = append(candidates, p)
		}
	}
	if exe, err := os.Executable(); err == nil {
		addDir(filepath.Dir(exe))
	}
	addDir(modelDir)
	addDir(OCRDefaultDir())
	addDir(OCRDefaultRuntimeDir())
	addDir(appDataDir())

	var tried []string
	for _, p := range candidates {
		rt, err := ocrLoadORTRuntimeFile(p)
		if err == nil {
			ocrORTInstance = rt
			return rt, nil
		}
		tried = append(tried, fmt.Sprintf("%s (%v)", p, err))
	}

	// 让 Windows 按当前目录 / PATH 搜索外部运行时。
	if rt, err := ocrLoadORTRuntimeFile("onnxruntime.dll"); err == nil {
		ocrORTInstance = rt
		return rt, nil
	} else {
		tried = append(tried, fmt.Sprintf("onnxruntime.dll (%v)", err))
	}

	// 最后释放并加载内嵌的 ONNX Runtime 及依赖 DLL。
	if p, err := ocrExtractEmbeddedRuntime(); err != nil {
		tried = append(tried, fmt.Sprintf("释放内嵌 ONNX Runtime (%v)", err))
	} else if rt, err := ocrLoadORTRuntimeFile(p); err != nil {
		tried = append(tried, fmt.Sprintf("%s (%v)", p, err))
	} else {
		ocrORTInstance = rt
		return rt, nil
	}

	msg := "未能加载 ONNX Runtime 动态库 onnxruntime.dll（内嵌运行时释放失败或不可用）；请确认默认运行时目录可写，或设置 ONNXRUNTIME_LIB_PATH / OCRConfig.RuntimePath 指定外部 onnxruntime.dll（也可运行 scripts/fetch-ocr.ps1 下载）"
	if len(tried) > 0 {
		msg += "。已尝试：" + strings.Join(tried, "；")
	}
	return nil, ocrORTErrorf("%s", msg)
}

var (
	ocrKernel32DLL           = syscall.NewLazyDLL("kernel32.dll")
	ocrProcLoadLibraryExW    = ocrKernel32DLL.NewProc("LoadLibraryExW")
	ocrProcFreeLibrary       = ocrKernel32DLL.NewProc("FreeLibrary")
	ocrProcGetModuleFileName = ocrKernel32DLL.NewProc("GetModuleFileNameW")
)

const ocrLoadWithAlteredSearchPath = 0x00000008

// ocrLoadLibrary 用 LoadLibraryExW(LOAD_WITH_ALTERED_SEARCH_PATH) 加载完整路径的 DLL，
// 让 onnxruntime.dll 的依赖（providers_shared 与内嵌 VC++ 运行时）优先从同目录解析。
func ocrLoadLibrary(path string) (uintptr, error) {
	if !strings.ContainsAny(path, `\/`) {
		h, err := syscall.LoadLibrary(path)
		if err != nil {
			return 0, err
		}
		return uintptr(h), nil
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return 0, err
	}
	ptr, err := syscall.UTF16PtrFromString(abs)
	if err != nil {
		return 0, err
	}
	r1, _, e1 := ocrProcLoadLibraryExW.Call(uintptr(unsafe.Pointer(ptr)), 0, ocrLoadWithAlteredSearchPath)
	runtime.KeepAlive(ptr)
	if r1 == 0 {
		if e1 != nil && e1 != syscall.Errno(0) {
			return 0, e1
		}
		return 0, syscall.EINVAL
	}
	return r1, nil
}

func ocrFreeLibrary(handle uintptr) {
	if handle != 0 {
		_, _, _ = ocrProcFreeLibrary.Call(handle)
	}
}

func ocrLoadORTRuntimeFile(path string) (*ortRuntime, error) {
	if path == "" {
		return nil, ocrORTErrorf("路径为空")
	}
	handle, err := ocrLoadLibrary(path)
	if err != nil {
		return nil, err
	}
	rt, err := ocrInitRuntime(handle)
	if err != nil {
		ocrFreeLibrary(handle)
		return nil, err
	}
	rt.dllHandle = handle
	rt.path = ocrModuleFilePath(handle)
	if rt.path == "" {
		if abs, absErr := filepath.Abs(path); absErr == nil {
			rt.path = abs
		} else {
			rt.path = path
		}
	}
	return rt, nil
}

// ocrModuleFilePath 读取已加载 DLL 的完整路径；用于初始化标记记录实际使用的运行时。
func ocrModuleFilePath(handle uintptr) string {
	if handle == 0 {
		return ""
	}
	buf := make([]uint16, 512)
	for len(buf) < 32768 {
		n, _, _ := ocrProcGetModuleFileName.Call(handle, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
		if n == 0 {
			return ""
		}
		if int(n) < len(buf) {
			return syscall.UTF16ToString(buf[:n])
		}
		buf = make([]uint16, len(buf)*2)
	}
	return ""
}

// ocrRuntimeLoadedPath 返回当前进程已加载的 onnxruntime.dll 实际路径；未加载时为空。
func ocrRuntimeLoadedPath() string {
	ocrORTMu.Lock()
	defer ocrORTMu.Unlock()
	if ocrORTInstance == nil {
		return ""
	}
	return ocrORTInstance.path
}

func ocrInitRuntime(dllHandle uintptr) (*ortRuntime, error) {
	addr, err := syscall.GetProcAddress(syscall.Handle(dllHandle), "OrtGetApiBase")
	if err != nil {
		return nil, ocrORTErrorf("缺少 OrtGetApiBase 导出（不是 ONNX Runtime 库？）")
	}

	var ortGetApiBase func() *ortAPIBase
	purego.RegisterFunc(&ortGetApiBase, uintptr(addr))
	base := ortGetApiBase()
	if base == nil {
		return nil, ocrORTErrorf("OrtGetApiBase 返回空指针")
	}
	if base.GetApi == 0 {
		return nil, ocrORTErrorf("OrtApiBase.GetApi 为空")
	}

	var getVersionString func() *byte
	if base.GetVersionString != 0 {
		purego.RegisterFunc(&getVersionString, base.GetVersionString)
	}
	version := ""
	if getVersionString != nil {
		version = ocrCString(getVersionString())
	}

	var getApi func(uint32) unsafe.Pointer
	purego.RegisterFunc(&getApi, base.GetApi)

	var api unsafe.Pointer
	apiVersion := 0
	for v := ocrORTAPIVersionMax; v >= ocrORTAPIVersionMin; v-- {
		if p := getApi(uint32(v)); p != nil {
			api = p
			apiVersion = v
			break
		}
	}
	if api == nil {
		return nil, ocrORTErrorf("ONNX Runtime %s 不支持所需的 C API 版本（%d..%d）", version, ocrORTAPIVersionMin, ocrORTAPIVersionMax)
	}

	rt := &ortRuntime{api: api, version: version, apiVersion: apiVersion}
	// DirectML 执行提供器是 GPU 版 ONNX Runtime 额外导出的 C 函数；CPU 版没有这个导出。
	// 官方 DirectML wheel 使用 OrtSessionOptionsAppendExecutionProvider_DML，
	// 部分构建/旧文档使用 SessionOptionsAppendExecutionProvider_DML，两种都尝试。
	for _, name := range []string{"OrtSessionOptionsAppendExecutionProvider_DML", "SessionOptionsAppendExecutionProvider_DML"} {
		if addr, err := syscall.GetProcAddress(syscall.Handle(dllHandle), name); err == nil && addr != 0 {
			var fnAppendDML func(uintptr, uintptr) uintptr
			purego.RegisterFunc(&fnAppendDML, uintptr(addr))
			rt.fnAppendDML = fnAppendDML
			break
		}
	}
	apiFn := func(index int) uintptr {
		return *(*uintptr)(unsafe.Add(api, uintptr(index-1)*unsafe.Sizeof(uintptr(0))))
	}
	register := func(fptr interface{}, name string, index int) error {
		p := apiFn(index)
		if p == 0 {
			return ocrORTErrorf("ONNX Runtime API 函数 %s（#%d）为空", name, index)
		}
		purego.RegisterFunc(fptr, p)
		return nil
	}

	regs := []struct {
		fptr  interface{}
		name  string
		index int
	}{
		{&rt.fnGetErrorCode, "GetErrorCode", 2},
		{&rt.fnGetErrorMessage, "GetErrorMessage", 3},
		{&rt.fnCreateEnv, "CreateEnv", 4},
		{&rt.fnCreateSession, "CreateSession", 8},
		{&rt.fnRun, "Run", 10},
		{&rt.fnCreateSessionOptions, "CreateSessionOptions", 11},
		{&rt.fnSetGraphOptimizationLevel, "SetSessionGraphOptimizationLevel", 24},
		{&rt.fnSetIntraOpNumThreads, "SetIntraOpNumThreads", 25},
		{&rt.fnCreateTensorAsOrtValue, "CreateTensorAsOrtValue", 49},
		{&rt.fnGetTensorMutableData, "GetTensorMutableData", 52},
		{&rt.fnGetDimensionsCount, "GetDimensionsCount", 62},
		{&rt.fnGetDimensions, "GetDimensions", 63},
		{&rt.fnGetTensorTypeAndShape, "GetTensorTypeAndShape", 66},
		{&rt.fnGetAllocatorWithDefaultOptions, "GetAllocatorWithDefaultOptions", 79},
		{&rt.fnReleaseStatus, "ReleaseStatus", 94},
		{&rt.fnReleaseSession, "ReleaseSession", 96},
		{&rt.fnReleaseValue, "ReleaseValue", 97},
		{&rt.fnReleaseTensorTypeAndShapeInfo, "ReleaseTensorTypeAndShapeInfo", 100},
		{&rt.fnReleaseSessionOptions, "ReleaseSessionOptions", 101},
	}
	for _, r := range regs {
		if err := register(r.fptr, r.name, r.index); err != nil {
			return nil, err
		}
	}

	if err := rt.check(rt.fnCreateEnv(ocrORTLoggingLevelError, &ocrORTLogID[0], &rt.env), "创建环境"); err != nil {
		return nil, err
	}
	if rt.env == 0 {
		return nil, ocrORTErrorf("ONNX Runtime 创建环境返回空句柄")
	}
	if err := rt.check(rt.fnGetAllocatorWithDefaultOptions(&rt.alloc), "获取默认分配器"); err != nil {
		return nil, err
	}
	if rt.alloc == 0 {
		return nil, ocrORTErrorf("ONNX Runtime 默认分配器为空")
	}
	return rt, nil
}

// ocrCString 读取 C 侧以 NUL 结尾的 UTF-8 字符串。
func ocrCString(p *byte) string {
	if p == nil {
		return ""
	}
	base := unsafe.Pointer(p)
	buf := make([]byte, 0, 64)
	for i := 0; i < 1<<20; i++ {
		b := *(*byte)(unsafe.Add(base, i))
		if b == 0 {
			break
		}
		buf = append(buf, b)
	}
	return string(buf)
}

func (rt *ortRuntime) check(status uintptr, what string) error {
	if status == 0 {
		return nil
	}
	code := rt.fnGetErrorCode(status)
	msg := ocrCString(rt.fnGetErrorMessage(status))
	rt.fnReleaseStatus(status)
	if msg == "" {
		msg = "未知错误"
	}
	return ocrORTErrorf("ONNX Runtime %s失败（错误码 %d）：%s", what, code, msg)
}

// newORTSession 加载 ONNX 模型并创建推理会话；useDML 时尝试附加 DirectML 并提供回退说明。
func newORTSession(rt *ortRuntime, modelPath, inputName, outputName string, threads int, useDML bool) (*ortSession, string, string, error) {
	if rt == nil {
		return nil, "", "", ocrORTErrorf("ONNX Runtime 未初始化")
	}
	if inputName == "" || outputName == "" {
		return nil, "", "", ocrORTErrorf("模型输入/输出张量名不能为空")
	}
	st, err := os.Stat(modelPath)
	if err != nil {
		return nil, "", "", ocrORTErrorf("OCR 模型文件不可用：%s（%v）", modelPath, err)
	}
	if st.IsDir() {
		return nil, "", "", ocrORTErrorf("OCR 模型路径是目录而不是文件：%s", modelPath)
	}
	absPath, err := filepath.Abs(modelPath)
	if err != nil {
		absPath = modelPath
	}

	var opts uintptr
	if err := rt.check(rt.fnCreateSessionOptions(&opts), "创建会话选项"); err != nil {
		return nil, "", "", err
	}
	if opts == 0 {
		return nil, "", "", ocrORTErrorf("ONNX Runtime 创建会话选项返回空句柄")
	}
	defer rt.fnReleaseSessionOptions(opts)

	if err := rt.check(rt.fnSetGraphOptimizationLevel(opts, ocrORTGraphOptimizeAll), "设置图优化级别"); err != nil {
		return nil, "", "", err
	}
	if threads > 0 {
		if err := rt.check(rt.fnSetIntraOpNumThreads(opts, uintptr(threads)), "设置推理线程数"); err != nil {
			return nil, "", "", err
		}
	}

	provider := "CPU"
	note := ""
	if useDML {
		if rt.fnAppendDML == nil {
			note = "当前 ONNX Runtime 不含 DirectML（CPU 版），已回退 CPU"
		} else if err := rt.check(rt.fnAppendDML(opts, 0), "启用 DirectML"); err != nil {
			note = "启用 DirectML 失败，已回退 CPU：" + err.Error()
		} else {
			provider = "DirectML"
		}
	}

	pathPtr, err := syscall.UTF16PtrFromString(absPath)
	if err != nil {
		return nil, provider, note, ocrORTErrorf("模型路径包含无效字符：%s", absPath)
	}
	var handle uintptr
	status := rt.fnCreateSession(rt.env, pathPtr, opts, &handle)
	runtime.KeepAlive(pathPtr)
	if err := rt.check(status, "加载模型 "+filepath.Base(modelPath)); err != nil {
		return nil, provider, note, err
	}
	if handle == 0 {
		return nil, provider, note, ocrORTErrorf("ONNX Runtime 创建会话返回空句柄：%s", absPath)
	}
	return &ortSession{
		rt:          rt,
		handle:      handle,
		inputNameC:  append([]byte(inputName), 0),
		outputNameC: append([]byte(outputName), 0),
	}, provider, note, nil
}

// Close 释放当前会话的 native 资源，可重复调用。
func (s *ortSession) Close() error {
	if s == nil || s.handle == 0 || s.rt == nil {
		return nil
	}
	s.rt.fnReleaseSession(s.handle)
	s.handle = 0
	s.inputNameC = nil
	s.outputNameC = nil
	return nil
}

// runORTFloat32 以 float32 NCHW 张量运行单输入单输出模型，返回输出形状与数据副本。
// 输出张量由 ONNX Runtime 自行按动态形状分配（Run 的 outputs 传 nullptr）。
func runORTFloat32(s *ortSession, shape []int64, data []float32) ([]int64, []float32, error) {
	if s == nil || s.rt == nil || s.handle == 0 {
		return nil, nil, ocrORTErrorf("OCR 推理会话已关闭")
	}
	rt := s.rt
	if len(shape) == 0 {
		return nil, nil, ocrORTErrorf("输入张量形状为空")
	}
	elements := int64(1)
	for _, d := range shape {
		if d <= 0 {
			return nil, nil, ocrORTErrorf("输入张量形状非法：%v", shape)
		}
		if elements > (1<<31)/d {
			return nil, nil, ocrORTErrorf("输入张量过大：%v", shape)
		}
		elements *= d
	}
	if elements != int64(len(data)) {
		return nil, nil, ocrORTErrorf("输入张量元素数不匹配：形状 %v 需要 %d，实际 %d", shape, elements, len(data))
	}
	if len(s.inputNameC) == 0 || len(s.outputNameC) == 0 {
		return nil, nil, ocrORTErrorf("OCR 推理会话已关闭")
	}

	var input uintptr
	if err := rt.check(rt.fnCreateTensorAsOrtValue(rt.alloc, &shape[0], uintptr(len(shape)), ocrORTTensorTypeFloat32, &input), "创建输入张量"); err != nil {
		return nil, nil, err
	}
	runtime.KeepAlive(shape)
	if input == 0 {
		return nil, nil, ocrORTErrorf("ONNX Runtime 创建输入张量返回空句柄")
	}
	defer rt.fnReleaseValue(input)

	var dataPtr unsafe.Pointer
	if err := rt.check(rt.fnGetTensorMutableData(input, &dataPtr), "获取输入张量内存"); err != nil {
		return nil, nil, err
	}
	runtime.KeepAlive(&dataPtr)
	if dataPtr == nil {
		return nil, nil, ocrORTErrorf("ONNX Runtime 输入张量内存为空")
	}
	copy(unsafe.Slice((*float32)(dataPtr), len(data)), data)
	runtime.KeepAlive(data)

	inNames := [1]uintptr{uintptr(unsafe.Pointer(&s.inputNameC[0]))}
	outNames := [1]uintptr{uintptr(unsafe.Pointer(&s.outputNameC[0]))}
	inputs := [1]uintptr{input}
	outputs := [1]uintptr{0}

	status := rt.fnRun(
		s.handle, 0,
		&inNames[0], &inputs[0], 1,
		&outNames[0], 1,
		&outputs[0],
	)
	runtime.KeepAlive(inNames)
	runtime.KeepAlive(outNames)
	runtime.KeepAlive(inputs)
	runtime.KeepAlive(&outputs)
	runtime.KeepAlive(s)
	if err := rt.check(status, "推理"); err != nil {
		if outputs[0] != 0 {
			rt.fnReleaseValue(outputs[0])
		}
		return nil, nil, err
	}
	outValue := outputs[0]
	if outValue == 0 {
		return nil, nil, ocrORTErrorf("ONNX Runtime 推理未返回输出张量")
	}
	defer rt.fnReleaseValue(outValue)

	var info uintptr
	if err := rt.check(rt.fnGetTensorTypeAndShape(outValue, &info), "读取输出形状"); err != nil {
		return nil, nil, err
	}
	if info == 0 {
		return nil, nil, ocrORTErrorf("ONNX Runtime 输出形状信息为空")
	}
	defer rt.fnReleaseTensorTypeAndShapeInfo(info)

	var ndim uintptr
	if err := rt.check(rt.fnGetDimensionsCount(info, &ndim), "读取输出维度数"); err != nil {
		return nil, nil, err
	}
	runtime.KeepAlive(&ndim)
	if ndim == 0 || ndim > 16 {
		return nil, nil, ocrORTErrorf("ONNX Runtime 输出维度数非法：%d", ndim)
	}
	outShape := make([]int64, int(ndim))
	if err := rt.check(rt.fnGetDimensions(info, &outShape[0], ndim), "读取输出维度"); err != nil {
		return nil, nil, err
	}
	runtime.KeepAlive(outShape)

	total := int64(1)
	for _, d := range outShape {
		if d <= 0 {
			return nil, nil, ocrORTErrorf("输出张量形状非法：%v", outShape)
		}
		if total > (1<<28)/d { // 防止异常模型输出导致巨额分配
			return nil, nil, ocrORTErrorf("输出张量过大：%v", outShape)
		}
		total *= d
	}

	var outPtr unsafe.Pointer
	if err := rt.check(rt.fnGetTensorMutableData(outValue, &outPtr), "获取输出张量内存"); err != nil {
		return nil, nil, err
	}
	runtime.KeepAlive(&outPtr)
	if outPtr == nil {
		return nil, nil, ocrORTErrorf("ONNX Runtime 输出张量内存为空")
	}
	outData := make([]float32, int(total))
	copy(outData, unsafe.Slice((*float32)(outPtr), int(total)))
	runtime.KeepAlive(outValue)
	return outShape, outData, nil
}
