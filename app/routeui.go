package app

import (
	"fmt"

	"github.com/energye/lcl/lcl"
	"github.com/energye/lcl/types/colors"
)

// routeNames 输入方式下拉的显示文本，索引与 routeReal / routeMessage 对应
var routeNames = []string{"真实输入", "窗口消息"}

// initRouteCommonUI 常规模式（连点 / 双击）的输入方式选择行
func (m *TForm1) initRouteCommonUI() {
	m.LabelRoute = m.seqLabel(m, "输入方式", 218, 244, 52)
	m.LabelRoute.Font().SetColor(colors.RGBToColor(70, 74, 80))
	m.ComboBoxRoute = m.seqCombo(m, routeNames, 0, 274, 240, 110, func(lcl.IObject) { m.onRouteChanged(0) })
	m.ComboBoxRoute.SetHint("对所有动作生效：连点/双击、脚本里的点击/长按/拖拽/滚轮/按键/自动走到坐标")
	m.ComboBoxRoute.SetShowHint(true)
}

// initRouteSeqUI 脚本面板里单独一行输入方式（通用开关：作用于所有动作）
func (m *TForm1) initRouteSeqUI(parent lcl.IWinControl) {
	m.LabelRouteSeq = m.seqLabel(parent, "输入方式", seqContentLeft, 514, seqLabelWidth)
	m.ComboRouteSeq = m.seqCombo(parent, routeNames, 0, seqCtrlX, 506, 120, func(lcl.IObject) { m.onRouteChanged(1) })
	m.ComboRouteSeq.SetHint("对所有动作生效：点击/长按/拖拽/滚轮/按键/自动走到坐标")
	m.ComboRouteSeq.SetShowHint(true)
	m.BtnRouteBind = m.seqButton(parent, "绑定窗口", 216, 506, 76, 28, func(lcl.IObject) { m.bindGameWindow() })
	m.LabelRouteTip = m.seqLabel(parent, "未绑定", 298, 514, 86)
	m.LabelRouteTip.Font().SetColor(colors.RGBToColor(110, 110, 110))
	m.updateRouteTargetUI()
}

// updateRouteTargetUI 显示消息目标绑定状态；绑定按钮对所有动作通用，
// 消息模式下鼠标/键盘都会优先发给这个窗口
func (m *TForm1) updateRouteTargetUI() {
	if m.BtnRouteBind == nil || m.LabelRouteTip == nil {
		return
	}
	bound := m.vision.Process != "" || m.vision.Pid != 0
	detail := "消息模式未绑定窗口时：鼠标发给坐标处窗口，按键发给前台窗口；点「绑定窗口」为所有动作指定目标"
	if bound {
		name := m.vision.WinTitle
		if name == "" {
			if m.vision.Process != "" {
				name = m.vision.Process
			} else {
				name = fmt.Sprintf("进程 %d", m.vision.Pid)
			}
		}
		m.LabelRouteTip.SetCaption("已绑定")
		detail = "消息目标：" + name + "（点「绑定窗口」可重新绑定）"
	} else {
		m.LabelRouteTip.SetCaption("未绑定")
	}
	m.LabelRouteTip.SetHint(detail)
	m.LabelRouteTip.SetShowHint(true)
	m.BtnRouteBind.SetHint(detail)
	m.BtnRouteBind.SetShowHint(true)
}

// onRouteChanged 两个下拉共享同一个设置
func (m *TForm1) onRouteChanged(src int) {
	if m.suppressRoute || m.loadingConfig {
		return
	}
	combo := m.ComboBoxRoute
	if src == 1 {
		combo = m.ComboRouteSeq
	}
	name := inputModeReal
	if combo != nil && combo.ItemIndex() == 1 {
		name = inputModeMessage
	}
	setInputRouteByName(name)
	m.syncRouteCombos(name)
	m.cfg.update(func(c *appConfig) { c.InputMode = name })
	if name == inputModeMessage {
		m.showNotice("已切换窗口消息：点击按坐标发给目标窗口，不移动真实鼠标")
	} else {
		m.showNotice("已切换真实输入：SendInput 注入鼠标键盘")
	}
}

// syncRouteCombos 把两个下拉同步到指定输入方式
func (m *TForm1) syncRouteCombos(name string) {
	idx := int32(0)
	if name == inputModeMessage {
		idx = 1
	}
	m.suppressRoute = true
	if m.ComboBoxRoute != nil {
		m.ComboBoxRoute.SetItemIndex(idx)
	}
	if m.ComboRouteSeq != nil {
		m.ComboRouteSeq.SetItemIndex(idx)
	}
	m.suppressRoute = false
}
