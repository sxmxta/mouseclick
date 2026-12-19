package app

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/energye/lcl/lcl"
	"github.com/energye/lcl/types"
	"github.com/energye/lcl/types/colors"
)

// 序列编辑区的版面（400 宽窗口）。横向固定四列：左标签 16、左控件 92、
// 右标签 232、右控件 292；纵向所有行间距统一，分组标题前后留白一致。
const (
	seqFormWidth          = 400
	seqContentLeft        = 16
	seqContentWidth       = 368
	seqPanelTop           = 112
	seqPanelHeightCompact = 576 // 基准高度：无工具行、无终点行、无校验行
	seqLabelWidth         = 72
	seqCtrlX              = 92
	seqLabel2X            = 232
	seqLabel2Width        = 52
	seqCtrl2X             = 292
	seqCtrl2Width         = 92
)

// 动作下拉的顺序：索引与常量一一对应，新增动作只能追加在末尾，避免旧脚本错位
const (
	actClickIndex = iota
	actHoldIndex
	actDragIndex
	actWheelIndex
	actKeyIndex
	actMoveIndex
)

var seqActionNames = []string{"点击", "长按", "拖拽", "滚轮", "按键", "自动走到坐标"}

// initSequenceUI 创建脚本模式所需的全部控件。这些控件不在 Designer 布局里，
// 只在脚本模式显示，不影响现有的单击/双击界面。
func (m *TForm1) initSequenceUI() {
	m.editingStep = -1
	m.pickTarget = 0

	// 统一窗口宽度：脚本面板与常规模式共用一套左右边距
	m.SetWidth(seqFormWidth)

	// 常规模式的整宽控件跟着窗口延长，避免右侧留出参差的空白
	m.TrackBarSpeed.SetWidth(seqContentWidth)
	m.TrackBarDoubleGap.SetWidth(seqContentWidth)
	m.TrackBarDoubleInterval.SetWidth(seqContentWidth)
	m.LabelSpeed.SetWidth(seqContentWidth)
	m.LabelDoubleGap.SetWidth(seqContentWidth)
	m.LabelDoubleInterval.SetWidth(seqContentWidth)
	m.CheckBoxLock.SetWidth(seqContentWidth)
	m.ButtonToggle.SetWidth(seqContentWidth)
	m.LabelHint.SetWidth(seqContentWidth)
	m.CheckBoxCloseToTray.SetLeft(seqFormWidth - seqContentLeft - 96)
	m.CheckBoxCloseToTray.SetWidth(96)
	m.ComboBoxHotkey.SetWidth(120)
	m.LinkGitHub.SetLeft(seqContentLeft)
	m.LinkGitHub.SetWidth(seqContentWidth)
	m.LinkGitHub.SetAlignment(types.TaRightJustify)
	m.initRouteCommonUI()

	// 三个模式用两个字的短标签，与上方「鼠标按键」单选行同列对齐
	m.RadioSingle.SetCaption("连点")
	m.LabelMode.SetCaption("模式")
	m.RadioDouble.SetCaption("双击")
	m.RadioSingle.SetLeft(88)
	m.RadioSingle.SetTop(82)
	m.RadioSingle.SetWidth(56)
	m.RadioDouble.SetLeft(150)
	m.RadioDouble.SetTop(82)
	m.RadioDouble.SetWidth(56)

	r := lcl.NewRadioButton(m)
	r.SetCaption("脚本")
	r.SetLeft(215)
	r.SetTop(82)
	r.SetWidth(56)
	r.SetHeight(22)
	r.SetParent(m)
	r.SetOnClick(func(lcl.IObject) { m.setMode(modeScript) })
	m.RadioScript = r

	// 模式说明放在单选行上方（脚本模式下"鼠标按键"整行隐藏，位置空着）
	m.LabelSeqHead = m.seqLabel(m, "脚本模式：把鼠标动作写成步骤，按顺序自动执行", seqContentLeft, 52, seqContentWidth)
	m.LabelSeqHead.Font().SetColor(colors.RGBToColor(110, 110, 110))
	m.LabelSeqHead.SetVisible(false)

	panel := lcl.NewPanel(m)
	panel.SetBevelOuter(types.BvNone)
	panel.SetCaption("")
	panel.SetColor(colors.RGBToColor(255, 255, 255))
	panel.SetLeft(0)
	panel.SetTop(seqPanelTop)
	panel.SetWidth(seqFormWidth)
	panel.SetHeight(seqPanelHeightCompact)
	panel.SetParent(m)
	panel.SetVisible(false)
	m.PanelSeq = panel

	// ②/③ 及列表放进容器；高度按内容撑开，不出现滚动条
	sb := lcl.NewScrollBox(m)
	sb.SetParent(panel)
	sb.SetLeft(0)
	sb.SetTop(0)
	sb.SetWidth(seqFormWidth)
	sb.SetHeight(seqPanelHeightCompact)
	sb.SetAutoScroll(false) // 高度按内容撑开，不允许滚轮/滚动条滚动
	sb.SetColor(colors.RGBToColor(255, 255, 255))
	m.SeqScroll = sb
	p := lcl.IWinControl(sb) // 后续控件统一挂到滚动容器里

	m.LabelStepHead = m.seqHead(sb, "① 步骤列表", 4)
	m.LabelActHead = m.seqHead(sb, "② 动作设置", 192)
	m.LabelRunHead = m.seqHead(sb, "③ 运行设置", 374)
	m.LabelRunHead.SetWidth(84)
	m.BtnImportCfg = m.seqButton(sb, "导入", 100, 378, 40, 24, func(lcl.IObject) { m.importScriptConfig() })
	m.BtnImportCfg.SetHint("从 JSON 文件导入完整脚本配置（步骤 + 运行设置 + 识图/校准）")
	m.BtnImportCfg.SetShowHint(true)
	m.BtnExportCfg = m.seqButton(sb, "导出", 144, 378, 40, 24, func(lcl.IObject) { m.exportScriptConfig() })
	m.BtnExportCfg.SetHint("把完整脚本配置导出成 JSON 文件")
	m.BtnExportCfg.SetShowHint(true)
	m.BtnGlyphImport = m.seqButton(sb, "导入模板", 188, 378, 68, 24, func(lcl.IObject) { m.importGlyphTemplates() })
	m.BtnGlyphImport.SetHint("导入数字模板：0.png–9.png，分隔符可选 mh.png=冒号；所有「自动走到坐标」步骤共用（全局设置）")
	m.BtnGlyphImport.SetShowHint(true)
	m.BtnShowLog = m.seqButton(sb, "执行日志", 260, 378, 64, 24, func(lcl.IObject) { m.toggleLogPanel() })
	m.BtnShowLog.SetHint("打开 / 关闭主窗右侧的执行日志面板")
	m.BtnShowLog.SetShowHint(true)
	m.BtnHelp = m.seqButton(sb, "说明", 328, 378, 48, 24, func(lcl.IObject) { m.toggleHelpWindow() })
	m.BtnHelp.SetHint("查看脚本使用说明（大白话版）：开着小窗也能继续操作")
	m.BtnHelp.SetShowHint(true)
	m.initLogPanel()

	lb := lcl.NewListBox(m)
	lb.SetLeft(seqContentLeft)
	lb.SetTop(30)
	lb.SetWidth(seqContentWidth)
	lb.SetHeight(116)
	lb.SetColor(colors.RGBToColor(255, 255, 255))
	lb.SetParent(sb)
	lb.SetOnClick(func(lcl.IObject) { m.loadStepFromList() })
	// 运行时用代码改选中行（高亮当前步骤），不能让它触发 OnClick 改写编辑中的字段
	lb.SetClickOnSelChange(false)
	// 多选：Ctrl 点选、Shift 连选，供批量删除 / 整块上下移动
	lb.SetMultiSelect(true)
	lb.SetExtendedSelect(true)
	m.ListSteps = lb

	m.BtnStepAdd = m.seqButton(sb, "新增步骤", 16, 152, 76, 28, func(lcl.IObject) { m.addStep() })
	m.BtnStepApply = m.seqButton(p, "保存本步", 100, 152, 76, 28, func(lcl.IObject) { m.applyStep() })
	m.BtnStepDel = m.seqButton(p, "删除", 184, 152, 52, 28, func(lcl.IObject) { m.deleteStep() })
	m.BtnStepUp = m.seqButton(p, "↑", 244, 152, 40, 28, func(lcl.IObject) { m.moveStep(-1) })
	m.BtnStepDown = m.seqButton(p, "↓", 292, 152, 40, 28, func(lcl.IObject) { m.moveStep(1) })
	m.BtnStepClear = m.seqButton(p, "清空", 340, 152, 44, 28, func(lcl.IObject) { m.clearSteps() })
	m.BtnStepUp.SetHint("选中多行时整块上移")
	m.BtnStepUp.SetShowHint(true)
	m.BtnStepDown.SetHint("选中多行时整块下移")
	m.BtnStepDown.SetShowHint(true)
	m.BtnStepClear.SetHint("清空全部步骤（会二次确认）")
	m.BtnStepClear.SetShowHint(true)
	m.BtnRecord = m.seqButton(p, "● 录制", seqCtrl2X, 1, seqCtrl2Width, 22, func(lcl.IObject) { m.toggleRecord() })

	m.seqLabel(p, "动作", seqContentLeft, 226, seqLabelWidth)
	m.ComboAct = m.seqCombo(p, seqActionNames, actClickIndex, seqCtrlX, 218, 120, nil)
	m.LabelBtn = m.seqLabel(p, "按键", seqLabel2X, 226, seqLabel2Width)
	m.ComboBtn = m.seqCombo(p, []string{"左键", "中键", "右键"}, 0, seqCtrl2X, 218, seqCtrl2Width, nil)

	m.LabelPosStart = m.seqLabel(p, "位置", seqContentLeft, 258, 60)
	m.LabelPosX1 = m.seqLabel(p, "X", 76, 258, 16)
	m.EditX = m.seqEdit(p, "", 92, 250, 72)
	m.LabelPosY1 = m.seqLabel(p, "Y", 168, 258, 16)
	m.EditY = m.seqEdit(p, "", 184, 250, 72)
	m.BtnPickFrom = m.seqButton(p, "取点", seqCtrl2X, 248, seqCtrl2Width, 28, func(lcl.IObject) { m.onPickFrom() })

	// 键盘步骤的按键输入：和位置行共用一块区域，按动作类型显隐
	m.LabelKeyCap = m.seqLabel(p, "键", seqContentLeft, 258, 60)
	m.ComboKey = lcl.NewComboBox(m)
	m.ComboKey.SetStyle(types.CsDropDown)
	for _, name := range keyPresetNames() {
		m.ComboKey.Items().Add(name)
	}
	m.ComboKey.SetText("A")
	m.ComboKey.SetLeft(seqCtrlX)
	m.ComboKey.SetTop(250)
	m.ComboKey.SetWidth(140)
	m.ComboKey.SetHeight(24)
	m.ComboKey.SetParent(p)
	m.ComboKey.SetVisible(false)
	m.LabelKeyCap.SetVisible(false)
	m.LabelKeyTip = m.seqLabel(p, "可输入 Ctrl+C、F5、A 等", 240, 258, 128)
	m.LabelKeyTip.Font().SetColor(colors.RGBToColor(110, 110, 110))
	m.LabelKeyTip.SetVisible(false)

	m.LabelPosEnd = m.seqLabel(p, "终点", seqContentLeft, 290, 60)
	m.LabelPosX2 = m.seqLabel(p, "X", 76, 290, 16)
	m.EditX2 = m.seqEdit(p, "", 92, 282, 72)
	m.LabelPosY2 = m.seqLabel(p, "Y", 168, 290, 16)
	m.EditY2 = m.seqEdit(p, "", 184, 282, 72)
	m.BtnPickTo = m.seqButton(p, "取终点", seqCtrl2X, 280, seqCtrl2Width, 28, func(lcl.IObject) { m.pickCursor(1) })

	m.LabelParam = m.seqLabel(p, "参数", seqContentLeft, 290, seqLabelWidth)
	m.EditParam = m.seqEdit(p, "", seqCtrlX, 282, 60)
	m.LabelParamTip = m.seqLabel(p, "", 158, 290, 226)
	m.LabelParamTip.Font().SetColor(colors.RGBToColor(110, 110, 110))

	m.LabelGap = m.seqLabel(p, "间隔", seqContentLeft, 322, seqLabelWidth)
	m.EditGap = m.seqEdit(p, "50", seqCtrlX, 314, 60)
	m.LabelGapMs = m.seqLabel(p, "ms", 158, 322, 20)
	m.LabelRepeat = m.seqLabel(p, "重复", seqLabel2X, 322, seqLabel2Width)
	m.EditRepeat = m.seqEdit(p, "1", seqCtrl2X, 314, seqCtrl2Width)

	m.LabelLoop = m.seqLabel(p, "循环", seqContentLeft, 386, seqLabelWidth)
	m.ComboLoop = m.seqCombo(p, []string{"跑一遍", "循环 N 次", "一直循环"}, 0, seqCtrlX, 378, 120, nil)
	m.LabelLoopCnt = m.seqLabel(p, "次数", seqLabel2X, 386, seqLabel2Width)
	m.EditLoopCnt = m.seqEdit(p, "1", seqCtrl2X, 378, seqCtrl2Width)

	m.LabelMaxDur = m.seqLabel(p, "总时长", seqContentLeft, 418, seqLabelWidth)
	m.EditMaxDur = m.seqEdit(p, "0", seqCtrlX, 410, 60)
	m.LabelMaxSec = m.seqLabel(p, "秒", 158, 418, 16)
	m.LabelMaxClick = m.seqLabel(p, "最多(次)", seqLabel2X, 418, seqLabel2Width)
	m.EditMaxClick = m.seqEdit(p, "0", seqCtrl2X, 410, seqCtrl2Width)

	m.LabelDelay = m.seqLabel(p, "延迟", seqContentLeft, 450, seqLabelWidth)
	m.EditDelay = m.seqEdit(p, "0", seqCtrlX, 442, 60)
	m.LabelDelayTip = m.seqLabel(p, "秒", 158, 450, 16)
	m.LabelDelayTip.Font().SetColor(colors.RGBToColor(110, 110, 110))
	m.LabelLoopGap = m.seqLabel(p, "循环间隔", 184, 450, 64)
	m.LabelLoopGap.Font().SetColor(colors.RGBToColor(110, 110, 110))
	m.EditLoopGap = m.seqEdit(p, "0", 252, 442, 60)
	m.EditLoopGap.SetHint("每一轮全部步骤跑完后，等多少秒再开始下一轮；最后一轮结束不等待（0 = 立即）")
	m.EditLoopGap.SetShowHint(true)
	m.LabelGapSec = m.seqLabel(p, "秒", 316, 450, 16)
	m.LabelGapSec.Font().SetColor(colors.RGBToColor(110, 110, 110))

	m.initRouteSeqUI(p)
	m.LabelRecKey = m.seqLabel(p, "录制热键", seqContentLeft, 514, seqLabelWidth)
	recNames := make([]string, 0, len(hotkeyOptions))
	for _, opt := range hotkeyOptions {
		recNames = append(recNames, opt.name)
	}
	m.ComboRecKey = m.seqCombo(p, recNames, defaultRecordHotkeyIndex, seqCtrlX, 506, 120, func(lcl.IObject) { m.onRecordHotkeyChanged() })
	m.ComboRecKey.SetHint("随时按录制热键开始 / 停止录制")
	m.ComboRecKey.SetShowHint(true)

	m.CheckRecordHide = lcl.NewCheckBox(m)
	m.CheckRecordHide.SetCaption("录制时隐藏窗口")
	m.CheckRecordHide.SetLeft(220)
	m.CheckRecordHide.SetTop(508)
	m.CheckRecordHide.SetWidth(160)
	m.CheckRecordHide.SetHeight(22)
	m.CheckRecordHide.SetParent(p)
	m.CheckRecordHide.SetHint("勾选时录制倒计时结束自动最小化窗口；不勾选则保持窗口可见")
	m.CheckRecordHide.SetShowHint(true)
	m.CheckRecordHide.SetOnClick(func(lcl.IObject) {
		if m.loadingConfig {
			return
		}
		hide := m.CheckRecordHide.Checked()
		m.cfg.update(func(c *appConfig) { c.RecordHideWindow = hide })
	})

	for _, l := range []lcl.ILabel{m.LabelBtn, m.LabelRepeat, m.LabelLoopCnt, m.LabelMaxClick} {
		l.SetAlignment(types.TaRightJustify)
	}

	m.LabelSeqTip = m.seqLabel(p, "取点会倒计时 3 秒，先把鼠标移到目标位置", seqContentLeft, 550, seqContentWidth)
	m.LabelSeqTip.Font().SetColor(colors.RGBToColor(110, 110, 110))

	m.pickTimer = lcl.NewTimer(m)
	m.pickTimer.SetInterval(1000)
	m.pickTimer.SetEnabled(false)
	m.pickTimer.SetOnTimer(func(lcl.IObject) { m.onPickTick() })

	m.recTimer = lcl.NewTimer(m)
	m.recTimer.SetInterval(1000)
	m.recTimer.SetEnabled(false)
	m.recTimer.SetOnTimer(func(lcl.IObject) { m.onRecTick() })

	m.initVisionUI(p)
	m.initVerifyUI(p)

	m.ComboAct.SetOnChange(func(lcl.IObject) { m.updateActionUI() })
	m.ComboBtn.SetOnChange(func(lcl.IObject) { m.persistSequence() })
	m.ComboLoop.SetOnChange(func(lcl.IObject) { m.updateLoopUI(); m.persistSequence() })
	for _, ed := range []lcl.IEdit{m.EditLoopCnt, m.EditMaxDur, m.EditMaxClick, m.EditDelay, m.EditLoopGap} {
		ed.SetOnChange(func(lcl.IObject) { m.persistSequence() })
	}

	m.updateActionUI()
	m.updateLoopUI()
}

