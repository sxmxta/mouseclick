package app

import (
	"encoding/binary"
	"fmt"
	"hash/fnv"
	"strconv"
	"time"

	"github.com/energye/lcl/lcl"
	"github.com/energye/lcl/types"
	"github.com/energye/lcl/types/colors"
)

// 字形学习增强：
// A. 框选后弹出置顶小输入条，直接输入当前坐标回车保存，不用切回主窗；
// B. 学过一次后自动“连续采字”：走动让坐标变化，遇到没学过的字形就弹小条，
//
//	补输 1~2 次即可学齐 0–9，不用反复框选。
const (
	harvestInterval = 300 * time.Millisecond
	harvestTimeout  = 60 * time.Second
	harvestMaxErrs  = 10
)

// ensureGlyphPrompt 懒创建置顶小输入条
func (m *TForm1) ensureGlyphPrompt() {
	if m.GlyphPrompt != nil {
		return
	}
	f := lcl.NewForm(m)
	f.SetCaption("字形学习")
	f.SetFormStyle(types.FsStayOnTop)
	f.SetBorderStyleToFormBorderStyle(types.BsToolWindow)
	f.SetShowInTaskBar(types.StNever)
	f.SetWidth(372)
	f.SetHeight(140)
	f.SetPosition(types.PoDesigned)

	m.GlyphPromptLabel = lcl.NewLabel(m)
	m.GlyphPromptLabel.SetParent(f)
	m.GlyphPromptLabel.SetAutoSize(false)
	m.GlyphPromptLabel.SetLeft(12)
	m.GlyphPromptLabel.SetTop(10)
	m.GlyphPromptLabel.SetWidth(348)
	m.GlyphPromptLabel.SetHeight(38)
	m.GlyphPromptLabel.SetWordWrap(true)
	m.GlyphPromptLabel.Font().SetColor(colors.RGBToColor(60, 64, 70))

	m.GlyphPromptEdit = lcl.NewEdit(m)
	m.GlyphPromptEdit.SetParent(f)
	m.GlyphPromptEdit.SetLeft(12)
	m.GlyphPromptEdit.SetTop(52)
	m.GlyphPromptEdit.SetWidth(348)
	m.GlyphPromptEdit.SetHeight(26)
	m.GlyphPromptEdit.SetOnKeyDown(func(sender lcl.IObject, key *uint16, shift types.TShiftState) {
		if *key == 0x0D { // Enter 直接保存
			*key = 0
			m.onGlyphPromptSave()
		}
	})

	save := lcl.NewButton(m)
	save.SetParent(f)
	save.SetCaption("保存（回车）")
	save.SetLeft(12)
	save.SetTop(94)
	save.SetWidth(170)
	save.SetHeight(28)
	save.SetOnClick(func(lcl.IObject) { m.onGlyphPromptSave() })

	cancel := lcl.NewButton(m)
	cancel.SetParent(f)
	cancel.SetCaption("取消（结束学习）")
	cancel.SetLeft(196)
	cancel.SetTop(94)
	cancel.SetWidth(164)
	cancel.SetHeight(28)
	cancel.SetOnClick(func(lcl.IObject) { m.onGlyphPromptCancel() })

	f.SetOnClose(func(sender lcl.IObject, action *types.TCloseAction) {
		*action = types.CaHide
		m.onGlyphPromptCancel()
	})
	m.GlyphPrompt = f
}

// openGlyphPrompt 在目标位置附近弹出置顶输入条并聚焦输入框
func (m *TForm1) openGlyphPrompt(msg string, nearX, nearY int32) {
	m.ensureGlyphPrompt()
	m.GlyphPromptLabel.Font().SetColor(colors.RGBToColor(60, 64, 70))
	m.GlyphPromptLabel.SetCaption(msg)
	m.GlyphPromptEdit.SetText("")
	x := nearX - 186
	if x < 8 {
		x = 8
	}
	y := nearY + 24
	if y < 8 {
		y = 8
	}
	m.GlyphPrompt.SetLeft(x)
	m.GlyphPrompt.SetTop(y)
	m.GlyphPrompt.Show()
	m.GlyphPrompt.BringToFront()
	m.GlyphPromptEdit.SetFocus()
	m.GlyphPromptEdit.SetSelStart(0)
}

func (m *TForm1) hideGlyphPrompt() {
	if m.GlyphPrompt != nil {
		m.GlyphPrompt.Hide()
	}
}

func (m *TForm1) promptVisible() bool {
	return m.GlyphPrompt != nil && m.GlyphPrompt.Visible()
}

