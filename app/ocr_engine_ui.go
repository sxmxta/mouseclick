package app

import (
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/energye/lcl/lcl"
	"github.com/energye/lcl/types"
	"github.com/energye/lcl/types/colors"
)

// ---------- OCR 引擎设置：只暴露几个识别档位 + GPU 自动下载 ----------

type ocrEngineUI struct {
	ocrEngine ocrEngineSettings

	ocrEngineForm     lcl.IForm
	ocrEngineTier     lcl.IComboBox
	ocrEngineTierDesc lcl.ILabel
	ocrEngineGPU      lcl.ICheckBox
	ocrEngineStatus   lcl.ILabel
	ocrEngineError    lcl.ILabel
	ocrEngineTimer    lcl.ITimer

	gpuDownloading bool
	gpuPending     ocrEngineSettings
	gpuDone        chan struct{}
	gpuMu          sync.Mutex
	gpuProgress    int
	gpuStage       string
	gpuResultPath  string
	gpuResultErr   error
}

const (
	ocrEngineFormWidth  = 560
	ocrEngineFormHeight = 300
)

// applyOCREngineSettings 在启动时把配置交给默认 OCR 引擎。
func (m *TForm1) applyOCREngineSettings(cfg ocrEngineSettings) {
	m.ocrEngine = sanitizeOCREngineSettingsForMachine(cfg)
	if err := SetDefaultOCREngineConfig(m.ocrEngine.toOCRConfig()); err != nil {
		slogf("OCR 引擎设置未应用：%v", err)
	}
}

// sanitizeOCREngineSettingsForMachine 清理从别的机器复制来的 GPU 运行库路径：
// 文件不存在或不是 DirectML 版运行时，就清空路径，让引擎回退到内嵌 CPU 运行时。
// 保留 UseGPU 开关，用户打开 OCR 引擎设置保存一次即可重新下载。
func sanitizeOCREngineSettingsForMachine(cfg ocrEngineSettings) ocrEngineSettings {
	s := cfg.normalized()
	if !s.UseGPU || strings.TrimSpace(s.RuntimePath) == "" {
		return s
	}
	path := strings.TrimSpace(s.RuntimePath)
	if loaded := ocrRuntimeLoadedPath(); loaded != "" {
		// 本次进程已经加载过运行时；路径是否可用交给引擎判断，避免误清同名模块。
		return s
	}
	if !checkOCRDirectMLRuntime(path) {
		slogf("OCR：GPU 运行库路径无效或不是 DirectML 版本，已回退 CPU（%s）", path)
		s.RuntimePath = ""
	}
	return s
}

func (m *TForm1) openOCREngineSettings() {
	if m.engine.state() != stateStopped || m.run.state() != stateStopped {
		m.showHint("运行中不能修改 OCR 引擎设置，请先停止", true)
		return
	}
	if m.recording || lclTimerActive(m.recTimer) || m.pickLeft > 0 ||
		lclTimerActive(m.bindTimer) ||
		lclTimerActive(m.calibTimer) {
		m.showHint("正在录制/取点/框选，请等当前操作结束再打开 OCR 引擎设置", true)
		return
	}
	m.ensureOCREngineSettings()
	m.writeOCREngineFields(m.ocrEngine)
	m.setOCREngineError("", false)
	if m.gpuDownloading {
		m.setOCREngineStatus("正在下载 GPU 运行库…", false)
	} else if !ocrLocalComponentsReady() {
		m.setOCREngineStatus("OCR 组件：未安装（首次使用会自动下载，或点下方「导入 OCR 组件…」）", false)
	} else if provider, note := OCRExecutionProviderInfo(); provider != "" {
		text := "当前引擎：" + provider
		if note != "" {
			text += "（" + note + "）"
		}
		m.setOCREngineStatus(text, note != "")
	} else {
		m.setOCREngineStatus("当前引擎：未加载（保存时会自动加载）", false)
	}
	m.showOCREngineWindow()
}

