package app

import (
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/energye/lcl/lcl"
	"github.com/energye/lcl/types"
	"github.com/energye/lcl/types/colors"
)

// ---------- 连点模式 OCR 停止条件：主界面入口 + 非模态设置窗口 ----------

// ocrConditionUI 嵌入 TForm1，集中保存 OCR 条件的界面控件与配置草稿。
type ocrConditionUI struct {
	CheckOCR        lcl.ICheckBox
	BtnOCRSetup     lcl.IButton
	LabelOCRSummary lcl.ILabel
	LabelOCRStatus  lcl.ILabel

	ocrRegions []ocrRegion
	ocrCond    ocrConditionConfig

	lastOCRHintKey     string
	lastOCRStatusClick int64

	ocrSettingsForm lcl.IForm
	ocrDraftRegions []ocrRegion
	ocrDraftCond    ocrConditionConfig
	ocrRuleEditing  int32

	ocrNameEdit        lcl.IEdit
	ocrRegionList      lcl.IListBox
	ocrRegionCombo     lcl.IComboBox
	ocrBtnRegionNew    lcl.IButton
	ocrBtnRegionRedo   lcl.IButton
	ocrBtnRegionRename lcl.IButton
	ocrBtnRegionDel    lcl.IButton
	ocrEditDelay       lcl.IEdit
	ocrEditRetry       lcl.IEdit
	ocrRuleList        lcl.IListBox
	ocrEditAttr        lcl.IEdit
	ocrComboMatch      lcl.IComboBox
	ocrComboOp         lcl.IComboBox
	ocrEditValue       lcl.IEdit
	ocrBtnRuleAdd      lcl.IButton
	ocrBtnRuleUpdate   lcl.IButton
	ocrBtnRuleDel      lcl.IButton
	ocrBtnRuleClear    lcl.IButton
	ocrBtnTest         lcl.IButton
	ocrBtnEngine       lcl.IButton
	ocrBtnExport       lcl.IButton
	ocrBtnImport       lcl.IButton
	ocrTestMemo        lcl.IMemo
	ocrLabelError      lcl.ILabel
	ocrBtnSave         lcl.IButton
	ocrBtnClose        lcl.IButton
	loadingOCRRuleList bool
}

const (
	ocrSetWidth  = 560
	ocrSetHeight = 650
)

func (m *TForm1) initOCRConditionUI() {
	cb := lcl.NewCheckBox(m)
	cb.SetCaption("启用 OCR 停止条件")
	cb.SetHeight(22)
	cb.SetLeft(seqContentLeft)
	cb.SetWidth(158)
	cb.SetParent(m)
	cb.SetVisible(false)
	cb.SetHint("连点模式下，每次点击后识别指定区域；规则全部满足时停止整个连点（双击/脚本模式不支持）")
	cb.SetShowHint(true)
	cb.SetOnClick(func(lcl.IObject) { m.onOCRConditionToggle() })
	m.CheckOCR = cb

	btn := lcl.NewButton(m)
	btn.SetCaption("设置…")
	btn.SetHeight(26)
	btn.SetLeft(178)
	btn.SetWidth(64)
	btn.SetParent(m)
	btn.SetVisible(false)
	btn.SetHint("管理识别区域、点击后截图延迟、匹配规则和测试识别")
	btn.SetShowHint(true)
	btn.SetOnClick(func(lcl.IObject) { m.openOCRConditionSettings() })
	m.BtnOCRSetup = btn

	lbl := m.seqLabel(m, "未启用", 246, 0, seqContentWidth-230)
	lbl.Font().SetColor(colors.RGBToColor(110, 110, 110))
	lbl.SetVisible(false)
	m.LabelOCRSummary = lbl

	status := m.seqLabel(m, "OCR：未启用", seqContentLeft, 0, seqContentWidth)
	status.Font().SetColor(colors.RGBToColor(110, 110, 110))
	status.SetVisible(false)
	m.LabelOCRStatus = status
}

// layoutOCRConditionRow 主界面 OCR 条件行：仅连点模式显示。
func (m *TForm1) layoutOCRConditionRow(top int32) {
	if m.CheckOCR == nil {
		return
	}
	show := !m.isDoubleMode() && !m.isScriptMode()
	m.CheckOCR.SetVisible(show)
	m.BtnOCRSetup.SetVisible(show)
	m.LabelOCRSummary.SetVisible(show)
	if m.LabelOCRStatus != nil {
		m.LabelOCRStatus.SetVisible(show && m.ocrCond.Enabled)
	}
	if !show {
		return
	}
	m.CheckOCR.SetTop(top)
	m.BtnOCRSetup.SetTop(top - 4)
	m.LabelOCRSummary.SetTop(top)
	if m.LabelOCRStatus != nil {
		m.LabelOCRStatus.SetTop(top + 24)
	}
}

func (m *TForm1) ocrSummaryText() string {
	if !m.ocrCond.Enabled {
		return "未启用"
	}
	region, _, ok := findOCRRegion(m.ocrRegions, m.ocrCond.RegionID)
	if !ok || len(m.ocrCond.Rules) == 0 {
		return "未配置（点「设置…」）"
	}
	return fmt.Sprintf("%s · %d 条规则", region.Name, len(m.ocrCond.Rules))
}

func (m *TForm1) refreshOCRConditionUI() {
	if m.CheckOCR == nil {
		return
	}
	m.CheckOCR.SetChecked(m.ocrCond.Enabled)
	summary := m.ocrSummaryText()
	if m.LabelOCRSummary.Caption() != summary {
		m.LabelOCRSummary.SetCaption(summary)
	}
	if m.ocrCond.Enabled && len(m.ocrCond.Rules) > 0 {
		m.LabelOCRSummary.Font().SetColor(colors.RGBToColor(34, 130, 82))
	} else {
		m.LabelOCRSummary.Font().SetColor(colors.RGBToColor(110, 110, 110))
	}
	running := m.engine.state() != stateStopped || m.run.state() != stateStopped
	m.CheckOCR.SetEnabled(!running)
	m.BtnOCRSetup.SetEnabled(!running)
	m.refreshOCRStatus(m.engine.state(), m.engine.clicks())
}