// onGlyphPromptSave 小输入条保存：配对字形模板，成功后继续采字/收尾
func (m *TForm1) onGlyphPromptSave() {
	txt := ""
	if m.GlyphPromptEdit != nil {
		txt = m.GlyphPromptEdit.Text()
	}
	ok, errMsg, missing := m.learnGlyphsWithText(txt)
	if !ok {
		if m.GlyphPromptLabel != nil {
			m.GlyphPromptLabel.Font().SetColor(colors.RGBToColor(200, 60, 60))
			m.GlyphPromptLabel.SetCaption(errMsg)
		}
		return
	}
	m.hideGlyphPrompt()
	if missing == "" {
		m.stopGlyphHarvest("")
		m.showNotice("字形已学齐（0–9），识别区可以用了")
		return
	}
	m.startGlyphHarvestIfNeeded()
	m.hintHoldTill = time.Now().Add(1500 * time.Millisecond)
	m.showHint("已保存，继续采字：还缺数字 "+missing+"，走两步让坐标变化", false)
}

// onGlyphPromptCancel 取消/关闭输入条：采字中则停止采字；否则丢弃这次切出的字形
func (m *TForm1) onGlyphPromptCancel() {
	m.hideGlyphPrompt()
	if m.harvestActive {
		m.stopGlyphHarvest("已停止连续采字")
		return
	}
	m.glyphPending = nil
	m.showHint("已取消：字形未保存，可再点「框选坐标位置」重新学习", false)
}

// learnGlyphsWithText 把切好的字形和输入坐标逐字符配对并保存；返回剩余缺失数字
func (m *TForm1) learnGlyphsWithText(txt string) (ok bool, errMsg string, missing string) {
	if len(m.glyphPending) == 0 {
		return false, "还没有切出字形：先点「框选坐标位置」", ""
	}
	txt = normalizeGlyphInput(txt)
	runes := []rune(txt)
	if len(runes) != len(m.glyphPending) {
		return false, fmt.Sprintf("字形数 %d 和输入的字符数 %d 不一致：请按游戏实际显示完整输入（如 123:456，不含空格）", len(m.glyphPending), len(runes)), ""
	}
	glyphs := m.vision.Glyphs
	if glyphs == nil {
		glyphs = map[string]glyphTpl{}
	}
	for i, seg := range m.glyphPending {
		glyphs[string(runes[i])] = glyphTpl{W: seg.W, H: seg.H, Bits: seg.Bits}
	}
	m.vision.Glyphs = glyphs
	m.glyphPending = nil
	m.persistVision()
	missing = m.vision.missingDigits()
	logMissing := missing
	if logMissing == "" {
		logMissing = "无"
	}
	slogf("学习字形：保存 %d 个字符，缺数字=%s", len(runes), logMissing)
	return true, "", missing
}

// ---------- 连续采字 ----------

// startGlyphHarvestIfNeeded 打过底（至少有一个模板）且还有缺的数字时，进入连续采字
func (m *TForm1) startGlyphHarvestIfNeeded() {
	if m.harvestActive {
		return
	}
	if m.vision.missingDigits() == "" {
		return
	}
	if !m.vision.regionReady() || len(m.vision.Glyphs) == 0 {
		return
	}
	if m.harvestTimer == nil {
		m.harvestTimer = lcl.NewTimer(m)
		m.harvestTimer.SetInterval(uint32(harvestInterval / time.Millisecond))
		m.harvestTimer.SetOnTimer(func(lcl.IObject) { m.onHarvestTick() })
	}
	m.harvestActive = true
	m.harvestDeadline = time.Now().Add(harvestTimeout)
	m.harvestSig = ""
	m.harvestStable = 0
	m.harvestErrs = 0
	m.harvestTimer.SetEnabled(true)
	slogf("连续采字：开始（缺数字 %s，60 秒自动结束）", m.vision.missingDigits())
}

func (m *TForm1) stopGlyphHarvest(note string) {
	if m.harvestTimer != nil {
		m.harvestTimer.SetEnabled(false)
	}
	if !m.harvestActive {
		return
	}
	m.harvestActive = false
	m.harvestSig = ""
	m.harvestStable = 0
	if note != "" {
		slogf("连续采字：停止（%s）", note)
		m.showHint(note, false)
	}
}

// abortGlyphLearning 切换模式/开始录制/重新配置等场景统一收尾
func (m *TForm1) abortGlyphLearning() {
	m.stopGlyphHarvest("")
	m.hideGlyphPrompt()
}