func (m *TForm1) ensureOCREngineSettings() {
	if m.ocrEngineForm != nil {
		return
	}
	f := lcl.NewForm(m)
	f.SetCaption("OCR 引擎设置")
	f.SetBorderStyleToFormBorderStyle(types.BsToolWindow)
	f.SetFormStyle(types.FsStayOnTop)
	f.SetShowInTaskBar(types.StNever)
	f.SetKeyPreview(true)
	f.SetWidth(ocrEngineFormWidth)
	f.SetHeight(ocrEngineFormHeight)
	f.SetPosition(types.PoDesigned)
	f.SetOnClose(func(sender lcl.IObject, action *types.TCloseAction) { *action = types.CaHide })
	f.SetOnKeyDown(func(sender lcl.IObject, key *uint16, shift types.TShiftState) {
		if *key == 0x1B {
			*key = 0
			f.Hide()
		}
	})
	m.ocrEngineForm = f
	p := lcl.IWinControl(f)

	title := m.seqLabel(p, "OCR 引擎设置", 12, 8, 360)
	title.Font().SetStyle(types.NewSet(types.FsBold))
	title.Font().SetColor(colors.RGBToColor(40, 70, 120))

	m.seqLabel(p, "识别档位", 12, 44, 80)
	m.ocrEngineTier = m.seqCombo(p, ocrTierLabels, 1, 96, 38, 180, func(lcl.IObject) { m.onOCREngineTierChanged() })
	m.ocrEngineTier.SetHint("档位决定检测尺寸和阈值；普通使用只选这一个即可")
	m.ocrEngineTier.SetShowHint(true)
	m.ocrEngineTierDesc = m.seqLabel(p, ocrTierDescriptions[1], 12, 72, ocrEngineFormWidth-24)
	m.ocrEngineTierDesc.Font().SetColor(colors.RGBToColor(110, 110, 110))
	m.ocrEngineTierDesc.SetWordWrap(true)
	m.ocrEngineTierDesc.SetHeight(34)

	m.ocrEngineGPU = lcl.NewCheckBox(m)
	m.ocrEngineGPU.SetParent(p)
	m.ocrEngineGPU.SetCaption("使用 GPU（DirectML）")
	m.ocrEngineGPU.SetLeft(12)
	m.ocrEngineGPU.SetTop(112)
	m.ocrEngineGPU.SetWidth(260)
	m.ocrEngineGPU.SetHeight(22)
	m.ocrEngineGPU.SetHint("勾选后保存会自动下载 GPU 运行库（约 25MB）；识别模型与 CPU 共用，不需要单独设置模型目录")
	m.ocrEngineGPU.SetShowHint(true)

	gpuTip := m.seqLabel(p, "默认版不内嵌模型/运行时：首次使用 OCR 会自动下载约 46MB；离线可点「导入 OCR 组件…」选 zip。GPU 勾选后另需下载 DirectML 运行库。", 12, 140, ocrEngineFormWidth-24)
	gpuTip.Font().SetColor(colors.RGBToColor(110, 110, 110))
	gpuTip.SetWordWrap(true)
	gpuTip.SetHeight(32)

	m.ocrEngineStatus = m.seqLabel(p, "当前引擎：未加载", 12, 180, ocrEngineFormWidth-24)
	m.ocrEngineStatus.Font().SetColor(colors.RGBToColor(110, 110, 110))
	m.ocrEngineStatus.SetWordWrap(true)
	m.ocrEngineStatus.SetHeight(30)

	m.ocrEngineError = m.seqLabel(p, "", 12, 214, ocrEngineFormWidth-24)
	m.ocrEngineError.Font().SetColor(colors.RGBToColor(200, 60, 60))

	m.seqButton(p, "导入 OCR 组件…", 218, 246, 120, 30, func(lcl.IObject) { m.importOCRComponents() })
	m.seqButton(p, "关闭", 348, 246, 92, 30, func(lcl.IObject) { m.hideOCREngineSettings() })
	m.seqButton(p, "保存并应用", 448, 246, 100, 30, func(lcl.IObject) { m.saveOCREngineSettings() })

	m.ocrEngineTimer = lcl.NewTimer(m)
	m.ocrEngineTimer.SetInterval(200)
	m.ocrEngineTimer.SetEnabled(false)
	m.ocrEngineTimer.SetOnTimer(func(lcl.IObject) { m.onOCREngineDownloadTick() })
}