func (m *TForm1) persistOCRCondition() {
	m.cfg.update(func(c *appConfig) {
		c.OCRRegions = cloneOCRRegions(m.ocrRegions)
		c.OCRCondition = m.ocrCond.clone()
	})
}

// onOCRConditionToggle 主界面勾选：配置不完整时提示并打开设置窗口，不直接启用。
func (m *TForm1) onOCRConditionToggle() {
	if m.loadingConfig || m.CheckOCR == nil {
		return
	}
	if m.engine.state() != stateStopped || m.run.state() != stateStopped {
		m.CheckOCR.SetChecked(m.ocrCond.Enabled)
		return
	}
	if !m.CheckOCR.Checked() {
		m.ocrCond.Enabled = false
		m.persistOCRCondition()
		m.refreshOCRConditionUI()
		m.lastOCRHintKey = ""
		m.engine.clearOCRConditionStatus()
		slogf("OCR 停止条件已禁用")
		m.showHint("OCR 停止条件已关闭，连点速度恢复", false)
		return
	}
	region, err := m.ocrCond.validateForRun(m.ocrRegions, virtualScreenBounds(), false)
	if err != nil {
		m.ocrCond.Enabled = false
		m.CheckOCR.SetChecked(false)
		m.persistOCRCondition()
		m.refreshOCRConditionUI()
		m.showHint("OCR 停止条件未启用："+err.Error(), true)
		m.openOCRConditionSettings()
		return
	}
	m.ocrCond.Enabled = true
	m.persistOCRCondition()
	m.refreshOCRConditionUI()
	m.lastOCRHintKey = ""
	slogf("OCR 停止条件已启用：区域 %s，规则 %d 条", region.Name, len(m.ocrCond.Rules))
	m.showHint("OCR 停止条件已启用："+m.ocrSummaryText(), false)
}

// prepareOCRStart 启动前预检并构造条件快照；返回非空提示表示拦截。
func (m *TForm1) prepareOCRStart() (*ocrConditionStart, string) {
	region, err := m.ocrCond.validateForRun(m.ocrRegions, virtualScreenBounds(), true)
	if err != nil {
		return nil, "OCR 停止条件配置不完整：" + err.Error()
	}
	if inputRouteCurrent() == routeMessage {
		if messageTargetBound() {
			if msg := ocrPreflightTargetWindow(m.vision.Process, m.vision.Pid); msg != "" {
				return nil, msg
			}
		} else {
			slogf("窗口消息模式未绑定窗口：OCR 条件需要目标画面保持可见")
			m.showHint("窗口消息模式未绑定窗口：OCR 条件需要目标画面保持可见，不能依赖后台截图", false)
		}
	}
	eng, err := DefaultOCREngine()
	if err != nil {
		return nil, "OCR 初始化失败：" + err.Error()
	}
	slogf("OCR 停止条件启动：区域 %s(%d,%d %d×%d)，截图延迟 %d ms，补偿 %d ms，规则 %d 条",
		region.Name, region.X, region.Y, region.W, region.H,
		m.ocrCond.CaptureDelayMs, m.ocrCond.RetryDelayMs, len(m.ocrCond.Rules))
	return &ocrConditionStart{
		cfg:           m.ocrCond.clone(),
		region:        region,
		recognize:     eng.Recognize,
		recognizeLine: eng.RecognizeLine,
	}, ""
}

func ocrStatusShort(s string, max int) string {
	s = strings.TrimSpace(s)
	runes := []rune(s)
	if len(runes) > max {
		return string(runes[:max]) + "…"
	}
	return s
}

// refreshOCRStatus 在主界面 OCR 行下面显示稳定的分步状态：
// 点击完成 → 等待截图 → 截图中 → 补偿等待 → 识别中 → 判定结果。
// 底部提示只显示开始/停止/失败结果，不再随阶段来回切换。
func (m *TForm1) refreshOCRStatus(state runState, clicked int64) {
	if m.LabelOCRStatus == nil {
		return
	}
	if !m.ocrCond.Enabled || m.isDoubleMode() || m.isScriptMode() {
		m.LabelOCRStatus.SetVisible(false)
		return
	}
	m.LabelOCRStatus.SetVisible(true)

	st := m.engine.ocrConditionStatus()
	text := "OCR：就绪（等待开始）"
	color := colors.RGBToColor(110, 110, 110)
	last := ""
	if st.HasEval && st.Total > 0 {
		last = fmt.Sprintf("（上次 %d/%d）", st.Passed, st.Total)
	}
	switch state {
	case stateArming:
		text = "OCR：等待开始…"
		color = colors.RGBToColor(0, 90, 190)
	case stateRunning:
		if st.Running {
			switch {
			case st.Phase != ocrCondPhaseIdle:
				if st.Phase == ocrCondPhaseWaitCapture && clicked != m.lastOCRStatusClick {
					m.lastOCRStatusClick = clicked
					text = "OCR：点击完成 · 等待截图" + last
				} else {
					text = "OCR：" + ocrConditionPhaseLabel(st.Phase) + last
				}
				color = colors.RGBToColor(0, 90, 190)
			case st.HasEval && st.Passed < st.Total:
				text = fmt.Sprintf("OCR：判定未满足（%d/%d）", st.Passed, st.Total)
				color = colors.RGBToColor(190, 120, 30)
			case st.HasEval:
				text = "OCR：判定满足，正在停止…"
				color = colors.RGBToColor(34, 130, 82)
			default:
				text = "OCR：等待检查…"
				color = colors.RGBToColor(0, 90, 190)
			}
		}
	case stateStopped:
		m.lastOCRStatusClick = clicked
		switch st.StopKind {
		case ocrCondStopMatched:
			text = "OCR：条件已满足，连点已停止"
			color = colors.RGBToColor(34, 130, 82)
		case ocrCondStopFailed:
			text = "OCR：失败：" + ocrStatusShort(st.FailureReason, 42)
			color = colors.RGBToColor(200, 60, 60)
		}
	}
	if m.LabelOCRStatus.Caption() != text {
		m.LabelOCRStatus.SetCaption(text)
	}
	m.LabelOCRStatus.Font().SetColor(color)
}

