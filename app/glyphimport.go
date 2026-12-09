package app

import (
	"fmt"
	"image"
	"image/draw"
	_ "image/png"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/energye/lcl/lcl"
)

// ---------- 字形模板导入：0.png–9.png 直接当模板用，分隔符用别名 ----------
//
// 导入时的预处理和屏幕「截图→切字形」完全同源（二值化 + 按墨迹裁边），
// 所以外部模板和现场学习的模板在匹配器眼里是同一种东西：
// 尺寸近等(±1) + 位移 IoU ≥ 0.8。数字文件名即数字；
// Windows 文件名不能含冒号，分隔符用别名（mh.png = 冒号）。

// glyphFileAliases 模板文件名 → 字符别名（不在表里的文件名会被忽略）
var glyphFileAliases = map[string]string{
	"mh": ":", // 冒号
}

func glyphCharFromFile(base string) (string, bool) {
	if len(base) == 1 && base[0] >= '0' && base[0] <= '9' {
		return base, true
	}
	if ch, ok := glyphFileAliases[strings.ToLower(base)]; ok {
		return ch, true
	}
	return "", false
}

// loadGlyphTemplates 读文件夹里的模板图片：0.png–9.png 必须齐全，
// 分隔符（如 mh.png = 冒号）可选；返回 字符→模板
func loadGlyphTemplates(dir string) (map[string]glyphTpl, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	files := map[string]string{}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if !strings.EqualFold(filepath.Ext(name), ".png") {
			continue
		}
		base := strings.TrimSuffix(name, filepath.Ext(name))
		ch, ok := glyphCharFromFile(base)
		if !ok {
			continue
		}
		if _, exists := files[ch]; !exists {
			files[ch] = filepath.Join(dir, name)
		}
	}
	var missing []string
	tpls := map[string]glyphTpl{}
	for d := '0'; d <= '9'; d++ {
		ch := string(d)
		path, ok := files[ch]
		if !ok {
			missing = append(missing, ch+".png")
			continue
		}
		tpl, err := loadGlyphTemplate(path)
		if err != nil {
			return nil, err
		}
		tpls[ch] = tpl
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("缺少数字图片：%s", strings.Join(missing, "、"))
	}
	for ch, path := range files {
		if ch >= "0" && ch <= "9" {
			continue
		}
		tpl, err := loadGlyphTemplate(path)
		if err != nil {
			return nil, err
		}
		tpls[ch] = tpl
	}
	return tpls, nil
}

// loadGlyphTemplate 单张图片 → 字形模板：解码、灰度化、二值化、裁到墨迹边界，
// 必须恰好切出一个字形
func loadGlyphTemplate(path string) (glyphTpl, error) {
	base := filepath.Base(path)
	f, err := os.Open(path)
	if err != nil {
		return glyphTpl{}, fmt.Errorf("打不开 %s：%v", base, err)
	}
	defer f.Close()
	src, _, err := image.Decode(f)
	if err != nil {
		return glyphTpl{}, fmt.Errorf("%s 不是有效图片", base)
	}
	b := src.Bounds()
	if b.Dx() < 2 || b.Dy() < 2 || b.Dx() > glyphMaxDim || b.Dy() > glyphMaxDim {
		return glyphTpl{}, fmt.Errorf("%s 尺寸 %dx%d 不合适（应在 2–%d 像素之间）", base, b.Dx(), b.Dy(), glyphMaxDim)
	}
	gray := image.NewGray(b)
	draw.Draw(gray, b, src, b.Min, draw.Src)
	fg, w, h := binarizeRegion(gray)
	segs := splitGlyphs(fg, w, h)
	if len(segs) != 1 {
		return glyphTpl{}, fmt.Errorf("%s 应只含 1 个字符，实际切出 %d 个（裁剪时别带上相邻字符）", base, len(segs))
	}
	seg := segs[0]
	if seg.W < 1 || seg.H < 2 {
		return glyphTpl{}, fmt.Errorf("%s 里找不到字形", base)
	}
	return glyphTpl{W: seg.W, H: seg.H, Bits: seg.Bits}, nil
}

