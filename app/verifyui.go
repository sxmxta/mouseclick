package app

import (
	"fmt"

	"github.com/energye/lcl/lcl"
	"github.com/energye/lcl/types"
	"github.com/energye/lcl/types/colors"
)

// 每步「生效校验」控件：勾选 + 框选校验区 + 失败重试次数
func (m *TForm1) initVerifyUI(parent lcl.IWinControl) {
	m.CheckVerify = lcl.NewCheckBox(m)
	m.CheckVerify.SetCaption("生效校验")
	m.CheckVerify.SetLeft(16)
	m.CheckVerify.SetTop(350)
	m.CheckVerify.SetWidth(84)
	m.CheckVerify.SetHeight(22)
	m.CheckVerify.SetParent(parent)
	m.CheckVerify.SetOnClick(func(lcl.IObject) {
		if m.CheckVerify.Checked() && m.verifyBufW < 4 {
			m.showHint("已勾选校验：点「框选校验区」圈出动作后会变化的区域", false)
		}
	})

	m.BtnVerifyPick = m.seqButton(parent, "框选校验区", 104, 348, 104, 28, func(lcl.IObject) { m.startVerifyPickFlow() })
	m.LabelVerifyRetry = m.seqLabel(parent, "重试", 216, 356, 36)
	m.LabelVerifyRetry.SetAlignment(types.TaRightJustify)
	m.EditVerifyRetry = m.seqEdit(parent, "1", 254, 348, 40)
	m.LabelVerifyInfo = m.seqLabel(parent, "未框选", 300, 356, 84)
	m.LabelVerifyInfo.Font().SetColor(colors.RGBToColor(110, 110, 110))
	for _, c := range []lcl.IControl{m.CheckVerify, m.BtnVerifyPick, m.LabelVerifyRetry, m.EditVerifyRetry, m.LabelVerifyInfo} {
		c.SetVisible(false)
	}
}

// updateVerifyUI 「走到坐标」用自带的坐标闭环，不需要画面校验行
func (m *TForm1) updateVerifyUI(isMove bool) {
	if m.CheckVerify == nil {
		return
	}
	show := !isMove
	m.CheckVerify.SetVisible(show)
	m.BtnVerifyPick.SetVisible(show)
	m.LabelVerifyRetry.SetVisible(show)
	m.EditVerifyRetry.SetVisible(show)
	m.LabelVerifyInfo.SetVisible(show)
}

func (m *TForm1) updateVerifyInfo() {
	if m.LabelVerifyInfo == nil {
		return
	}
	if m.verifyBufW >= 4 && m.verifyBufH >= 4 {
		m.LabelVerifyInfo.SetCaption(fmt.Sprintf("已设 %d×%d", m.verifyBufW, m.verifyBufH))
		m.LabelVerifyInfo.SetHint(fmt.Sprintf("校验区屏幕坐标 (%d,%d)，大小 %d×%d", m.verifyBufX, m.verifyBufY, m.verifyBufW, m.verifyBufH))
		m.LabelVerifyInfo.SetShowHint(true)
		return
	}
	m.LabelVerifyInfo.SetCaption("未框选")
	m.LabelVerifyInfo.SetHint("")
}

// startVerifyPickFlow 用置顶遮罩框选校验区（屏幕坐标，存进当前步骤）
func (m *TForm1) startVerifyPickFlow() {
	if !m.scriptIdle("框选校验区") {
		return
	}
	var initial *ocrRegion
	if m.verifyBufW >= 4 && m.verifyBufH >= 4 {
		initial = &ocrRegion{X: m.verifyBufX, Y: m.verifyBufY, W: m.verifyBufW, H: m.verifyBufH}
	}
	region, ok := m.pickScreenRegion("校验区域框选", initial)
	if !ok {
		return
	}
	if region.W < 4 || region.H < 4 {
		m.showHint("校验框太小了，重试一次（圈住会变化的区域，例如对话框/数字）", true)
		return
	}
	m.verifyBufX, m.verifyBufY, m.verifyBufW, m.verifyBufH = region.X, region.Y, region.W, region.H
	m.CheckVerify.SetChecked(true)
	m.updateVerifyInfo()
	slogf("校验区已设置：屏幕 (%d,%d) %d×%d", region.X, region.Y, region.W, region.H)
	m.showNotice(fmt.Sprintf("校验区已设置：(%d,%d) %d×%d，动作后此区域没变化会重试", region.X, region.Y, region.W, region.H))
}