// refreshOCRHint 只负责底部提示：开始/停止/失败结果；阶段进度由 refreshOCRStatus 显示。
func (m *TForm1) refreshOCRHint(state runState, clicked int64) {
	if m.isScriptMode() || !m.ocrCond.Enabled {
		m.lastOCRHintKey = ""
		return
	}
	st := m.engine.ocrConditionStatus()
	if !st.Enabled {
		return
	}
	if state != stateStopped {
		return // 运行中不刷新底部提示，避免阶段文字来回跳
	}
	switch st.StopKind {
	case ocrCondStopMatched:
		if m.lastOCRHintKey == "matched" {
			return
		}
		m.lastOCRHintKey = "matched"
		m.showHint(fmt.Sprintf("OCR 条件已满足，已停止连点（点击 %d 次）", clicked), false)
	case ocrCondStopFailed:
		key := "failed:" + st.FailureReason
		if m.lastOCRHintKey == key {
			return
		}
		m.lastOCRHintKey = key
		m.showHint("OCR 条件失败："+st.FailureReason+"，已停止连点", true)
	default:
		if m.lastOCRHintKey != "" {
			// 手动停止：把上一次的命中/失败提示恢复成空闲提示
			m.lastOCRHintKey = ""
			m.showHint("连点：在鼠标位置持续点击 · "+m.hotkeyName+" 开始 / 再按暂停", false)
		}
	}
}

// saveOCRTestImage 保存最近一次“测试识别”的截图，便于对比 OCR 档位/复现问题。
func saveOCRTestImage(img *image.Gray) string {
	if img == nil {
		return ""
	}
	dir := filepath.Join(appDataDir(), "logs")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return ""
	}
	path := filepath.Join(dir, "ocr_test_last.png")
	f, err := os.Create(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		return ""
	}
	return path
}

// ---------- 设置窗口 ----------

func (m *TForm1) openOCRConditionSettings() {
	if m.engine.state() != stateStopped || m.run.state() != stateStopped {
		m.showHint("运行中不能修改 OCR 条件设置，请先停止", true)
		return
	}
	if m.recording || lclTimerActive(m.recTimer) || m.pickLeft > 0 ||
		lclTimerActive(m.bindTimer) || lclTimerActive(m.regionTimer) ||
		lclTimerActive(m.calibTimer) || lclTimerActive(m.pickPollTimer) {
		m.showHint("正在录制/取点/框选，请等当前操作结束再打开 OCR 条件设置", true)
		return
	}
	m.ensureOCRConditionSettings()
	m.resetOCRSettingsDraft()
	m.layoutOCRSettings()
	m.showOCRSettingsWindow()
}

func lclTimerActive(t lcl.ITimer) bool {
	return t != nil && t.Enabled()
}