func (m *TForm1) seqLabel(parent lcl.IWinControl, text string, left, top, width int32) lcl.ILabel {
	l := lcl.NewLabel(m)
	l.SetAutoSize(false)
	l.SetCaption(text)
	l.SetLeft(left)
	l.SetTop(top)
	l.SetWidth(width)
	l.SetHeight(18)
	l.SetParent(parent)
	return l
}

func (m *TForm1) seqEdit(parent lcl.IWinControl, text string, left, top, width int32) lcl.IEdit {
	e := lcl.NewEdit(m)
	e.SetText(text)
	e.SetLeft(left)
	e.SetTop(top)
	e.SetWidth(width)
	e.SetHeight(24)
	e.SetParent(parent)
	return e
}

func (m *TForm1) seqButton(parent lcl.IWinControl, caption string, left, top, width, height int32, fn lcl.TNotifyEvent) lcl.IButton {
	b := lcl.NewButton(m)
	b.SetCaption(caption)
	b.SetLeft(left)
	b.SetTop(top)
	b.SetWidth(width)
	b.SetHeight(height)
	b.SetParent(parent)
	b.SetOnClick(fn)
	return b
}

func (m *TForm1) seqCombo(parent lcl.IWinControl, items []string, index int32, left, top, width int32, fn lcl.TNotifyEvent) lcl.IComboBox {
	c := lcl.NewComboBox(m)
	c.SetStyle(types.CsDropDownList)
	for _, it := range items {
		c.Items().Add(it)
	}
	c.SetItemIndex(index)
	c.SetLeft(left)
	c.SetTop(top)
	c.SetWidth(width)
	c.SetHeight(24)
	c.SetParent(parent)
	if fn != nil {
		c.SetOnChange(fn)
	}
	return c
}