// onHarvestTick 连续采字：发现稳定出现的“没学过的字形”，弹小条让用户补输一次
func (m *TForm1) onHarvestTick() {
	if !m.harvestActive {
		if m.harvestTimer != nil {
			m.harvestTimer.SetEnabled(false)
		}
		return
	}
	if m.promptVisible() {
		return // 等用户输入
	}
	if m.run.state() != stateStopped || m.recording {
		m.stopGlyphHarvest("")
		return
	}
	if time.Now().After(m.harvestDeadline) {
		miss := m.vision.missingDigits()
		if miss == "" {
			m.stopGlyphHarvest("")
			m.showNotice("字形已学齐（0–9）")
		} else {
			m.stopGlyphHarvest("采字结束：60 秒到，仍缺数字 " + miss + "；可走动后再框选补学")
		}
		return
	}
	if m.vision.missingDigits() == "" {
		m.stopGlyphHarvest("")
		m.showNotice("字形已学齐（0–9），识别区可以用了")
		return
	}
	hwnd, err := findProcessWindow(m.vision.Process, m.vision.Pid)
	if err != nil {
		m.harvestErrs++
		if m.harvestErrs >= harvestMaxErrs {
			m.stopGlyphHarvest("采字停止：" + err.Error())
		}
		return
	}
	img, err := captureClientRegion(hwnd, m.vision.RegionX, m.vision.RegionY, m.vision.RegionW, m.vision.RegionH)
	if err != nil {
		m.harvestErrs++
		if m.harvestErrs >= harvestMaxErrs {
			m.stopGlyphHarvest("采字停止：" + err.Error())
		}
		return
	}
	m.harvestErrs = 0
	fg, w, h := binarizeRegion(img)
	segs := splitGlyphs(fg, w, h)
	if len(segs) == 0 {
		m.harvestSig, m.harvestStable = "", 0
		return
	}
	if !segmentsNeedLearning(segs, m.vision.Glyphs) {
		m.harvestSig, m.harvestStable = "", 0
		return
	}
	sig := segmentsSignature(segs)
	if sig == m.harvestSig {
		m.harvestStable++
	} else {
		m.harvestSig = sig
		m.harvestStable = 1
	}
	if m.harvestStable < 2 {
		return // 等这一帧稳定，避免拿半截数字让用户对不上
	}
	m.glyphPending = segs
	m.harvestSig, m.harvestStable = "", 0
	cx, cy := m.regionScreenCenter(hwnd)
	m.openGlyphPrompt("检测到新字形：按游戏里此刻显示的数字输入（如 123:456），回车学习", cx, cy)
}

// regionScreenCenter 坐标区中心对应的屏幕坐标（用于弹出小条的位置）
func (m *TForm1) regionScreenCenter(hwnd uintptr) (int32, int32) {
	ox, oy, ok := clientOrigin(hwnd)
	if !ok {
		return cursorPos()
	}
	return ox + m.vision.RegionX + m.vision.RegionW/2, oy + m.vision.RegionY + m.vision.RegionH/2
}

// segmentsNeedLearning 当前帧里是否有没学过（或匹配太差）的字形
func segmentsNeedLearning(segs []glyphSeg, templates map[string]glyphTpl) bool {
	if len(templates) == 0 {
		return true
	}
	for _, seg := range segs {
		best := 0.0
		for _, tpl := range templates {
			if s := scoreGlyph(seg, tpl); s > best {
				best = s
				if best >= glyphScoreMin {
					break
				}
			}
		}
		if best < glyphScoreMin {
			return true
		}
	}
	return false
}

// segmentsSignature 一帧字形的形状签名（尺寸+位图哈希），用于判断帧是否稳定
func segmentsSignature(segs []glyphSeg) string {
	h := fnv.New64a()
	var buf [8]byte
	for _, s := range segs {
		binary.LittleEndian.PutUint32(buf[:4], uint32(s.W))
		binary.LittleEndian.PutUint32(buf[4:], uint32(s.H))
		_, _ = h.Write(buf[:])
		_, _ = h.Write(s.Bits)
	}
	return strconv.Itoa(len(segs)) + "-" + fmt.Sprintf("%x", h.Sum64())
}

// harvestStatusText 采字中的状态文字（主窗底部显示）
func (m *TForm1) harvestStatusText() string {
	miss := m.vision.missingDigits()
	if miss == "" {
		miss = "无"
	}
	return "连续采字中：走动让坐标变化，还缺数字 " + miss + "（60 秒自动结束）"
}