func (m *TForm1) ensureOCRConditionSettings() {
	if m.ocrSettingsForm != nil {
		return
	}
	h := int32(ocrSetHeight)
	if maxH := screenWorkHeight() - 60; h > maxH {
		h = maxH
	}
	if h < 600 {
		h = 600
	}
	f := lcl.NewForm(m)
	f.SetCaption("OCR 停止条件设置")
	f.SetBorderStyleToFormBorderStyle(types.BsToolWindow)
	f.SetFormStyle(types.FsStayOnTop)
	f.SetShowInTaskBar(types.StNever)
	f.SetKeyPreview(true)
	f.SetWidth(ocrSetWidth)
	f.SetHeight(h)
	f.SetPosition(types.PoDesigned)
	f.SetOnClose(func(sender lcl.IObject, action *types.TCloseAction) { *action = types.CaHide })
	f.SetOnKeyDown(func(sender lcl.IObject, key *uint16, shift types.TShiftState) {
		if *key == 0x1B {
			*key = 0
			f.Hide()
		}
	})
	m.ocrSettingsForm = f
	p := lcl.IWinControl(f)

	title := m.seqLabel(p, "OCR 停止条件（仅连点模式）", 12, 8, 360)
	title.Font().SetStyle(types.NewSet(types.FsBold))
	title.Font().SetColor(colors.RGBToColor(40, 70, 120))

	m.seqLabel(p, "区域名称", 12, 44, 70)
	m.ocrNameEdit = m.seqEdit(p, "", 84, 38, 150)
	m.ocrNameEdit.SetTextHint("例如：属性面板")
	m.ocrBtnRegionNew = m.seqButton(p, "新建框选", 242, 36, 90, 28, func(lcl.IObject) { m.newOCRRegion() })
	m.ocrBtnRegionNew.SetHint("拖拽框选一个屏幕区域并保存为命名区域")
	m.ocrBtnRegionNew.SetShowHint(true)
	m.ocrBtnRegionRename = m.seqButton(p, "重命名", 338, 36, 90, 28, func(lcl.IObject) { m.renameOCRRegion() })

	m.ocrRegionList = lcl.NewListBox(m)
	m.ocrRegionList.SetLeft(12)
	m.ocrRegionList.SetTop(72)
	m.ocrRegionList.SetWidth(360)
	m.ocrRegionList.SetHeight(100)
	m.ocrRegionList.SetColor(colors.RGBToColor(255, 255, 255))
	m.ocrRegionList.SetParent(p)
	m.ocrRegionList.SetClickOnSelChange(false)
	m.ocrRegionList.SetOnClick(func(lcl.IObject) { m.loadOCRRegionSelection() })
	m.ocrBtnRegionRedo = m.seqButton(p, "重新框选", 380, 72, 156, 28, func(lcl.IObject) { m.redoOCRRegion() })
	m.ocrBtnRegionRedo.SetHint("用当前区域作为初始选框，重新拖拽调整")
	m.ocrBtnRegionRedo.SetShowHint(true)
	m.ocrBtnRegionDel = m.seqButton(p, "删除", 380, 106, 156, 28, func(lcl.IObject) { m.deleteOCRRegion() })

	m.seqLabel(p, "条件使用区域", 12, 184, 100)
	m.ocrRegionCombo = m.seqCombo(p, nil, -1, 116, 178, 200, func(lcl.IObject) { m.onOCRRegionComboChanged() })
	m.ocrRegionCombo.SetHint("条件运行时截取这个区域")
	m.ocrRegionCombo.SetShowHint(true)

	m.seqLabel(p, "点击后截图延迟 (ms)", 12, 214, 155)
	m.ocrEditDelay = m.seqEdit(p, "", 170, 208, 60)
	m.ocrEditDelay.SetMaxLength(4)
	m.seqLabel(p, "补偿等待 (ms)", 246, 214, 100)
	m.ocrEditRetry = m.seqEdit(p, "", 350, 208, 60)
	m.ocrEditRetry.SetMaxLength(4)
	delayTip := m.seqLabel(p, "范围 50–5000", 420, 214, 110)
	delayTip.Font().SetColor(colors.RGBToColor(110, 110, 110))

	rulesHead := m.seqLabel(p, "② 匹配规则（全部满足才停止）", 12, 246, ocrSetWidth-24)
	rulesHead.Font().SetStyle(types.NewSet(types.FsBold))
	rulesHead.Font().SetColor(colors.RGBToColor(40, 70, 120))

	m.ocrRuleList = lcl.NewListBox(m)
	m.ocrRuleList.SetLeft(12)
	m.ocrRuleList.SetTop(270)
	m.ocrRuleList.SetWidth(ocrSetWidth - 24)
	m.ocrRuleList.SetHeight(90)
	m.ocrRuleList.SetColor(colors.RGBToColor(255, 255, 255))
	m.ocrRuleList.SetParent(p)
	m.ocrRuleList.SetClickOnSelChange(false)
	m.ocrRuleList.SetOnClick(func(lcl.IObject) { m.loadOCRRuleSelection() })

	m.ocrEditAttr = m.seqEdit(p, "", 12, 368, 140)
	m.ocrEditAttr.SetTextHint("属性名")
	m.ocrComboMatch = m.seqCombo(p, ocrMatchLabels, 0, 158, 368, 72, nil)
	m.ocrComboOp = m.seqCombo(p, ocrOpLabels, 3, 236, 368, 60, nil)
	m.ocrEditValue = m.seqEdit(p, "", 302, 368, 100)
	m.ocrEditValue.SetTextHint("数值，如 127 / 19%")
	m.ocrBtnRuleAdd = m.seqButton(p, "添加规则", 408, 366, 68, 28, func(lcl.IObject) { m.addOCRRule() })
	m.ocrBtnRuleDel = m.seqButton(p, "删除", 482, 366, 60, 28, func(lcl.IObject) { m.deleteOCRRule() })
	m.ocrBtnRuleUpdate = m.seqButton(p, "更新规则", 12, 400, 96, 26, func(lcl.IObject) { m.updateOCRRule() })
	m.ocrBtnRuleUpdate.SetHint("先点列表里的规则载入编辑行，改完后点这里")
	m.ocrBtnRuleUpdate.SetShowHint(true)
	m.ocrBtnRuleClear = m.seqButton(p, "清空规则", 116, 400, 90, 26, func(lcl.IObject) { m.clearOCRRules() })
	ruleTip := m.seqLabel(p, "「添加规则」始终新增一条；选中列表里的规则改完点「更新规则」；重复属性=多个实例", 214, 404, 334)
	ruleTip.Font().SetColor(colors.RGBToColor(110, 110, 110))

	testHead := m.seqLabel(p, "③ 测试识别", 12, 436, ocrSetWidth-24)
	testHead.Font().SetStyle(types.NewSet(types.FsBold))
	testHead.Font().SetColor(colors.RGBToColor(40, 70, 120))
	m.ocrBtnTest = m.seqButton(p, "测试识别当前区域", 12, 458, 150, 28, func(lcl.IObject) { m.runOCRTest() })
	testTip := m.seqLabel(p, "只截当前区域一次，不经过点击后延迟，不影响运行", 172, 464, ocrSetWidth-24-160)
	testTip.Font().SetColor(colors.RGBToColor(110, 110, 110))

	m.ocrLabelError = m.seqLabel(p, "", 12, 490, ocrSetWidth-24)
	m.ocrLabelError.Font().SetColor(colors.RGBToColor(200, 60, 60))

	m.ocrTestMemo = lcl.NewMemo(m)
	m.ocrTestMemo.SetParent(p)
	m.ocrTestMemo.SetLeft(12)
	m.ocrTestMemo.SetTop(512)
	m.ocrTestMemo.SetWidth(ocrSetWidth - 24)
	m.ocrTestMemo.SetHeight(80)
	m.ocrTestMemo.SetScrollBars(types.SsAutoBoth)
	m.ocrTestMemo.SetReadOnly(true)
	m.ocrTestMemo.SetWordWrap(false)
	m.ocrTestMemo.SetColor(colors.RGBToColor(255, 255, 255))
	m.ocrTestMemo.Font().SetName("Consolas")
	m.ocrTestMemo.Font().SetSize(9)

	m.ocrBtnSave = m.seqButton(p, "保存", ocrSetWidth-12-90, 608, 90, 30, func(lcl.IObject) { m.saveOCRConditionDraft() })
	m.ocrBtnClose = m.seqButton(p, "取消/关闭", ocrSetWidth-12-90-100, 608, 90, 30, func(lcl.IObject) { m.closeOCRConditionSettings() })
	m.ocrBtnEngine = m.seqButton(p, "OCR 引擎设置…", 12, 608, 150, 30, func(lcl.IObject) { m.openOCREngineSettings() })
	m.ocrBtnEngine.SetHint("选择 OCR 识别档位，或启用 GPU（DirectML，自动下载运行库）")
	m.ocrBtnEngine.SetShowHint(true)
	m.ocrBtnExport = m.seqButton(p, "导出配置…", 170, 608, 90, 30, func(lcl.IObject) { m.exportOCRConfig() })
	m.ocrBtnExport.SetHint("把当前 OCR 区域、规则和识别档位导出成 JSON 文件")
	m.ocrBtnExport.SetShowHint(true)
	m.ocrBtnImport = m.seqButton(p, "导入配置…", 268, 608, 90, 30, func(lcl.IObject) { m.importOCRConfig() })
	m.ocrBtnImport.SetHint("从 JSON 文件导入 OCR 区域、规则和识别档位（会覆盖当前 OCR 配置）")
	m.ocrBtnImport.SetShowHint(true)
}