// ---------- 布局与动作联动 ----------

// seqHead 分组标题：加粗、深色，用来分隔「步骤 / 动作 / 运行」三块
func (m *TForm1) seqHead(parent lcl.IWinControl, text string, top int32) lcl.ILabel {
	l := m.seqLabel(parent, text, seqContentLeft, top, seqContentWidth)
	l.Font().SetStyle(types.NewSet(types.FsBold))
	l.Font().SetColor(colors.RGBToColor(40, 70, 120))
	return l
}

func (m *TForm1) seqWithEnd() bool {
	return m.ComboAct != nil && m.ComboAct.ItemIndex() == actDragIndex
}

// setSeqTip ② 下方的说明行：普通提示灰色，校验错误用红色，避免漏看
func (m *TForm1) setSeqTip(text string, isError bool) {
	if m.LabelSeqTip == nil {
		return
	}
	m.LabelSeqTip.SetCaption(text)
	if isError {
		m.LabelSeqTip.Font().SetColor(colors.RGBToColor(200, 60, 60))
	} else {
		m.LabelSeqTip.Font().SetColor(colors.RGBToColor(110, 110, 110))
	}
}

// updateLoopUI 只有「循环 N 次」时「次数」才有意义，其他模式置灰，避免以为填了会生效
func (m *TForm1) updateLoopUI() {
	if m.ComboLoop == nil || m.EditLoopCnt == nil {
		return
	}
	m.EditLoopCnt.SetEnabled(m.ComboLoop.ItemIndex() == 1)
}