func (m *TForm1) showOCREngineWindow() {
	if m.ocrEngineForm == nil {
		return
	}
	waL, waT, waR, waB := screenWorkArea()
	x := m.Left() - int32(m.ocrEngineForm.Width()) - 16
	if x < waL {
		x = m.Left() + int32(m.Width()) + 16
	}
	if x+int32(m.ocrEngineForm.Width()) > waR {
		x = waR - int32(m.ocrEngineForm.Width()) - 8
	}
	y := m.Top()
	if y+int32(m.ocrEngineForm.Height()) > waB {
		y = waB - int32(m.ocrEngineForm.Height()) - 8
	}
	if y < waT {
		y = waT + 8
	}
	m.ocrEngineForm.SetLeft(x)
	m.ocrEngineForm.SetTop(y)
	m.ocrEngineForm.Show()
	m.ocrEngineForm.BringToFront()
	m.ocrEngineForm.SetFocus()
}

func (m *TForm1) hideOCREngineSettings() {
	if m.ocrEngineForm == nil {
		return
	}
	if m.ocrEngineForm.Visible() {
		m.ocrEngineForm.Hide()
	}
	if !m.gpuDownloading && m.ocrEngineTimer != nil {
		m.ocrEngineTimer.SetEnabled(false)
	}
}

func (m *TForm1) writeOCREngineFields(s ocrEngineSettings) {
	s = s.normalized()
	if m.ocrEngineTier == nil {
		return
	}
	m.ocrEngineTier.SetItemIndex(int32(ocrTierIndex(s.Tier)))
	m.ocrEngineTierDesc.SetCaption(ocrTierDescription(s.Tier))
	m.ocrEngineGPU.SetChecked(s.UseGPU)
}

func (m *TForm1) readOCREngineFields() ocrEngineSettings {
	s := m.ocrEngine
	idx := int(m.ocrEngineTier.ItemIndex())
	if idx < 0 || idx >= len(ocrTierValues) {
		idx = ocrTierIndex(ocrTierStandard)
	}
	s.Tier = ocrTierValues[idx]
	s = s.applyOCRTier()
	s.UseGPU = m.ocrEngineGPU.Checked()
	return s.normalized()
}

func (m *TForm1) onOCREngineTierChanged() {
	idx := int(m.ocrEngineTier.ItemIndex())
	if idx < 0 || idx >= len(ocrTierValues) {
		idx = 1
	}
	tier := ocrTierValues[idx]
	m.ocrEngineTierDesc.SetCaption(ocrTierDescription(tier))
	m.setOCREngineError("点「保存并应用」后生效", false)
}

func (m *TForm1) setOCREngineError(text string, isError bool) {
	if m.ocrEngineError == nil {
		return
	}
	if m.ocrEngineError.Caption() != text {
		m.ocrEngineError.SetCaption(text)
	}
	if isError {
		m.ocrEngineError.Font().SetColor(colors.RGBToColor(200, 60, 60))
	} else if text != "" {
		m.ocrEngineError.Font().SetColor(colors.RGBToColor(34, 130, 82))
	} else {
		m.ocrEngineError.Font().SetColor(colors.RGBToColor(110, 110, 110))
	}
}

func (m *TForm1) setOCREngineStatus(text string, isError bool) {
	if m.ocrEngineStatus == nil {
		return
	}
	m.ocrEngineStatus.SetCaption(text)
	if isError {
		m.ocrEngineStatus.Font().SetColor(colors.RGBToColor(190, 120, 30))
	} else {
		m.ocrEngineStatus.Font().SetColor(colors.RGBToColor(110, 110, 110))
	}
}