func (m *TForm1) layoutOCRSettings() {
	if m.ocrSettingsForm == nil {
		return
	}
	h := m.ocrSettingsForm.ClientHeight()
	btnTop := h - 42
	memoH := btnTop - 8 - 512
	if memoH < 50 {
		memoH = 50
	}
	m.ocrTestMemo.SetHeight(memoH)
	m.ocrBtnSave.SetTop(btnTop)
	m.ocrBtnClose.SetTop(btnTop)
	m.ocrBtnEngine.SetTop(btnTop)
	m.ocrBtnExport.SetTop(btnTop)
	m.ocrBtnImport.SetTop(btnTop)
}

func (m *TForm1) showOCRSettingsWindow() {
	if m.ocrSettingsForm == nil {
		return
	}
	waL, waT, waR, waB := screenWorkArea()
	x := m.Left() + int32(m.Width()) + 16
	if x+int32(m.ocrSettingsForm.Width()) > waR {
		x = m.Left() - int32(m.ocrSettingsForm.Width()) - 16
	}
	if x < waL {
		x = waR - int32(m.ocrSettingsForm.Width()) - 8
	}
	y := m.Top()
	if y+int32(m.ocrSettingsForm.Height()) > waB {
		y = waB - int32(m.ocrSettingsForm.Height()) - 8
	}
	if y < waT {
		y = waT + 8
	}
	m.ocrSettingsForm.SetLeft(x)
	m.ocrSettingsForm.SetTop(y)
	m.ocrSettingsForm.Show()
	m.ocrSettingsForm.BringToFront()
	m.ocrSettingsForm.SetFocus()
}

func (m *TForm1) hideOCRConditionSettings() {
	if m.ocrSettingsForm != nil && m.ocrSettingsForm.Visible() {
		m.ocrSettingsForm.Hide()
	}
}

func (m *TForm1) closeOCRConditionSettings() {
	m.hideOCRConditionSettings()
}

func (m *TForm1) resetOCRSettingsDraft() {
	m.ocrDraftRegions = cloneOCRRegions(m.ocrRegions)
	m.ocrDraftCond = m.ocrCond.clone()
	m.ocrRuleEditing = -1
	m.ocrNameEdit.SetText("")
	m.ocrEditDelay.SetText(strconv.Itoa(m.ocrDraftCond.CaptureDelayMs))
	m.ocrEditRetry.SetText(strconv.Itoa(m.ocrDraftCond.RetryDelayMs))
	m.ocrEditAttr.SetText("")
	m.ocrComboMatch.SetItemIndex(0)
	m.ocrComboOp.SetItemIndex(3)
	m.ocrEditValue.SetText("")
	m.ocrTestMemo.SetText("")
	m.setOCRDraftError("", false)
	m.reloadOCRRegionList()
	m.reloadOCRRegionCombo()
	m.reloadOCRRuleList()
}

func ocrRegionListText(r ocrRegion) string {
	return fmt.Sprintf("%s (%d,%d %d×%d)", r.Name, r.X, r.Y, r.W, r.H)
}

func (m *TForm1) reloadOCRRegionList() {
	if m.ocrRegionList == nil {
		return
	}
	sel := int(m.ocrRegionList.ItemIndex())
	items := m.ocrRegionList.Items()
	items.BeginUpdate()
	items.Clear()
	for _, r := range m.ocrDraftRegions {
		items.Add(ocrRegionListText(r))
	}
	items.EndUpdate()
	if len(m.ocrDraftRegions) == 0 {
		m.ocrRegionList.SetItemIndex(-1)
		return
	}
	if sel < 0 || sel >= len(m.ocrDraftRegions) {
		sel = 0
	}
	m.ocrRegionList.SetItemIndex(int32(sel))
}

func (m *TForm1) loadOCRRegionSelection() {
	idx := int(m.ocrRegionList.ItemIndex())
	if idx < 0 || idx >= len(m.ocrDraftRegions) {
		return
	}
	m.ocrNameEdit.SetText(m.ocrDraftRegions[idx].Name)
}

func (m *TForm1) reloadOCRRegionCombo() {
	if m.ocrRegionCombo == nil {
		return
	}
	items := m.ocrRegionCombo.Items()
	items.BeginUpdate()
	items.Clear()
	for _, r := range m.ocrDraftRegions {
		items.Add(r.Name)
	}
	items.EndUpdate()
	idx := int32(-1)
	if _, i, ok := findOCRRegion(m.ocrDraftRegions, m.ocrDraftCond.RegionID); ok {
		idx = int32(i)
	}
	m.ocrRegionCombo.SetItemIndex(idx)
}

func (m *TForm1) onOCRRegionComboChanged() {
	idx := int(m.ocrRegionCombo.ItemIndex())
	if idx < 0 || idx >= len(m.ocrDraftRegions) {
		m.ocrDraftCond.RegionID = ""
		return
	}
	m.ocrDraftCond.RegionID = m.ocrDraftRegions[idx].ID
}

func (m *TForm1) ocrUsedRegionIDs() map[string]bool {
	used := make(map[string]bool, len(m.ocrDraftRegions))
	for _, r := range m.ocrDraftRegions {
		used[r.ID] = true
	}
	return used
}

func (m *TForm1) nextOCRRegionName() string {
	used := make(map[string]bool, len(m.ocrDraftRegions))
	for _, r := range m.ocrDraftRegions {
		used[r.Name] = true
	}
	for i := 1; ; i++ {
		name := fmt.Sprintf("R%d", i)
		if !used[name] {
			return name
		}
	}
}

func (m *TForm1) ocrRegionNameTaken(name string, exceptIndex int) bool {
	name = strings.TrimSpace(name)
	for i, r := range m.ocrDraftRegions {
		if i != exceptIndex && strings.TrimSpace(r.Name) == name {
			return true
		}
	}
	return false
}