// updateActionUI 动作变了就改标签、说明和显隐：滚轮 / 按键不要鼠标按键，
// 走到坐标换成绑定 / 框选 / 校准按钮，非拖拽不要终点
func (m *TForm1) updateActionUI() {
	if m.ComboAct == nil {
		return
	}
	idx := m.ComboAct.ItemIndex()
	prevAct := m.lastActIdx
	actChanged := idx != m.lastActIdx
	m.lastActIdx = idx
	isKey := idx == actKeyIndex
	isMove := idx == actMoveIndex
	if actChanged && !m.loadingConfig {
		if isMove {
			// 切到「走到坐标」时显式填入默认值：间隔 200ms、超时 60s
			// （误差只在为空时补 0，避免覆盖从步骤加载的显式值）
			if m.EditGap != nil {
				m.EditGap.SetText("200")
			}
			if m.EditRepeat != nil {
				m.EditRepeat.SetText("60")
			}
		} else if prevAct == actMoveIndex && m.EditRepeat != nil {
			// 从走到坐标切回其它动作：这一格从「超时秒」变回「重复」，
			// 不能把 60 秒当成“重复 60 次”，重置为 1
			m.EditRepeat.SetText("1")
		}
	}
	if isMove && m.EditParam != nil && m.EditParam.Text() == "" {
		m.EditParam.SetText("0") // 误差默认 0：切到走到坐标时把默认值显示出来
	}
	var paramCap, paramTip, posCap string
	posCap = "位置"
	if isMove {
		posCap = "目标"
		paramCap = "误差"
		paramTip = "允许偏差，0=必须精确到目标格"
	} else {
		switch idx {
		case actHoldIndex:
			paramCap = "长按"
			paramTip = "毫秒"
			m.BtnPickFrom.SetCaption("取点")
		case actDragIndex:
			paramCap = "步数"
			paramTip = "分几次移动（2–60，越大越慢）"
			posCap = "起点"
			m.BtnPickFrom.SetCaption("取起点")
		case actWheelIndex:
			paramCap = "档数"
			paramTip = "正数向上，负数向下"
			m.BtnPickFrom.SetCaption("取点")
		case actKeyIndex:
			paramCap = "按住"
			paramTip = "毫秒（默认 30）"
		default:
			paramCap = "按住"
			paramTip = "毫秒（默认 30）"
			m.BtnPickFrom.SetCaption("取点")
		}
	}
	m.LabelPosStart.SetCaption(posCap)
	m.LabelParam.SetCaption(paramCap)
	m.LabelParamTip.SetCaption(paramTip)

	showBtn := !isMove && idx != actWheelIndex && !isKey
	m.LabelBtn.SetVisible(showBtn)
	m.ComboBtn.SetVisible(showBtn)

	showPos := !isKey
	m.LabelPosStart.SetVisible(showPos)
	m.LabelPosX1.SetVisible(showPos)
	m.LabelPosY1.SetVisible(showPos)
	m.EditX.SetVisible(showPos)
	m.EditY.SetVisible(showPos)
	// 走到坐标不再单独放绑定按钮：统一用「输入方式」行右侧的「绑定窗口」
	m.BtnPickFrom.SetVisible(showPos && !isMove)
	m.LabelKeyCap.SetVisible(isKey)
	m.ComboKey.SetVisible(isKey)
	m.LabelKeyTip.SetVisible(isKey)
	m.LabelParamTip.SetVisible(!isMove)
	// 走到坐标用「超时秒」（0=不限），其它动作是「重复」
	if isMove {
		m.LabelRepeat.SetCaption("超时秒")
	} else {
		m.LabelRepeat.SetCaption("重复")
	}
	m.LabelRepeat.SetVisible(true)
	m.EditRepeat.SetVisible(true)

	m.updateVisionUI(isMove)
	m.updateVerifyUI(isMove)

	m.layoutSeqFields()
	m.layoutSeqWindow()
}

// seqVerifyRowVisible 「走到坐标」以外的动作都有一行“生效校验”设置
func (m *TForm1) seqVerifyRowVisible() bool {
	return m.ComboAct != nil && m.ComboAct.ItemIndex() != actMoveIndex
}

// seqPanelHeight 面板内容高度 = 基准 + 工具行 + 终点行 + 校验行
func (m *TForm1) seqPanelHeight() int32 {
	h := int32(seqPanelHeightCompact) + 32 // ③ 标题行的导入/导出/日志按钮
	if m.seqWithEnd() {
		h += 32
	}
	if m.seqVerifyRowVisible() {
		h += 32
	}
	return h
}

// seqViewportHeight 面板可视高度 = 内容高度：窗口按内容撑开，不再出现滚动条
func (m *TForm1) seqViewportHeight(content int32) int32 {
	return content
}

