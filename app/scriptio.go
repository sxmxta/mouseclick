package app

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/energye/lcl/lcl"
)

// scriptConfigFile 脚本配置导入/导出的 JSON 结构：
// 步骤 + 运行设置 + 识图设置 + 输入方式 + 热键 + 录制时是否隐藏窗口
type scriptConfigFile struct {
	App              string       `json:"app"`
	Kind             string       `json:"kind"`
	Version          int          `json:"version"`
	ExportedAt       string       `json:"exportedAt,omitempty"`
	InputMode        string       `json:"inputMode"`
	Hotkey           string       `json:"hotkey,omitempty"`       // 启停热键
	RecordHotkey     string       `json:"recordHotkey,omitempty"` // 录制热键
	RecordHideWindow *bool        `json:"recordHideWindow,omitempty"`
	Sequence         seqConfig    `json:"sequence"`
	Vision           visionConfig `json:"vision"`
}

// findHotkeyOption 按名称精确找热键项；找不到返回 false（导入时不乱回退默认键）
func findHotkeyOption(name string) (hotkeyOption, bool) {
	name = strings.TrimSpace(name)
	for _, opt := range hotkeyOptions {
		if strings.EqualFold(name, opt.name) {
			return opt, true
		}
	}
	return hotkeyOption{}, false
}

// applyImportedHotkeys 导入配置时切换启停/录制热键：注册失败保持原键并收集提示
func (m *TForm1) applyImportedHotkeys(startName, recName string) (string, string, []string) {
	var warns []string
	newStart := m.hotkeyName
	newRec := m.recordHotkeyName

	// 先定录制热键，避免和即将启用的启停键撞车
	if opt, ok := findHotkeyOption(recName); ok {
		if strings.EqualFold(opt.name, newStart) || (strings.EqualFold(startName, opt.name) && startName != "") {
			opt = hotkeyOptions[recordHotkeyIndex(pickRecordHotkey(opt.name))]
			warns = append(warns, "录制热键与启停热键重复，已改为 "+opt.name)
		}
		if !strings.EqualFold(opt.name, m.recordHotkeyName) {
			if m.applyRecordHotkey(opt.vk, opt.mod, opt.name) {
				newRec = opt.name
			} else {
				warns = append(warns, "录制热键 "+opt.name+" 注册失败，保持原热键")
			}
		} else {
			newRec = opt.name
		}
	}
	// 再切换启停热键
	if opt, ok := findHotkeyOption(startName); ok && !strings.EqualFold(opt.name, m.hotkeyName) {
		if strings.EqualFold(opt.name, newRec) {
			warns = append(warns, "启停热键与录制热键冲突，保持原热键")
		} else if m.applyHotkey(opt.vk, opt.mod, opt.name) {
			newStart = opt.name
		} else {
			warns = append(warns, "启停热键 "+opt.name+" 注册失败，保持原热键")
		}
	} else if ok {
		newStart = opt.name
	}
	m.syncHotkeyCombo(newStart)
	m.syncRecKeyCombo(newRec)
	return newStart, newRec, warns
}

const scriptConfigKind = "script-config"

// exportScriptConfig 把当前脚本配置（含识图/校准/字形模板）导出成 JSON 文件
func (m *TForm1) exportScriptConfig() {
	if !m.scriptIdle("导出配置") {
		return
	}
	if _, ok, why := m.commitCurrentStepFields(); !ok {
		m.showHint(why, true)
		return
	}
	m.persistSequence()
	dlg := lcl.NewSaveDialog(m)
	defer dlg.Free()
	dlg.SetTitle("导出脚本配置")
	dlg.SetFilter("脚本配置 (*.json)|*.json|所有文件 (*.*)|*.*")
	dlg.SetDefaultExt("json")
	dlg.SetFileName("mouseclick-script-" + time.Now().Format("20060102-150405") + ".json")
	if !dlg.Execute() {
		return
	}
	path := dlg.FileName()
	hideRec := true
	if m.CheckRecordHide != nil {
		hideRec = m.CheckRecordHide.Checked()
	}
	exp := scriptConfigFile{
		App:              "mouseclick",
		Kind:             scriptConfigKind,
		Version:          1,
		ExportedAt:       time.Now().Format("2006-01-02 15:04:05"),
		InputMode:        inputRouteName(),
		Hotkey:           m.hotkeyName,
		RecordHotkey:     m.recordHotkeyName,
		RecordHideWindow: &hideRec,
		Sequence:         m.readSeqConfigFromUI(),
		Vision:           m.vision.normalized(),
	}
	data, err := json.MarshalIndent(exp, "", "  ")
	if err != nil {
		m.showHint("导出失败："+err.Error(), true)
		return
	}
	data = append(data, '\n')
	if err := os.WriteFile(path, data, 0o644); err != nil {
		m.showHint("导出失败："+err.Error(), true)
		return
	}
	slogf("导出脚本配置：%s（%d 步，识图=%v）", path, len(exp.Sequence.Steps), exp.Vision.Process != "" || exp.Vision.Pid != 0)
	m.showNotice(fmt.Sprintf("已导出脚本配置：%d 步 → %s", len(exp.Sequence.Steps), path))
}