// pickOCRRegion 隐藏设置窗口 → 打开置顶遮罩 → 恢复设置窗口。
func (m *TForm1) pickOCRRegion(initial *ocrRegion) (ocrRegion, bool) {
	m.hideOCRConditionSettings()
	m.showHint("拖拽框选 OCR 识别区域：Enter/双击确认，Esc/右键取消", false)
	region, ok, err := pickRegionOverlay(initial)
	if m.ocrSettingsForm != nil {
		m.ocrSettingsForm.Show()
		m.ocrSettingsForm.BringToFront()
	}
	if err != nil {
		m.setOCRDraftError("框选失败："+err.Error(), true)
		return ocrRegion{}, false
	}
	if !ok {
		m.setOCRDraftError("已取消框选", true)
		return ocrRegion{}, false
	}
	m.setOCRDraftError("", false)
	return region, true
}

func (m *TForm1) newOCRRegion() {
	name := strings.TrimSpace(m.ocrNameEdit.Text())
	if name != "" && m.ocrRegionNameTaken(name, -1) {
		m.setOCRDraftError("区域名称已存在："+name, true)
		return
	}
	region, ok := m.pickOCRRegion(nil)
	if !ok {
		return
	}
	if name == "" {
		name = m.nextOCRRegionName()
	}
	region.Name = name
	region.ID = nextOCRRegionID(m.ocrUsedRegionIDs())
	m.ocrDraftRegions = append(m.ocrDraftRegions, region)
	if strings.TrimSpace(m.ocrDraftCond.RegionID) == "" {
		m.ocrDraftCond.RegionID = region.ID
	}
	m.reloadOCRRegionList()
	m.ocrRegionList.SetItemIndex(int32(len(m.ocrDraftRegions) - 1))
	m.ocrNameEdit.SetText(name)
	m.reloadOCRRegionCombo()
}

func (m *TForm1) redoOCRRegion() {
	idx := int(m.ocrRegionList.ItemIndex())
	if idx < 0 || idx >= len(m.ocrDraftRegions) {
		m.setOCRDraftError("请先在列表里选择要重新框选的区域", true)
		return
	}
	initial := m.ocrDraftRegions[idx]
	region, ok := m.pickOCRRegion(&initial)
	if !ok {
		return
	}
	r := &m.ocrDraftRegions[idx]
	r.X, r.Y, r.W, r.H = region.X, region.Y, region.W, region.H
	m.reloadOCRRegionList()
	m.ocrRegionList.SetItemIndex(int32(idx))
	m.reloadOCRRegionCombo()
}

func (m *TForm1) renameOCRRegion() {
	idx := int(m.ocrRegionList.ItemIndex())
	if idx < 0 || idx >= len(m.ocrDraftRegions) {
		m.setOCRDraftError("请先在列表里选择要重命名的区域", true)
		return
	}
	name := strings.TrimSpace(m.ocrNameEdit.Text())
	if name == "" {
		m.setOCRDraftError("区域名称不能为空", true)
		return
	}
	if m.ocrRegionNameTaken(name, idx) {
		m.setOCRDraftError("区域名称已存在："+name, true)
		return
	}
	m.ocrDraftRegions[idx].Name = name
	m.reloadOCRRegionList()
	m.ocrRegionList.SetItemIndex(int32(idx))
	m.reloadOCRRegionCombo()
	m.setOCRDraftError("", false)
}

func (m *TForm1) deleteOCRRegion() {
	idx := int(m.ocrRegionList.ItemIndex())
	if idx < 0 || idx >= len(m.ocrDraftRegions) {
		m.setOCRDraftError("请先在列表里选择要删除的区域", true)
		return
	}
	r := m.ocrDraftRegions[idx]
	if !confirmAction("删除 OCR 区域", fmt.Sprintf("确定删除区域「%s」？", r.Name)) {
		return
	}
	m.ocrDraftRegions = append(m.ocrDraftRegions[:idx], m.ocrDraftRegions[idx+1:]...)
	if m.ocrDraftCond.RegionID == r.ID {
		if len(m.ocrDraftRegions) > 0 {
			m.ocrDraftCond.RegionID = m.ocrDraftRegions[0].ID
		} else {
			m.ocrDraftCond.RegionID = ""
		}
	}
	m.reloadOCRRegionList()
	m.reloadOCRRegionCombo()
	m.setOCRDraftError("", false)
}

// ---------- 规则编辑 ----------

func (m *TForm1) reloadOCRRuleList() {
	if m.ocrRuleList == nil {
		return
	}
	m.loadingOCRRuleList = true
	items := m.ocrRuleList.Items()
	items.BeginUpdate()
	items.Clear()
	for _, r := range m.ocrDraftCond.Rules {
		items.Add(r.text())
	}
	items.EndUpdate()
	if m.ocrRuleEditing >= 0 && int(m.ocrRuleEditing) < len(m.ocrDraftCond.Rules) {
		m.ocrRuleList.SetItemIndex(m.ocrRuleEditing)
	} else {
		m.ocrRuleEditing = -1
		m.ocrRuleList.SetItemIndex(-1)
	}
	m.loadingOCRRuleList = false
}

func (m *TForm1) loadOCRRuleSelection() {
	if m.loadingOCRRuleList {
		return
	}
	idx := int(m.ocrRuleList.ItemIndex())
	if idx < 0 || idx >= len(m.ocrDraftCond.Rules) {
		return
	}
	r := m.ocrDraftCond.Rules[idx]
	m.ocrRuleEditing = int32(idx)
	m.ocrEditAttr.SetText(r.Attribute)
	m.ocrComboMatch.SetItemIndex(int32(ocrMatchIndex(r.Match)))
	m.ocrComboOp.SetItemIndex(int32(ocrOpIndex(r.Op)))
	m.ocrEditValue.SetText(r.Value)
	m.setOCRDraftError("", false)
}