// layoutSeqFields 按是否需要终点行 / 校验行，把下面的行整体下移
func (m *TForm1) layoutSeqFields() {
	withEnd := m.seqWithEnd()
	m.LabelPosEnd.SetVisible(withEnd)
	m.LabelPosX2.SetVisible(withEnd)
	m.EditX2.SetVisible(withEnd)
	m.LabelPosY2.SetVisible(withEnd)
	m.EditY2.SetVisible(withEnd)
	m.BtnPickTo.SetVisible(withEnd)

	var shift int32
	if withEnd {
		shift = 32
	}
	var vshift int32
	if m.seqVerifyRowVisible() {
		vshift = 32
	}

	// 生效校验行占 354 这一行（仅非自动走到坐标动作显示）
	m.CheckVerify.SetTop(350 + shift)
	m.BtnVerifyPick.SetTop(348 + shift)
	m.LabelVerifyRetry.SetTop(356 + shift)
	m.EditVerifyRetry.SetTop(348 + shift)
	m.LabelVerifyInfo.SetTop(356 + shift)

	m.LabelParam.SetTop(290 + shift)
	m.EditParam.SetTop(282 + shift)
	m.LabelParamTip.SetTop(290 + shift)

	m.LabelGap.SetTop(322 + shift)
	m.EditGap.SetTop(314 + shift)
	m.LabelGapMs.SetTop(322 + shift)
	m.LabelRepeat.SetTop(322 + shift)
	m.EditRepeat.SetTop(314 + shift)

	// 导入 / 导出 / 导入模板 / 执行日志 / 说明 工具行
	toolTop := 354 + shift + vshift
	m.BtnImportCfg.SetTop(toolTop)
	m.BtnExportCfg.SetTop(toolTop)
	m.BtnGlyphImport.SetTop(toolTop)
	m.BtnShowLog.SetTop(toolTop)
	m.BtnHelp.SetTop(toolTop)

	m.LabelRunHead.SetTop(386 + shift + vshift)
	m.LabelLoop.SetTop(418 + shift + vshift)
	m.ComboLoop.SetTop(410 + shift + vshift)
	m.LabelLoopCnt.SetTop(418 + shift + vshift)
	m.EditLoopCnt.SetTop(410 + shift + vshift)

	m.LabelMaxDur.SetTop(450 + shift + vshift)
	m.EditMaxDur.SetTop(442 + shift + vshift)
	m.LabelMaxSec.SetTop(450 + shift + vshift)
	m.LabelMaxClick.SetTop(450 + shift + vshift)
	m.EditMaxClick.SetTop(442 + shift + vshift)

	m.LabelDelay.SetTop(482 + shift + vshift)
	m.EditDelay.SetTop(474 + shift + vshift)
	m.LabelDelayTip.SetTop(482 + shift + vshift)
	m.LabelLoopGap.SetTop(482 + shift + vshift)
	m.EditLoopGap.SetTop(474 + shift + vshift)
	m.LabelGapSec.SetTop(482 + shift + vshift)

	m.LabelRouteSeq.SetTop(514 + shift + vshift)
	m.ComboRouteSeq.SetTop(506 + shift + vshift)
	m.BtnRouteBind.SetTop(506 + shift + vshift)
	m.LabelRouteTip.SetTop(514 + shift + vshift)

	m.LabelRecKey.SetTop(546 + shift + vshift)
	m.ComboRecKey.SetTop(538 + shift + vshift)
	m.CheckRecordHide.SetTop(540 + shift + vshift)

	m.LabelVisionState.SetTop(253 + shift + vshift)
	tipTop := int32(582 + shift + vshift)
	if m.ComboAct != nil && m.ComboAct.ItemIndex() == actMoveIndex {
		tipTop = 546 + shift + vshift // 走到坐标时录制行隐藏，提示上移收掉空白
	}
	m.LabelSeqTip.SetTop(tipTop)

	contentH := m.seqPanelHeight()
	vp := m.seqViewportHeight(contentH)
	if m.SeqScroll != nil {
		m.SeqScroll.SetHeight(vp)
		if vb := m.SeqScroll.VertScrollBar(); vb != nil {
			vb.SetRange(0)
			vb.SetVisible(false)
		}
		if hb := m.SeqScroll.HorzScrollBar(); hb != nil {
			hb.SetRange(0)
			hb.SetVisible(false)
		}
	}
	m.PanelSeq.SetHeight(vp)
}

// layoutSeqWindow 面板高度变化后，下面的按钮、提示和窗口一起贴合
func (m *TForm1) layoutSeqWindow() {
	h := int32(seqPanelHeightCompact)
	if m.PanelSeq != nil {
		h = m.PanelSeq.Height()
	}
	btnTop := int32(seqPanelTop) + h + 12
	m.ButtonToggle.SetTop(btnTop)
	m.LabelHint.SetTop(btnTop + 58)
	linkTop := btnTop + 58 + hintHeight + 6
	m.LinkGitHub.SetTop(linkTop)
	m.LinkGitHub.SetVisible(true)
	m.SetHeight(linkTop + 20 + 6)
	m.syncLogPanel()
}

// showSeqMode 进入/离开脚本模式时统一切换面板与模式说明
func (m *TForm1) showSeqMode(on bool) {
	if m.PanelSeq == nil {
		return
	}
	m.LabelSeqHead.SetVisible(on)
	m.PanelSeq.SetVisible(on)
	if on {
		m.updateActionUI()
		m.reloadStepList()
	}
}

// ---------- 数据与界面同步 ----------

func (m *TForm1) applySeqConfig(cfg seqConfig) {
	cfg = cfg.normalized()
	m.seq = append([]seqStep{}, cfg.Steps...)
	m.seqCfg = cfg

	prev := m.loadingConfig
	m.loadingConfig = true
	switch cfg.LoopMode {
	case loopCount:
		m.ComboLoop.SetItemIndex(1)
	case loopForever:
		m.ComboLoop.SetItemIndex(2)
	default:
		m.ComboLoop.SetItemIndex(0)
	}
	m.EditLoopCnt.SetText(strconv.Itoa(cfg.LoopCount))
	m.EditMaxDur.SetText(strconv.Itoa(cfg.MaxDurationSec))
	m.EditMaxClick.SetText(strconv.Itoa(cfg.MaxClicks))
	m.EditDelay.SetText(strconv.Itoa(cfg.StartDelayMs / 1000))
	m.EditLoopGap.SetText(strconv.Itoa(cfg.LoopGapSec))
	m.loadingConfig = prev

	m.updateLoopUI()
	m.reloadStepList()
}

func (m *TForm1) reloadStepList() {
	if m.ListSteps == nil {
		return
	}
	m.lastRunStep = 0
	lb := m.ListSteps.Items()
	lb.BeginUpdate()
	lb.Clear()
	for i, st := range m.seq {
		lb.Add(st.listText(i))
	}
	lb.EndUpdate()
	if len(m.seq) == 0 {
		m.editingStep = -1
	} else if m.editingStep < 0 || m.editingStep >= int32(len(m.seq)) {
		m.editingStep = int32(len(m.seq) - 1)
	}
	if m.editingStep >= 0 && m.editingStep < int32(len(m.seq)) {
		m.ListSteps.SetItemIndex(m.editingStep)
		m.writeStepFields(m.seq[m.editingStep])
	}

	if m.LabelStepHead != nil {
		if len(m.seq) == 0 {
			m.LabelStepHead.SetCaption("① 步骤列表（空，点「录制」开始）")
		} else {
			m.LabelStepHead.SetCaption(fmt.Sprintf("① 步骤列表（%d 步）", len(m.seq)))
		}
	}
}

// highlightRunningStep 脚本运行时把当前正在执行的步骤在列表里选中高亮（与点选行同一效果），
// 停止后把选中状态还原到正在编辑的步骤
func (m *TForm1) highlightRunningStep(state runState) {
	if m.ListSteps == nil {
		return
	}
	if state == stateRunning {
		step, total, _, _ := m.run.progress()
		if step < 1 || step > total || step == m.lastRunStep {
			return
		}
		m.lastRunStep = step
		m.ListSteps.ClearSelection()
		m.ListSteps.SetItemIndex(step - 1)
		m.ListSteps.MakeCurrentVisible()
		return
	}
	if m.lastRunStep == 0 {
		return
	}
	m.lastRunStep = 0
	if m.editingStep >= 0 && m.editingStep < int32(len(m.seq)) {
		m.ListSteps.ClearSelection()
		m.ListSteps.SetItemIndex(m.editingStep)
		m.ListSteps.MakeCurrentVisible()
	}
}

