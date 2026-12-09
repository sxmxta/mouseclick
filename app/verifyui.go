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
	m.CheckVerify.SetTop(374)
	m.CheckVerify.SetWidth(84)
	m.CheckVerify.SetHeight(22)
	m.CheckVerify.SetParent(parent)
	m.CheckVerify.SetOnClick(func(lcl.IObject) {
		if m.CheckVerify.Checked() && m.verifyBufW < 4 {
			m.showHint("已勾选校验：点「框选校验区」圈出动作后会变化的区域", false)
		}
	})

	m.BtnVerifyPick = m.seqButton(parent, "框选校验区", 104, 372, 104, 28, func(lcl.IObject) { m.startVerifyPickFlow() })
	m.LabelVerifyRetry = m.seqLabel(parent, "重试", 216, 380, 36)
	m.LabelVerifyRetry.SetAlignment(types.TaRightJustify)
	m.EditVerifyRetry = m.seqEdit(parent, "1", 254, 372, 40)
	m.LabelVerifyInfo = m.seqLabel(parent, "未框选", 300, 380, 84)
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

// startVerifyPickFlow 3 秒倒计时后拖框选校验区（屏幕坐标，存进当前步骤）
func (m *TForm1) startVerifyPickFlow() {
	if !m.scriptIdle("框选校验区") {
		return
	}
	m.abortGlyphLearning()
	m.regionPickKind = 2
	m.regionLeft = 3
	m.showHint("3 秒后框选校验区：切到目标程序，拖框圈出动作后应该会变化的区域", false)
	m.regionTimer.SetEnabled(true)
}

// completeVerifyPick 校验区直接用屏幕坐标，不依赖绑定窗口
func (m *TForm1) completeVerifyPick(info regionPickInfo) {
	minX, maxX := info.X1, info.X2
	if minX > maxX {
		minX, maxX = maxX, minX
	}
	minY, maxY := info.Y1, info.Y2
	if minY > maxY {
		minY, maxY = maxY, minY
	}
	w, h := maxX-minX, maxY-minY
	if w < 4 || h < 4 {
		m.showHint("校验框太小了，重试一次（圈住会变化的区域，例如对话框/数字）", true)
		return
	}
	m.verifyBufX, m.verifyBufY, m.verifyBufW, m.verifyBufH = minX, minY, w, h
	m.CheckVerify.SetChecked(true)
	m.updateVerifyInfo()
	slogf("校验区已设置：屏幕 (%d,%d) %d×%d", minX, minY, w, h)
	m.showNotice(fmt.Sprintf("校验区已设置：(%d,%d) %d×%d，动作后此区域没变化会重试", minX, minY, w, h))
}