func (m *TForm1) setOCREngineControlsEnabled(on bool) {
	if m.ocrEngineTier != nil {
		m.ocrEngineTier.SetEnabled(on)
	}
	if m.ocrEngineGPU != nil {
		m.ocrEngineGPU.SetEnabled(on)
	}
}

func (m *TForm1) saveOCREngineSettings() {
	if m.gpuDownloading {
		m.setOCREngineError("正在下载 GPU 运行库，请稍候", true)
		return
	}
	if m.engine.state() != stateStopped || m.run.state() != stateStopped {
		m.setOCREngineError("运行中不能修改 OCR 引擎设置，请先停止", true)
		return
	}
	s := m.readOCREngineFields()
	if s.UseGPU {
		path := strings.TrimSpace(s.RuntimePath)
		valid := false
		switch {
		case path == "":
			valid = false
		case ocrRuntimeLoadedPath() != "" && strings.EqualFold(filepath.Clean(path), filepath.Clean(ocrRuntimeLoadedPath())):
			if provider, _ := OCRExecutionProviderInfo(); provider == "DirectML" {
				valid = true
			}
		case ocrRuntimeLoadedPath() != "":
			// 本次进程已加载别的运行时，无法可靠验证目标 DLL；先按有效处理，重启后生效。
			valid = true
		default:
			valid = checkOCRDirectMLRuntime(path)
		}
		if !valid {
			s.RuntimePath = ""
			m.startOCREngineDownload(s)
			return
		}
	}
	m.applyAndSaveOCREngine(s)
}

func (m *TForm1) applyAndSaveOCREngine(s ocrEngineSettings) {
	s = s.normalized()
	if m.engine.state() != stateStopped || m.run.state() != stateStopped {
		// 下载完成时理论上已阻止开始；这里再兜底：运行中只保存，不关闭正在使用的旧引擎。
		m.ocrEngine = s
		m.cfg.update(func(c *appConfig) { c.OCR = s })
		m.setOCREngineError("已保存；当前正在运行，重启程序后生效", false)
		m.setOCREngineStatus("已保存；运行中不重载 OCR 引擎", false)
		return
	}
	currentRuntime := ocrRuntimeLoadedPath()
	cfg := s.toOCRConfig()
	restartNeeded := false
	if s.UseGPU && s.RuntimePath != "" && currentRuntime != "" &&
		!strings.EqualFold(filepath.Clean(currentRuntime), filepath.Clean(s.RuntimePath)) {
		// 本次进程已经加载了旧运行时；先保存目标路径到配置，本次继续用旧运行时。
		cfg.RuntimePath = currentRuntime
		restartNeeded = true
	}
	if err := SetDefaultOCREngineConfig(cfg); err != nil {
		m.setOCREngineError("应用失败："+err.Error(), true)
		return
	}
	m.ocrEngine = s
	m.cfg.update(func(c *appConfig) { c.OCR = s })
	m.writeOCREngineFields(s)
	m.setOCREngineError("已保存", false)
	m.setOCREngineStatus("已保存，正在加载 OCR 引擎…", false)

	if _, err := DefaultOCREngine(); err != nil {
		m.setOCREngineError("已保存，但 OCR 引擎加载失败："+err.Error(), true)
		m.setOCREngineStatus("当前引擎：加载失败", true)
		return
	}
	provider, note := OCRExecutionProviderInfo()
	if provider == "" {
		provider = "未知"
	}
	text := "当前引擎：" + provider
	if note != "" {
		text += "（" + note + "）"
	}
	if restartNeeded {
		text += "；GPU 运行库需重启程序后生效"
	}
	m.setOCREngineStatus(text, restartNeeded || note != "")
	slogf("OCR 引擎设置已保存：档位=%s GPU=%v 运行时=%q",
		ocrTierLabel(s.Tier), s.UseGPU, s.RuntimePath)
}

// ---------- GPU 运行库下载 ----------