func (m *TForm1) writeStepFields(st seqStep) {
	prev := m.loadingConfig
	m.loadingConfig = true
	switch st.Action {
	case actHold:
		m.ComboAct.SetItemIndex(actHoldIndex)
	case actDrag:
		m.ComboAct.SetItemIndex(actDragIndex)
	case actWheel:
		m.ComboAct.SetItemIndex(actWheelIndex)
	case actKey:
		m.ComboAct.SetItemIndex(actKeyIndex)
		m.ComboKey.SetText(st.Key)
	case actMove:
		m.ComboAct.SetItemIndex(actMoveIndex)
	default:
		m.ComboAct.SetItemIndex(actClickIndex)
	}
	switch parseButton(st.Button) {
	case btnMiddle:
		m.ComboBtn.SetItemIndex(1)
	case btnRight:
		m.ComboBtn.SetItemIndex(2)
	default:
		m.ComboBtn.SetItemIndex(0)
	}
	m.EditX.SetText(coordText(st.X))
	m.EditY.SetText(coordText(st.Y))
	m.EditX2.SetText(coordText(st.X2))
	m.EditY2.SetText(coordText(st.Y2))
	m.EditParam.SetText(strconv.Itoa(st.Param))
	m.EditGap.SetText(strconv.Itoa(st.DelayMs))
	if st.Action == actMove {
		m.EditRepeat.SetText(strconv.Itoa(st.MoveTimeoutSec))
	} else {
		m.EditRepeat.SetText(strconv.Itoa(st.Repeat))
	}
	m.CheckVerify.SetChecked(st.Verify)
	m.EditVerifyRetry.SetText(strconv.Itoa(st.VerifyRetry))
	m.verifyBufX, m.verifyBufY, m.verifyBufW, m.verifyBufH = st.VerifyX, st.VerifyY, st.VerifyW, st.VerifyH
	m.updateVerifyInfo()
	m.loadingConfig = prev
	m.updateActionUI()
}

// stagedCurrentStep 校验并生成当前编辑区对应的步骤（含“保留原轨迹”逻辑）；
// ok=false 时 why 说明哪里不合法
func (m *TForm1) stagedCurrentStep() (st seqStep, ok bool, why string) {
	st = m.readStepFields()
	if st.Action == actDrag && (!st.hasPos() || !st.hasEnd()) {
		return st, false, "当前行是拖拽但缺起点/终点坐标，先补全或改回再切换"
	}
	if st.Action == actMove && !st.hasPos() {
		return st, false, "当前行是走到坐标但目标 X/Y 为空，先补全再切换"
	}
	if st.Action != actMove && m.CheckVerify.Checked() && (m.verifyBufW < 4 || m.verifyBufH < 4) {
		return st, false, "当前行勾选了生效校验但没框选校验区"
	}
	if st.Action == actKey && !keyComboValid(st.Key) {
		return st, false, "按键写法无法识别，可填 A、F5、Ctrl+C、Num+ 这类名称"
	}
	if st.Action == actDrag && len(st.Path) == 0 {
		old := m.seq[m.editingStep]
		if old.Action == actDrag && len(old.Path) >= 2 && st.hasPos() && st.hasEnd() &&
			st.X == old.Path[0].X && st.Y == old.Path[0].Y &&
			st.X2 == old.Path[len(old.Path)-1].X && st.Y2 == old.Path[len(old.Path)-1].Y {
			st.Path = old.Path
			st = st.normalized()
		}
	}
	return st, true, ""
}

// commitCurrentStepFields 切行/新增/开始运行前自动保存当前编辑区；
// ok=false 表示有无效修改（调用方应阻止切换并给出 why）
func (m *TForm1) commitCurrentStepFields() (changed bool, ok bool, why string) {
	if m.editingStep < 0 || m.editingStep >= int32(len(m.seq)) {
		return false, true, ""
	}
	st, valid, why := m.stagedCurrentStep()
	if !valid {
		return false, false, why
	}
	if seqStepEditedEqual(st, m.seq[m.editingStep]) {
		return false, true, ""
	}
	m.seq[m.editingStep] = st
	return true, true, ""
}

func (m *TForm1) loadStepFromList() {
	idx := m.ListSteps.ItemIndex()
	if idx < 0 || idx >= int32(len(m.seq)) {
		return
	}
	if idx != m.editingStep {
		changed, ok, why := m.commitCurrentStepFields()
		if !ok {
			m.setSeqTip(why, true)
			if m.editingStep >= 0 && int(m.editingStep) < len(m.seq) {
				m.ListSteps.SetItemIndex(m.editingStep)
			}
			return
		}
		if changed {
			// 刷新旧行摘要，同时保留多选状态
			sel := make([]bool, len(m.seq))
			for i := range sel {
				sel[i] = m.ListSteps.Selected(int32(i))
			}
			m.reloadStepList()
			for i := 0; i < len(m.seq) && i < len(sel); i++ {
				if sel[i] {
					m.ListSteps.SetSelected(int32(i), true)
				}
			}
			m.persistSequence()
		}
	}
	m.editingStep = idx
	m.ListSteps.SetItemIndex(idx)
	m.writeStepFields(m.seq[idx])
}

func (m *TForm1) readStepFields() seqStep {
	st := defaultSeqStep()
	switch m.ComboAct.ItemIndex() {
	case actHoldIndex:
		st.Action = actHold
	case actDragIndex:
		st.Action = actDrag
	case actWheelIndex:
		st.Action = actWheel
	case actKeyIndex:
		st.Action = actKey
	case actMoveIndex:
		st.Action = actMove
	default:
		st.Action = actClick
	}
	if st.Action == actKey {
		st.Key = strings.TrimSpace(m.ComboKey.Text())
	}
	switch m.ComboBtn.ItemIndex() {
	case 1:
		st.Button = "middle"
	case 2:
		st.Button = "right"
	default:
		st.Button = "left"
	}
	st.X = parseEditCoord(m.EditX)
	st.Y = parseEditCoord(m.EditY)
	st.X2 = parseEditCoord(m.EditX2)
	st.Y2 = parseEditCoord(m.EditY2)
	st.Param = parseEditInt(m.EditParam, 0)
	st.DelayMs = parseEditInt(m.EditGap, 50)
	st.Repeat = parseEditInt(m.EditRepeat, 1)
	if st.Action == actKey {
		// 键盘步骤不带坐标和鼠标按键
		st.X, st.Y, st.X2, st.Y2 = -1, -1, -1, -1
		st.Button = "left"
	}
	if st.Action == actMove {
		// 走到坐标：Param 是到达误差（0=必须精确到目标格）；EditRepeat 这一格当「超时秒」用
		st.Param = parseEditInt(m.EditParam, 0)
		st.DelayMs = parseEditInt(m.EditGap, 200)
		st.MoveTimeoutSec = parseEditInt(m.EditRepeat, 60)
		st.Verify = false
	} else {
		st.Verify = m.CheckVerify.Checked()
		st.VerifyRetry = parseEditInt(m.EditVerifyRetry, 1)
	}
	st.VerifyX, st.VerifyY, st.VerifyW, st.VerifyH = m.verifyBufX, m.verifyBufY, m.verifyBufW, m.verifyBufH
	return st.normalized()
}

// selectedSteps 列表里选中的行（升序）；一个没选时退回最后点选的那行
func (m *TForm1) selectedSteps() []int {
	var out []int
	if m.ListSteps == nil {
		return out
	}
	n := int(m.ListSteps.Count())
	for i := 0; i < n && i < len(m.seq); i++ {
		if m.ListSteps.Selected(int32(i)) {
			out = append(out, i)
		}
	}
	if len(out) == 0 && m.editingStep >= 0 && int(m.editingStep) < len(m.seq) &&
		m.ListSteps.ItemIndex() == m.editingStep {
		// 列表当前项还停在编辑行上（没被点空白清掉）时，按单行处理
		out = append(out, int(m.editingStep))
	}
	return out
}