// importScriptConfig 从 JSON 文件导入脚本配置并立即生效、写回本地配置
func (m *TForm1) importScriptConfig() {
	if !m.scriptIdle("导入配置") {
		return
	}
	m.abortGlyphLearning()
	dlg := lcl.NewOpenDialog(m)
	defer dlg.Free()
	dlg.SetTitle("导入脚本配置")
	dlg.SetFilter("脚本配置 (*.json)|*.json|所有文件 (*.*)|*.*")
	if !dlg.Execute() {
		return
	}
	path := dlg.FileName()
	st, err := os.Stat(path)
	if err != nil {
		m.showHint("导入失败："+err.Error(), true)
		return
	}
	if st.Size() > 4<<20 {
		m.showHint("导入失败：配置文件超过 4MB，不像脚本配置", true)
		return
	}
	data, err := os.ReadFile(path)
	if err != nil {
		m.showHint("导入失败："+err.Error(), true)
		return
	}
	var exp scriptConfigFile
	if err := json.Unmarshal(data, &exp); err != nil {
		m.showHint("导入失败：不是有效的 JSON 脚本配置", true)
		return
	}
	if exp.App != "" && !strings.EqualFold(exp.App, "mouseclick") {
		m.showHint("导入失败：这不是本工具的配置文件（app="+exp.App+"）", true)
		return
	}
	if exp.Kind != "" && exp.Kind != scriptConfigKind {
		m.showHint("导入失败：文件类型不对（kind="+exp.Kind+"）", true)
		return
	}
	if exp.Version > 1 {
		m.showHint(fmt.Sprintf("导入失败：配置版本 %d 太新，当前只支持 1", exp.Version), true)
		return
	}
	seqCfg := exp.Sequence.normalized()
	vis := exp.Vision.normalized()
	im := inputModeReal
	if exp.InputMode == inputModeMessage {
		im = inputModeMessage
	}
	if len(seqCfg.Steps) == 0 && vis.Process == "" && vis.Pid == 0 && len(vis.Glyphs) == 0 &&
		strings.TrimSpace(exp.Hotkey) == "" && strings.TrimSpace(exp.RecordHotkey) == "" && exp.RecordHideWindow == nil {
		m.showHint("导入失败：文件里没有任何可导入的脚本配置", true)
		return
	}
	// 覆盖性操作先确认，避免误点导入丢掉当前脚本
	curSteps := len(m.seq)
	if !confirmAction("导入脚本配置", fmt.Sprintf(
		"导入将覆盖当前脚本（%d 步）为文件里的 %d 步，确定继续？", curSteps, len(seqCfg.Steps))) {
		slogf("导入脚本配置：已取消（用户选择“否”）")
		return
	}

	m.applySeqConfig(seqCfg)
	m.applyVisionConfig(vis)
	setInputRouteByName(im)
	m.syncRouteCombos(im)

	hideRec := true // 旧配置文件没有这个字段时保持“录制时隐藏窗口”默认
	if exp.RecordHideWindow != nil {
		hideRec = *exp.RecordHideWindow
	}
	if m.CheckRecordHide != nil {
		m.CheckRecordHide.SetChecked(hideRec)
	}
	startHot, recHot, hotWarns := m.applyImportedHotkeys(exp.Hotkey, exp.RecordHotkey)

	m.seqCfg = seqCfg
	m.cfg.update(func(c *appConfig) {
		c.Sequence = seqCfg
		c.Vision = vis
		c.InputMode = im
		c.Hotkey = startHot
		c.RecordHotkey = recHot
		c.RecordHideWindow = hideRec
	})
	m.lastCount = -1
	m.refreshUI()
	bound := "未配置"
	if vis.Process != "" || vis.Pid != 0 {
		bound = "已绑定"
	}
	slogf("导入脚本配置：%s（%d 步，识图=%s，输入=%s，热键=%s/%s，录制隐藏窗口=%v）",
		path, len(seqCfg.Steps), bound, im, startHot, recHot, hideRec)
	msg := fmt.Sprintf("已导入：%d 步 · 识图%s · 输入=%s · 录制隐藏=%v", len(seqCfg.Steps), bound, routeNamesByMode(im), hideRec)
	if len(hotWarns) > 0 {
		msg += "（" + hotWarns[0] + "）"
	}
	m.showNotice(msg)
}

func routeNamesByMode(mode string) string {
	if mode == inputModeMessage {
		return "窗口消息"
	}
	return "真实输入"
}
