package app

import (
	"os"
	"strings"

	"github.com/energye/lcl/api"
	"github.com/energye/lcl/lcl"
	"github.com/energye/lcl/types"
	"github.com/energye/lcl/types/colors"
)

// 执行日志面板：嵌在主窗右侧，打开时窗口加宽，整列显示日志
const (
	logPanelWidth    = 460
	logPanelMaxLines = 1200 // 面板最多保留的行数，超出裁剪最旧行，防止长跑卡顿
)

// initLogPanel 创建隐藏的右侧日志面板（首次打开时再显示）
func (m *TForm1) initLogPanel() {
	p := lcl.NewPanel(m)
	p.SetBevelOuter(types.BvNone)
	p.SetCaption("")
	p.SetColor(colors.RGBToColor(248, 249, 251))
	p.SetLeft(seqFormWidth)
	p.SetTop(0)
	p.SetWidth(logPanelWidth)
	p.SetHeight(m.ClientHeight())
	p.SetParent(m)
	p.SetVisible(false)
	m.LogPanel = p

	title := m.seqLabel(p, "执行日志（实时）", 16, 12, 200)
	title.Font().SetStyle(types.NewSet(types.FsBold))
	title.Font().SetColor(colors.RGBToColor(40, 70, 120))

	m.BtnLogClose = m.seqButton(p, "关闭", logPanelWidth-16-72, 8, 72, 26, func(lcl.IObject) { m.closeLogPanel() })
	m.BtnLogClose.SetHint("收起右侧日志面板")
	m.BtnLogClose.SetShowHint(true)

	memo := lcl.NewMemo(m)
	memo.SetParent(p)
	memo.SetLeft(12)
	memo.SetTop(40)
	memo.SetWidth(logPanelWidth - 24)
	memo.SetHeight(m.ClientHeight() - 92)
	memo.SetScrollBars(types.SsAutoBoth)
	memo.SetReadOnly(true)
	memo.SetWordWrap(false)
	memo.Font().SetName("Consolas")
	memo.Font().SetSize(9)
	memo.SetColor(colors.RGBToColor(255, 255, 255))
	m.logMemo = memo

	m.BtnLogClear = m.seqButton(p, "清空", 12, 0, 72, 28, func(lcl.IObject) {
		clearScriptLog()
		m.logSeenTotal = 0
		m.resetLogShown()
	})
	m.BtnLogRefresh = m.seqButton(p, "刷新", 92, 0, 72, 28, func(lcl.IObject) { m.refreshLogView() })
	m.BtnLogOpen = m.seqButton(p, "打开日志文件", 172, 0, 120, 28, func(lcl.IObject) {
		path := runLogFilePath()
		if _, err := os.Stat(path); err != nil {
			m.showHint("还没有日志文件（运行一次脚本后自动生成）", true)
			return
		}
		api.SysOpen(path)
	})
	m.syncLogPanel()
}

// syncLogPanel 跟随主窗高度调整日志面板与底部按钮（模式/动作切换时窗口高度会变）
func (m *TForm1) syncLogPanel() {
	if m.LogPanel == nil || !m.logOpen {
		return
	}
	h := m.ClientHeight()
	m.LogPanel.SetHeight(h)
	memH := h - 40 - 52
	if memH < 80 {
		memH = 80
	}
	m.logMemo.SetHeight(memH)
	btnTop := h - 44
	m.BtnLogClear.SetTop(btnTop)
	m.BtnLogRefresh.SetTop(btnTop)
	m.BtnLogOpen.SetTop(btnTop)
}

// toggleLogPanel 「执行日志」按钮：打开 / 关闭右侧日志面板
func (m *TForm1) toggleLogPanel() {
	if m.LogPanel == nil {
		return
	}
	if m.logOpen {
		m.closeLogPanel()
		return
	}
	m.openLogPanel()
}

func (m *TForm1) openLogPanel() {
	if m.LogPanel == nil || m.logOpen {
		return
	}
	m.logOpen = true
	m.LogPanel.SetVisible(true)
	m.SetWidth(seqFormWidth + logPanelWidth)
	m.syncLogPanel()
	m.BtnShowLog.SetCaption("关闭日志")
	// 打开时把已有日志补齐；哨兵置 0 让 refreshLogView 整体重放一遍
	m.logSeenTotal = 0
	m.resetLogShown()
	m.refreshLogView()
	slogf("执行日志面板已打开")
}

func (m *TForm1) closeLogPanel() {
	if m.LogPanel == nil || !m.logOpen {
		return
	}
	m.logOpen = false
	m.LogPanel.SetVisible(false)
	m.SetWidth(seqFormWidth)
	m.BtnShowLog.SetCaption("执行日志")
}

// resetLogShown 清空面板文本并复位增量定位状态
func (m *TForm1) resetLogShown() {
	if m.logMemo != nil {
		m.logMemo.SetText("")
	}
	m.logShownLen = 0
	m.logLineLens = m.logLineLens[:0]
}

// refreshLogView 把内存里新增的日志行追加到右侧面板并滚到最新。
// 用累计行数（total）做增量：环形缓冲裁剪到 3000 行后仍能继续追读新日志；
// 面板自身限制 1200 行，超出删除最旧行，长跑不卡顿。
func (m *TForm1) refreshLogView() {
	if m.logMemo == nil || !m.logOpen {
		return
	}
	lines, total := runLogSnapshotWithTotal()
	if total < m.logSeenTotal {
		// 日志被清空：整体重来
		m.logSeenTotal = 0
		m.resetLogShown()
	}
	if total == m.logSeenTotal {
		return
	}
	newCount := int(total - m.logSeenTotal)
	if newCount > len(lines) {
		newCount = len(lines) // 落后太多时只补当前缓冲里的部分
	}
	start := len(lines) - newCount
	m.logSeenTotal = total
	if newCount <= 0 {
		return
	}
	var b strings.Builder
	for _, ln := range lines[start:] {
		b.WriteString(ln)
		b.WriteString("\r\n")
		m.logLineLens = append(m.logLineLens, len(ln)+2)
		m.logShownLen += int32(len(ln) + 2)
	}
	m.logMemo.Lines().AddText(b.String())
	if extra := len(m.logLineLens) - logPanelMaxLines; extra > 0 {
		for i := 0; i < extra; i++ {
			m.logShownLen -= int32(m.logLineLens[i])
		}
		m.logLineLens = append(m.logLineLens[:0], m.logLineLens[extra:]...)
		for i := 0; i < extra; i++ {
			m.logMemo.Lines().Delete(0)
		}
	}
	if m.logShownLen < 0 {
		m.logShownLen = 0
	}
	m.logMemo.SetSelStart(m.logShownLen)
	if sb := m.logMemo.VertScrollBar(); sb != nil {
		sb.SetPosition(sb.Range())
	}
}