func (m *TForm1) addStep() {
	// 新增只以当前编辑区内容创建一条新步骤，不回写选中的历史行——
	// 拿旧行当模板改字段时，历史步骤不会被改动
	st := m.readStepFields()
	if st.Action == actDrag && (!st.hasPos() || !st.hasEnd()) {
		m.setSeqTip("拖拽步骤需要起点和终点坐标（可点“取起点/取终点”）", true)
		return
	}
	if st.Action == actMove && !st.hasPos() {
		m.setSeqTip("自动走到坐标需要目标 X/Y（0–32767，可先绑定窗口并校准移动）", true)
		return
	}
	if st.Action != actMove && m.CheckVerify.Checked() && (m.verifyBufW < 4 || m.verifyBufH < 4) {
		m.setSeqTip("勾选了生效校验但还没框选校验区：点「框选校验区」圈出会变化的区域", true)
		return
	}
	if st.Action == actKey && !keyComboValid(st.Key) {
		m.setSeqTip("按键写法无法识别，可填 A、F5、Ctrl+C、Num+ 这类名称", true)
		return
	}
	// 插入到“最后一个选中行”的后面；没有选中就追加到末尾
	after := -1
	if m.editingStep >= 0 && int(m.editingStep) < len(m.seq) {
		after = int(m.editingStep)
	}
	at := 0
	m.seq, at = insertStepAfter(m.seq, st, after)
	m.editingStep = int32(at)
	m.reloadStepList()
	m.persistSequence()
	if at == len(m.seq)-1 {
		m.setSeqTip("已添加步骤（列表末尾）", false)
	} else {
		m.setSeqTip(fmt.Sprintf("已在第 %d 步之后插入新步骤", at), false)
	}
}

func (m *TForm1) applyStep() {
	if m.editingStep < 0 || m.editingStep >= int32(len(m.seq)) {
		m.setSeqTip("请先在列表里选一行", true)
		return
	}
	if _, ok, why := m.commitCurrentStepFields(); !ok {
		m.setSeqTip(why, true)
		return
	}
	stepNo := m.editingStep + 1
	m.reloadStepList()
	m.persistSequence()
	m.setSeqTip(fmt.Sprintf("第 %d 步已更新", stepNo), false)
}

func (m *TForm1) deleteStep() {
	idx := m.selectedSteps()
	if len(idx) == 0 {
		m.setSeqTip("请先在列表里选一行（Ctrl/Shift 可多选）", true)
		return
	}
	deletingCurrent := false
	for _, k := range idx {
		if int32(k) == m.editingStep {
			deletingCurrent = true
			break
		}
	}
	if !deletingCurrent {
		if _, ok, why := m.commitCurrentStepFields(); !ok {
			m.setSeqTip(why, true)
			return
		}
	}
	if len(idx) > 1 {
		if !confirmAction("删除步骤", fmt.Sprintf("确定删除选中的 %d 个步骤？", len(idx))) {
			return
		}
	}
	minIdx := idx[0]
	m.seq = deleteStepsAt(m.seq, idx)
	next := minIdx - 1
	if next < 0 {
		next = 0
	}
	if next >= len(m.seq) {
		next = len(m.seq) - 1
	}
	if len(m.seq) == 0 {
		next = -1
	}
	m.editingStep = int32(next)
	m.reloadStepList()
	m.persistSequence()
	m.setSeqTip(fmt.Sprintf("已删除 %d 步", len(idx)), false)
	slogf("删除步骤：共 %d 步（剩余 %d 步）", len(idx), len(m.seq))
}

func (m *TForm1) moveStep(delta int) {
	if delta != -1 && delta != 1 {
		return
	}
	idx := m.selectedSteps()
	if len(idx) == 0 {
		m.setSeqTip("请先在列表里选一行", true)
		return
	}
	if _, ok, why := m.commitCurrentStepFields(); !ok {
		m.setSeqTip(why, true)
		return
	}
	newSeq, sel, anchor, moved := moveBlock(m.seq, idx, int(m.editingStep), delta)
	if !moved {
		return
	}
	m.seq = newSeq
	m.editingStep = int32(anchor)
	m.reloadStepList()
	// reload 会重置选中，把多选状态按移动后的位置恢复
	for i := 0; i < len(m.seq) && i < len(sel); i++ {
		if sel[i] {
			m.ListSteps.SetSelected(int32(i), true)
		}
	}
	m.persistSequence()
}

// clearSteps 清空全部步骤（二次确认）
func (m *TForm1) clearSteps() {
	if len(m.seq) == 0 {
		m.setSeqTip("步骤列表已经是空的", false)
		return
	}
	total := len(m.seq)
	if !confirmAction("清空步骤", fmt.Sprintf("确定清空全部 %d 个步骤吗？此操作不可撤销。", total)) {
		return
	}
	m.seq = nil
	m.editingStep = -1
	m.reloadStepList()
	m.persistSequence()
	m.setSeqTip("已清空全部步骤", false)
	slogf("清空步骤：共删除 %d 步", total)
}

// readSeqConfigFromUI 把界面上的运行控制与步骤表合成一份配置
func (m *TForm1) readSeqConfigFromUI() seqConfig {
	cfg := seqConfig{Steps: append([]seqStep{}, m.seq...)}
	switch m.ComboLoop.ItemIndex() {
	case 1:
		cfg.LoopMode = loopCount
	case 2:
		cfg.LoopMode = loopForever
	default:
		cfg.LoopMode = loopOnce
	}
	cfg.LoopCount = parseEditInt(m.EditLoopCnt, 1)
	cfg.MaxDurationSec = parseEditInt(m.EditMaxDur, 0)
	cfg.MaxClicks = parseEditInt(m.EditMaxClick, 0)
	cfg.StartDelayMs = parseEditInt(m.EditDelay, 0) * 1000
	cfg.LoopGapSec = parseEditInt(m.EditLoopGap, 0)
	return cfg.normalized()
}

func (m *TForm1) persistSequence() {
	if m.loadingConfig {
		return
	}
	// 立即把当前编辑区写回步骤表：改完参数/按键后直接关窗口或切模式也不丢改动
	// （无效修改保持旧值，切换/运行等关键入口仍会显式拦截提示）
	_, _, _ = m.commitCurrentStepFields()
	cfg := m.readSeqConfigFromUI()
	m.seqCfg = cfg
	seq := cfg
	m.cfg.update(func(c *appConfig) { c.Sequence = seq })
}

// ---------- 录制 ----------

// onHotkeyPress 启停热键：录制中先停录制，倒计时中则取消，其余交给运行开关
func (m *TForm1) onHotkeyPress() {
	if ocrOverlayHotkeySuppressed() {
		recLog("hotkey suppressed during OCR region pick")
		return
	}
	if m.recording {
		m.stopRecord()
		return
	}
	if m.recTimer.Enabled() {
		m.cancelRecordStart()
		return
	}
	m.toggle()
}