// importGlyphTemplates 主窗「导入模板」：选一个含 0.png–9.png（分隔符可选）
// 的文件夹，把图片保存为字形模板并可立即试识别
func (m *TForm1) importGlyphTemplates() {
	if !m.scriptIdle("导入字形模板") {
		return
	}
	m.abortGlyphLearning()
	dlg := lcl.NewSelectDirectoryDialog(m)
	defer dlg.Free()
	dlg.SetTitle("选择模板文件夹（0.png–9.png 必选；分隔符如冒号放 mh.png）")
	if dir := defaultDigitTemplateDir(); dir != "" {
		dlg.SetInitialDir(dir)
	}
	if !dlg.Execute() {
		return
	}
	tpls, err := loadGlyphTemplates(dlg.FileName())
	if err != nil {
		m.showHint("导入字形模板失败："+err.Error(), true)
		return
	}
	glyphs := m.vision.Glyphs
	if glyphs == nil {
		glyphs = map[string]glyphTpl{}
	}
	hMin, hMax := int32(9999), int32(0)
	digits := 0
	var syms []string
	for ch, tpl := range tpls {
		glyphs[ch] = tpl
		if ch[0] >= '0' && ch[0] <= '9' {
			digits++
		} else {
			syms = append(syms, ch)
		}
		if tpl.H < hMin {
			hMin = tpl.H
		}
		if tpl.H > hMax {
			hMax = tpl.H
		}
	}
	m.vision.Glyphs = glyphs
	m.persistVision()
	sort.Strings(syms)
	symText := ""
	if len(syms) > 0 {
		symText = " + 分隔符 " + strings.Join(syms, " ")
	}
	slogf("导入字形模板：数字 %d 个%s，字高 %d–%dpx", digits, symText, hMin, hMax)
	m.showNotice(fmt.Sprintf("已导入模板：数字 %d 个%s（字高 %d–%dpx）", digits, symText, hMin, hMax))
	m.probeAfterImport()
}

// defaultDigitTemplateDir exe 同目录的 resources/number（分发时自带这些图）
func defaultDigitTemplateDir() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	dir := filepath.Join(filepath.Dir(exe), "resources", "number")
	if st, err := os.Stat(dir); err == nil && st.IsDir() {
		return dir
	}
	return ""
}

// probeAfterImport 导入后拿当前坐标区试识别一次：认全了就提示可用；
// 画面里还有模板覆盖不到的字形（多是冒号），就地弹小条按当前显示补输一次
func (m *TForm1) probeAfterImport() {
	if !m.vision.regionReady() || (m.vision.Process == "" && m.vision.Pid == 0) {
		return // 还没绑定窗口/框选坐标区，等框选流程再用
	}
	hwnd, err := findProcessWindow(m.vision.Process, m.vision.Pid)
	if err != nil {
		return
	}
	img, err := captureClientRegion(hwnd, m.vision.RegionX, m.vision.RegionY, m.vision.RegionW, m.vision.RegionH)
	if err != nil {
		return
	}
	fg, w, h := binarizeRegion(img)
	segs := splitGlyphs(fg, w, h)
	if len(segs) == 0 {
		return
	}
	if !segmentsNeedLearning(segs, m.vision.Glyphs) {
		text, _, _ := recognizeText(segs, m.vision.Glyphs)
		if x, y, ok := parseCoordText(text); ok {
			m.showNotice(fmt.Sprintf("模板已导入，坐标区识别正常（当前 %d:%d）", x, y))
		}
		return
	}
	m.glyphPending = segs
	cx, cy := m.regionScreenCenter(hwnd)
	m.openGlyphPrompt("模板已可用；画面还有未学字形（多为冒号等分隔符），按此刻显示补输一次（如 123:456）", cx, cy)
}