func (m *TForm1) readOCRRuleFields() (ocrConditionRule, error) {
	rule := ocrConditionRule{
		Attribute: strings.TrimSpace(m.ocrEditAttr.Text()),
		Match:     ocrMatchValues[0],
		Op:        ocrOpValues[3],
		Value:     strings.TrimSpace(m.ocrEditValue.Text()),
	}
	if i := int(m.ocrComboMatch.ItemIndex()); i >= 0 && i < len(ocrMatchValues) {
		rule.Match = ocrMatchValues[i]
	}
	if i := int(m.ocrComboOp.ItemIndex()); i >= 0 && i < len(ocrOpValues) {
		rule.Op = ocrOpValues[i]
	}
	rule = rule.normalized()
	if err := rule.validate(); err != nil {
		return rule, err
	}
	return rule, nil
}

// addOCRRule 始终新增一条规则；选中列表行不会影响这里。
func (m *TForm1) addOCRRule() {
	rule, err := m.readOCRRuleFields()
	if err != nil {
		m.setOCRDraftError("规则无效："+err.Error(), true)
		return
	}
	if len(m.ocrDraftCond.Rules) >= ocrCondMaxRules {
		m.setOCRDraftError(fmt.Sprintf("规则最多 %d 条", ocrCondMaxRules), true)
		return
	}
	m.ocrDraftCond.Rules = append(m.ocrDraftCond.Rules, rule)
	m.ocrRuleEditing = -1
	m.reloadOCRRuleList()
	m.setOCRDraftError("已添加第 "+strconv.Itoa(len(m.ocrDraftCond.Rules))+" 条规则", false)
}

// updateOCRRule 更新列表里当前选中的规则。
func (m *TForm1) updateOCRRule() {
	editing := int(m.ocrRuleEditing)
	if editing < 0 || editing >= len(m.ocrDraftCond.Rules) {
		m.setOCRDraftError("请先在列表里选择要更新的规则", true)
		return
	}
	rule, err := m.readOCRRuleFields()
	if err != nil {
		m.setOCRDraftError("规则无效："+err.Error(), true)
		return
	}
	m.ocrDraftCond.Rules[editing] = rule
	m.reloadOCRRuleList()
	m.setOCRDraftError("已更新第 "+strconv.Itoa(editing+1)+" 条规则", false)
}

func (m *TForm1) deleteOCRRule() {
	idx := int(m.ocrRuleList.ItemIndex())
	if idx < 0 || idx >= len(m.ocrDraftCond.Rules) {
		idx = int(m.ocrRuleEditing)
	}
	if idx < 0 || idx >= len(m.ocrDraftCond.Rules) {
		m.setOCRDraftError("请先在列表里选择要删除的规则", true)
		return
	}
	m.ocrDraftCond.Rules = append(m.ocrDraftCond.Rules[:idx], m.ocrDraftCond.Rules[idx+1:]...)
	m.ocrRuleEditing = -1
	m.ocrEditAttr.SetText("")
	m.ocrEditValue.SetText("")
	m.reloadOCRRuleList()
	m.setOCRDraftError("", false)
}

func (m *TForm1) clearOCRRules() {
	if len(m.ocrDraftCond.Rules) == 0 {
		return
	}
	if !confirmAction("清空 OCR 规则", fmt.Sprintf("确定清空全部 %d 条规则吗？", len(m.ocrDraftCond.Rules))) {
		return
	}
	m.ocrDraftCond.Rules = nil
	m.ocrRuleEditing = -1
	m.reloadOCRRuleList()
	m.setOCRDraftError("", false)
}

func (m *TForm1) setOCRDraftError(text string, isError bool) {
	if m.ocrLabelError == nil {
		return
	}
	if m.ocrLabelError.Caption() != text {
		m.ocrLabelError.SetCaption(text)
	}
	switch {
	case isError:
		m.ocrLabelError.Font().SetColor(colors.RGBToColor(200, 60, 60))
	case text != "":
		m.ocrLabelError.Font().SetColor(colors.RGBToColor(34, 130, 82))
	default:
		m.ocrLabelError.Font().SetColor(colors.RGBToColor(110, 110, 110))
	}
}

// ---------- 测试识别 ----------

func (m *TForm1) draftSelectedRegion() (ocrRegion, error) {
	idx := int(m.ocrRegionCombo.ItemIndex())
	if idx < 0 || idx >= len(m.ocrDraftRegions) {
		if r, _, ok := findOCRRegion(m.ocrDraftRegions, m.ocrDraftCond.RegionID); ok {
			return r, nil
		}
		return ocrRegion{}, fmt.Errorf("请先选择测试区域")
	}
	r := m.ocrDraftRegions[idx]
	if r.W < 4 || r.H < 4 {
		return ocrRegion{}, fmt.Errorf("区域尺寸太小（%d×%d），请重新框选", r.W, r.H)
	}
	return r, nil
}