// onRecordHotkey 录制热键：随时开始 / 停止录制，不在脚本模式时自动切过去
func (m *TForm1) onRecordHotkey() {
	if ocrOverlayHotkeySuppressed() {
		recLog("record hotkey suppressed during OCR region pick")
		return
	}
	if m.recording {
		m.stopRecord()
		return
	}
	if m.recTimer.Enabled() {
		m.cancelRecordStart()
		return
	}
	if !m.isScriptMode() {
		m.setMode(modeScript)
	}
	m.toggleRecord()
}

func (m *TForm1) cancelRecordStart() {
	m.recTimer.SetEnabled(false)
	m.BtnRecord.SetCaption("● 录制")
	m.refreshSeqHint(m.run.state(), m.run.clicks())
}

func (m *TForm1) showNotice(text string) {
	m.hintHoldTill = time.Now().Add(3 * time.Second)
	m.showHint(text, false)
}

// toggleRecord 点「录制」：开始 3 秒倒计时，或再点一次停止
func (m *TForm1) toggleRecord() {
	if m.recording {
		m.stopRecord()
		return
	}
	if m.recTimer.Enabled() {
		m.cancelRecordStart()
		return
	}
	m.cancelCalib()
	m.abortGlyphLearning()
	m.engine.stop()
	m.run.stop()
	m.run.clearResult()
	m.recLeft = 3
	m.BtnRecord.SetCaption(fmt.Sprintf("%d 秒后录制", m.recLeft))
	m.showHint(fmt.Sprintf("3 秒后开始录制：切到要操作的界面，鼠标和键盘都会被记录，按 %s 停止", m.recordHotkeyName), false)
	m.recTimer.SetEnabled(true)
}

func (m *TForm1) onRecTick() {
	m.recLeft--
	if m.recLeft > 0 {
		m.BtnRecord.SetCaption(fmt.Sprintf("%d 秒后录制", m.recLeft))
		return
	}
	m.recTimer.SetEnabled(false)
	m.rec.reset()
	// 启停 / 录制热键本身不录进步骤，否则每次停止都会多出一条按键
	m.rec.setSkipKeys(m.hotkeyVK, m.recordHotkeyVK)
	installRecorder(&m.rec)
	if !startMouseHook() || !startKeyboardHook() {
		uninstallRecorder()
		stopMouseHook()
		stopKeyboardHook()
		m.BtnRecord.SetCaption("● 录制")
		m.showHint("无法安装鼠标 / 键盘钩子，录制未开始", true)
		recLog("record start failed: hook not installed")
		return
	}
	recLog("record start: countdown done, mouse+keyboard hook ready")
	m.recording = true
	m.recHide = m.CheckRecordHide.Checked()
	slogf("录制开始：鼠标+键盘钩子已就绪（隐藏窗口=%v）", m.recHide)
	m.BtnRecord.SetCaption("■ 停止")
	m.SetCaption("● 录制中 — 鼠标连点器（鼠标+键盘）")
	if m.recHide {
		m.SetWindowState(types.WsMinimized)
	}
}

// stopRecord 停止录制并把结果追加到步骤表
func (m *TForm1) stopRecord() {
	if !m.recording {
		return
	}
	m.recording = false
	uninstallRecorder()
	stopMouseHook()
	stopKeyboardHook()
	if m.recHide {
		m.SetWindowState(types.WsNormal)
	}
	m.recHide = false
	m.SetCaption("鼠标连点器")
	m.BtnRecord.SetCaption("● 录制")
	// 点「停止」这一下也算一次点击，落在本窗口内就丢掉
	hwnd := uintptr(m.Handle())
	m.rec.dropLastClickInside(func(x, y int32) bool { return windowContains(hwnd, x, y) })
	steps := m.rec.steps()
	recLog("record stop: steps=%d", len(steps))
	if len(steps) == 0 {
		slogf("录制结束：没有录到任何操作")
		m.showHint("没有录到鼠标或键盘操作", true)
		return
	}
	room := maxSeqSteps - len(m.seq)
	if room <= 0 {
		slogf("录制结束：步骤已满（最多 %d 步），本次未插入", maxSeqSteps)
		m.showHint(fmt.Sprintf("步骤已满（最多 %d 步），本次录制未插入", maxSeqSteps), true)
		return
	}
	if len(steps) > room {
		steps = steps[:room]
	}
	slogf("录制结束：新增 %d 步（现有 %d 步）", len(steps), len(m.seq)+len(steps))
	// 插入录制结果前先保住当前行的修改（无效就提示，但不影响录制结果插入）
	_, commitOK, commitWhy := m.commitCurrentStepFields()
	m.seq = append(m.seq, steps...)
	m.editingStep = int32(len(m.seq) - 1)
	m.reloadStepList()
	m.persistSequence()
	if !commitOK {
		m.showHint(fmt.Sprintf("已录制 %d 步并插入；当前行修改无效未保存：%s", len(steps), commitWhy), true)
		return
	}
	m.showNotice(fmt.Sprintf("已录制 %d 步，已插入步骤表", len(steps)))
}

// ---------- 取点 ----------

func (m *TForm1) pickCursor(target int) {
	m.pickTarget = target
	m.pickLeft = 3
	m.setSeqTip("3 秒后取点，请把鼠标移到目标位置…", false)
	m.pickTimer.SetEnabled(true)
}

func (m *TForm1) onPickTick() {
	if m.pickLeft > 1 {
		m.pickLeft--
		m.setSeqTip(fmt.Sprintf("%d 秒后取点…", m.pickLeft), false)
		return
	}
	m.pickTimer.SetEnabled(false)
	pos := lcl.Mouse.CursorPos()
	if m.pickTarget == 0 {
		m.EditX.SetText(strconv.Itoa(int(pos.X)))
		m.EditY.SetText(strconv.Itoa(int(pos.Y)))
		m.setSeqTip(fmt.Sprintf("起点已取：(%d,%d)", pos.X, pos.Y), false)
		return
	}
	m.EditX2.SetText(strconv.Itoa(int(pos.X)))
	m.EditY2.SetText(strconv.Itoa(int(pos.Y)))
	m.setSeqTip(fmt.Sprintf("终点已取：(%d,%d)", pos.X, pos.Y), false)
}

// ---------- 小工具 ----------

func coordText(v int32) string {
	if v < 0 {
		return ""
	}
	return strconv.Itoa(int(v))
}

func parseEditInt(ed lcl.IEdit, def int) int {
	if ed == nil {
		return def
	}
	s := strings.TrimSpace(ed.Text())
	if s == "" {
		return def
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return def
	}
	return n
}

func parseEditCoord(ed lcl.IEdit) int32 {
	if ed == nil {
		return -1
	}
	s := strings.TrimSpace(ed.Text())
	if s == "" {
		return -1
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return -1
	}
	if n < -1 {
		return -1
	}
	if n > 32767 {
		return 32767
	}
	return int32(n)
}