func (m *TForm1) startOCREngineDownload(pending ocrEngineSettings) {
	if m.gpuDownloading || m.ocrEngineForm == nil {
		return
	}
	m.gpuPending = pending
	m.gpuPending.UseGPU = true
	m.gpuPending.RuntimePath = ""
	m.gpuDownloading = true
	m.gpuMu.Lock()
	m.gpuProgress = 0
	m.gpuStage = "正在连接镜像…"
	m.gpuResultPath = ""
	m.gpuResultErr = nil
	m.gpuMu.Unlock()
	m.gpuDone = make(chan struct{})
	m.setOCREngineControlsEnabled(false)
	m.setOCREngineError("", false)
	m.setOCREngineStatus("正在下载 GPU 运行库：正在连接镜像…", false)
	m.ocrEngineTimer.SetEnabled(true)

	done := m.gpuDone
	go func() {
		path, err := downloadDirectMLRuntime(func(percent int, stage string) {
			m.gpuMu.Lock()
			m.gpuProgress = percent
			m.gpuStage = stage
			m.gpuMu.Unlock()
		})
		m.gpuMu.Lock()
		m.gpuResultPath = path
		m.gpuResultErr = err
		m.gpuMu.Unlock()
		close(done)
	}()
}

func (m *TForm1) onOCREngineDownloadTick() {
	if !m.gpuDownloading {
		m.ocrEngineTimer.SetEnabled(false)
		return
	}
	done := m.gpuDone
	if done != nil {
		select {
		case <-done:
			m.ocrEngineTimer.SetEnabled(false)
			m.finishOCREngineDownload()
			return
		default:
		}
	}
	m.gpuMu.Lock()
	pct, stage := m.gpuProgress, m.gpuStage
	m.gpuMu.Unlock()
	if stage == "" {
		stage = "下载中"
	}
	m.setOCREngineStatus("正在下载 GPU 运行库："+stage+" "+itoaPercent(pct), false)
}

func itoaPercent(pct int) string {
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	return strconv.Itoa(pct) + "%"
}

func (m *TForm1) finishOCREngineDownload() {
	m.gpuMu.Lock()
	path, err := m.gpuResultPath, m.gpuResultErr
	m.gpuMu.Unlock()
	m.gpuDownloading = false
	m.gpuDone = nil
	m.setOCREngineControlsEnabled(true)
	if err != nil {
		m.setOCREngineStatus("GPU 运行库下载失败", true)
		m.setOCREngineError("下载失败："+err.Error()+"（可重试；或手动把 DirectML 版 onnxruntime.dll 放到 "+OCRDirectMLRuntimeDir()+"）", true)
		return
	}
	if strings.TrimSpace(path) == "" {
		m.setOCREngineStatus("GPU 运行库下载失败", true)
		m.setOCREngineError("下载失败：没有返回运行时文件", true)
		return
	}
	m.gpuPending.RuntimePath = path
	m.gpuPending.UseGPU = true
	m.setOCREngineStatus("GPU 运行库已下载，正在启用…", false)
	m.applyAndSaveOCREngine(m.gpuPending)
}

// importOCRComponents 手动导入离线 OCR 组件 zip（模型/字典/CPU 运行库）。
func (m *TForm1) importOCRComponents() {
	if m.gpuDownloading {
		m.setOCREngineError("正在下载 GPU 运行库，请稍候", true)
		return
	}
	dlg := lcl.NewOpenDialog(m)
	defer dlg.Free()
	dlg.SetTitle("导入 OCR 组件")
	dlg.SetFilter("OCR 组件包 (*.zip)|*.zip|所有文件 (*.*)|*.*")
	if !dlg.Execute() {
		return
	}
	if err := ocrImportComponentsZip(dlg.FileName()); err != nil {
		m.setOCREngineError("导入失败："+err.Error(), true)
		return
	}
	m.setOCREngineError("", false)
	m.setOCREngineStatus("OCR 组件已导入：重启程序后生效", false)
	slogf("OCR 组件已导入：%s", dlg.FileName())
	m.showNotice("OCR 组件已导入：重启程序后使用 OCR 会自动初始化")
}