func (m *TForm1) runOCRTest() {
	region, err := m.draftSelectedRegion()
	if err != nil {
		m.setOCRDraftError(err.Error(), true)
		return
	}
	eng, err := DefaultOCREngine()
	if err != nil {
		m.setOCRDraftError("OCR 初始化失败："+err.Error(), true)
		return
	}
	capStart := time.Now()
	img, err := captureScreenRect(region.X, region.Y, region.W, region.H)
	capMs := time.Since(capStart).Milliseconds()
	if err != nil {
		m.setOCRDraftError("截图失败："+err.Error(), true)
		return
	}
	if ocrConditionImageBlank(img) {
		m.setOCRDraftError("截图是纯色帧（区域可能被遮挡或超出屏幕），请重新框选", true)
		return
	}
	savedShot := saveOCRTestImage(img)
	ocrStart := time.Now()
	lines, err := OCRRecognizeImage(img)
	ocrMs := time.Since(ocrStart).Milliseconds()
	if err != nil {
		m.setOCRDraftError("OCR 识别失败："+err.Error(), true)
		return
	}
	visual := ocrBuildVisualLines(lines)
	visual = ocrSupplementVisualLines(img, visual, m.ocrDraftCond.Rules, eng.RecognizeLine)

	var b strings.Builder
	b.WriteString(fmt.Sprintf("区域：%s (%d,%d %d×%d)\n", region.Name, region.X, region.Y, region.W, region.H))
	b.WriteString(fmt.Sprintf("耗时：截图 %d ms，OCR %d ms\n", capMs, ocrMs))
	if savedShot != "" {
		b.WriteString("测试截图：" + savedShot + "\n")
	}
	b.WriteString(fmt.Sprintf("\n原始 OCR 行（%d）：\n", len(lines)))
	if len(lines) == 0 {
		b.WriteString("  （没有识别到文字）\n")
	}
	for i, ln := range lines {
		b.WriteString(fmt.Sprintf("  [%d] (%d,%d)-(%d,%d) %s\n", i+1,
			ln.Box.Min.X, ln.Box.Min.Y, ln.Box.Max.X, ln.Box.Max.Y, ln.Text))
	}

	b.WriteString(fmt.Sprintf("\n重建视觉行（%d）：\n", len(visual)))
	if len(visual) == 0 {
		b.WriteString("  （无）\n")
	}
	for i, ln := range visual {
		b.WriteString(fmt.Sprintf("  %d. %s\n", i+1, ln.Text))
	}

	pairs := ocrGenericPairs(visual)
	b.WriteString(fmt.Sprintf("\n画面属性/数值（%d，供核对，不参与规则）：\n", len(pairs)))
	if len(pairs) == 0 {
		b.WriteString("  （无）\n")
	}
	for _, p := range pairs {
		b.WriteString("  · " + p + "\n")
	}

	eval := ocrEvaluateVisualLines(visual, m.ocrDraftCond.Rules)
	b.WriteString(fmt.Sprintf("\n规则候选（只提取规则里写的属性，%d）：\n", len(eval.Candidates)))
	if len(eval.Candidates) == 0 {
		b.WriteString("  （无）\n")
	}
	for _, c := range eval.Candidates {
		b.WriteString("  · " + c + "\n")
	}

	b.WriteString("\n规则结果：\n")
	if len(m.ocrDraftCond.Rules) == 0 {
		b.WriteString("  （未配置规则，仅展示识别结果）\n")
	}
	for _, mt := range eval.Matches {
		b.WriteString("  ✓ " + mt + "\n")
	}
	for _, f := range eval.Failures {
		b.WriteString("  ✗ " + f + "\n")
	}
	if len(m.ocrDraftCond.Rules) > 0 {
		if eval.Matched {
			b.WriteString(fmt.Sprintf("\n结论：全部满足（%d/%d），运行时会停止连点\n", eval.Passed, eval.Total))
		} else {
			b.WriteString(fmt.Sprintf("\n结论：未满足（%d/%d），运行时会继续点击\n", eval.Passed, eval.Total))
		}
	}
	m.ocrTestMemo.SetText(b.String())
	m.setOCRDraftError("", false)
}

// ---------- 保存 ----------

func (m *TForm1) parseOCRDelayEdit(ed lcl.IEdit, def int) (int, error) {
	s := strings.TrimSpace(ed.Text())
	if s == "" {
		return def, nil
	}
	v, err := strconv.Atoi(s)
	if err != nil {
		return 0, fmt.Errorf("必须是整数")
	}
	if v < ocrCondMinDelayMs || v > ocrCondMaxDelayMs {
		return 0, fmt.Errorf("范围 %d–%d ms", ocrCondMinDelayMs, ocrCondMaxDelayMs)
	}
	return v, nil
}

func (m *TForm1) buildOCRConditionDraft() ([]ocrRegion, ocrConditionConfig, error) {
	draft := m.ocrDraftCond.clone()
	// 启用开关只由主界面复选框控制；设置窗口只保存区域/延迟/规则，避免草稿里的旧开关状态覆盖主界面。
	draft.Enabled = m.ocrCond.Enabled
	delay, err := m.parseOCRDelayEdit(m.ocrEditDelay, ocrCondDefaultCaptureDelayMs)
	if err != nil {
		return nil, draft, fmt.Errorf("点击后截图延迟无效：%v", err)
	}
	retry, err := m.parseOCRDelayEdit(m.ocrEditRetry, ocrCondDefaultRetryDelayMs)
	if err != nil {
		return nil, draft, fmt.Errorf("补偿等待无效：%v", err)
	}
	draft.CaptureDelayMs, draft.RetryDelayMs = delay, retry
	if idx := int(m.ocrRegionCombo.ItemIndex()); idx >= 0 && idx < len(m.ocrDraftRegions) {
		draft.RegionID = m.ocrDraftRegions[idx].ID
	}
	regions := cloneOCRRegions(m.ocrDraftRegions)
	for i, r := range regions {
		if strings.TrimSpace(r.Name) == "" {
			return nil, draft, fmt.Errorf("第 %d 个区域名称不能为空", i+1)
		}
		if r.W < 4 || r.H < 4 {
			return nil, draft, fmt.Errorf("区域「%s」尺寸太小（%d×%d），请重新框选", r.Name, r.W, r.H)
		}
	}
	if len(draft.Rules) > 0 {
		if err := draft.validateRules(); err != nil {
			return nil, draft, fmt.Errorf("规则无效：%v", err)
		}
	}
	if draft.Enabled {
		if _, err := draft.validateForRun(regions, ocrScreenBounds{}, false); err != nil {
			return nil, draft, fmt.Errorf("条件不完整：%v", err)
		}
	}
	return regions, draft, nil
}

func (m *TForm1) saveOCRConditionDraft() {
	regions, draft, err := m.buildOCRConditionDraft()
	if err != nil {
		m.setOCRDraftError(err.Error(), true)
		return
	}
	m.ocrRegions = regions
	m.ocrCond = draft
	m.persistOCRCondition()
	m.refreshOCRConditionUI()
	m.setOCRDraftError("已保存，下一次开始连点生效", false)
	slogf("OCR 停止条件配置已保存：区域 %d 个，规则 %d 条，延迟 %d/%d ms",
		len(m.ocrRegions), len(m.ocrCond.Rules), m.ocrCond.CaptureDelayMs, m.ocrCond.RetryDelayMs)
}
