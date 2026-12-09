package app

import (
	"fmt"
	"image"
	"math"
	"strings"
)

// ---------- 识图寻路的数据模型 ----------

const (
	maxGlyphs     = 32
	glyphMaxDim   = 64
	glyphScoreMin = 0.80 // 字形匹配低于该分数视为认不出
	regionMaxDim  = 480
)

// glyphTpl 一个学习好的字形模板：二值位图，1 表示前景笔画
type glyphTpl struct {
	W    int32  `json:"w"`
	H    int32  `json:"h"`
	Bits []byte `json:"bits"`
}

// visionConfig 识图寻路的全局设置：绑定窗口、坐标截图区、字形模板、走位校准结果
type visionConfig struct {
	Process    string              `json:"process"`            // 目标进程 exe 名（小写保存）
	Pid        uint32              `json:"pid,omitempty"`      // 绑定时进程号，进程名查不到时兜底
	WinTitle   string              `json:"winTitle,omitempty"` // 最近绑定的窗口标题，仅用于界面显示
	RegionX    int32               `json:"regionX"`
	RegionY    int32               `json:"regionY"`
	RegionW    int32               `json:"regionW"`
	RegionH    int32               `json:"regionH"`
	Glyphs     map[string]glyphTpl `json:"glyphs,omitempty"`
	MoveButton string              `json:"moveButton,omitempty"` // 走位点击键：right=右键；空=左键（校准自动探测）
	AnchorX    float64             `json:"anchorX"`
	AnchorY    float64             `json:"anchorY"`
	Matrix     [4]float64          `json:"matrix"` // 屏幕像素增量→坐标增量，行主：[m11 m12; m21 m22]
	Calibrated bool                `json:"calibrated"`
}

func (v visionConfig) normalized() visionConfig {
	v.Process = strings.TrimSpace(v.Process)
	if len(v.Process) > 260 {
		v.Process = v.Process[:260]
	}
	v.WinTitle = strings.TrimSpace(v.WinTitle)
	if len(v.WinTitle) > 260 {
		v.WinTitle = v.WinTitle[:260]
	}
	if v.RegionX < 0 {
		v.RegionX = 0
	}
	if v.RegionY < 0 {
		v.RegionY = 0
	}
	if v.RegionX > 4000 {
		v.RegionX = 4000
	}
	if v.RegionY > 4000 {
		v.RegionY = 4000
	}
	if v.RegionW < 0 {
		v.RegionW = 0
	}
	if v.RegionH < 0 {
		v.RegionH = 0
	}
	if v.RegionW > regionMaxDim {
		v.RegionW = regionMaxDim
	}
	if v.RegionH > regionMaxDim {
		v.RegionH = regionMaxDim
	}
	if v.RegionW < 4 || v.RegionH < 4 {
		v.RegionW, v.RegionH = 0, 0 // 0 表示还没框选
	}

	if len(v.Glyphs) > maxGlyphs {
		trimmed := map[string]glyphTpl{}
		n := 0
		for ch, tpl := range v.Glyphs {
			if n >= maxGlyphs {
				break
			}
			trimmed[ch] = tpl
			n++
		}
		v.Glyphs = trimmed
	}
	for ch, tpl := range v.Glyphs {
		// 宽 1 像素的字形（如冒号）是合法模板，只过滤真正无效的
		if len([]rune(ch)) != 1 || tpl.W < 1 || tpl.H < 2 || tpl.W > glyphMaxDim || tpl.H > glyphMaxDim ||
			int32(len(tpl.Bits)) != tpl.W*tpl.H {
			delete(v.Glyphs, ch)
		}
	}

	if !v.Calibrated || !finiteMatrix(v.Matrix) || math.Abs(matrixDet(v.Matrix)) < 1e-6 {
		v.Calibrated = false
		v.Matrix = [4]float64{}
	}
	// 走位按键只认 right（右键走路的部分私服），其余一律回左键
	if strings.EqualFold(v.MoveButton, "right") {
		v.MoveButton = "right"
	} else {
		v.MoveButton = ""
	}
	return v
}

// moveButton 走位点击用的鼠标键：校准自动探测出右键就存 right，默认左键
func (v visionConfig) moveButton() clickButton {
	if strings.EqualFold(v.MoveButton, "right") {
		return btnRight
	}
	return btnLeft
}

func finiteMatrix(m [4]float64) bool {
	for _, x := range m {
		if math.IsNaN(x) || math.IsInf(x, 0) || math.Abs(x) > 2 {
			return false
		}
	}
	return true
}

func matrixDet(m [4]float64) float64 {
	return m[0]*m[3] - m[1]*m[2]
}

func (v visionConfig) hasRegion() bool {
	return v.Process != "" || v.Pid != 0
}

func (v visionConfig) regionReady() bool {
	return v.RegionW >= 4 && v.RegionH >= 4
}

// missingDigits 没学到模板的数字，用于提示用户补学
func (v visionConfig) missingDigits() string {
	var miss []string
	for d := '0'; d <= '9'; d++ {
		if _, ok := v.Glyphs[string(d)]; !ok {
			miss = append(miss, string(d))
		}
	}
	return strings.Join(miss, " ")
}

// worldToScreen 目标坐标差 → 相对角色锚点的屏幕像素偏移
func (v visionConfig) worldToScreen(dx, dy float64) (px, py float64, ok bool) {
	det := matrixDet(v.Matrix)
	if math.Abs(det) < 1e-6 {
		return 0, 0, false
	}
	inv := [4]float64{
		v.Matrix[3] / det, -v.Matrix[1] / det,
		-v.Matrix[2] / det, v.Matrix[0] / det,
	}
	return inv[0]*dx + inv[1]*dy, inv[2]*dx + inv[3]*dy, true
}

// ---------- 截图 → 数字识别 ----------

// glyphSeg 从截图里切出来的一个字形
type glyphSeg struct {
	W, H int32
	Bits []byte
}

// otsuThreshold 大津法阈值；文字只占小区域时能自动把笔画和背景分开
func otsuThreshold(gray *image.Gray) uint8 {
	var hist [256]int
	total := 0
	pix := gray.Pix
	for i := 0; i < len(pix); i += 1 {
		hist[pix[i]]++
		total++
	}
	if total == 0 {
		return 128
	}
	var sumAll float64
	for i, n := range hist {
		sumAll += float64(i * n)
	}
	var sumB, wB float64
	best, bestT := -1.0, uint8(128)
	for t := 0; t < 256; t++ {
		wB += float64(hist[t])
		if wB == 0 {
			continue
		}
		wF := float64(total) - wB
		if wF == 0 {
			break
		}
		sumB += float64(t * hist[t])
		meanB := sumB / wB
		meanF := (sumAll - sumB) / wF
		v := wB * wF * (meanB - meanF) * (meanB - meanF)
		if v > best {
			best = v
			bestT = uint8(t)
		}
	}
	return bestT
}

// binarizeRegion 把灰度图转成前景位图；默认笔画为亮色，若亮色占了大多数则自动反相
func binarizeRegion(img *image.Gray) (fg []byte, w, h int32) {
	t := otsuThreshold(img)
	w, h = int32(img.Rect.Dx()), int32(img.Rect.Dy())
	fg = make([]byte, int(w)*int(h))
	bright := 0
	for y := int32(0); y < h; y++ {
		row := img.Pix[int(y)*img.Stride:]
		for x := int32(0); x < w; x++ {
			if row[x] > t {
				fg[y*w+x] = 1
				bright++
			}
		}
	}
	if bright > int(w)*int(h)/2 {
		// 背景比笔画亮：反相，让 minority 一侧成为前景
		for i := range fg {
			if fg[i] == 1 {
				fg[i] = 0
			} else {
				fg[i] = 1
			}
		}
	}
	return fg, w, h
}

// dropWideLines 清掉贯穿大部分宽度、且上下都没有相邻笔画的独立横线：
// 截图区混进面板边框/下划线时，这些线会让每列都有墨迹，所有字形被连成一块
func dropWideLines(fg []byte, w, h int32) {
	wide := func(y int32) bool {
		cnt := int32(0)
		for x := int32(0); x < w; x++ {
			if fg[y*w+x] != 0 {
				cnt++
			}
		}
		return cnt*5 >= w*4 && cnt > 0
	}
	rowEmpty := func(y int32) bool {
		for x := int32(0); x < w; x++ {
			if fg[y*w+x] != 0 {
				return false
			}
		}
		return true
	}
	for y := int32(0); y < h; {
		if !wide(y) {
			y++
			continue
		}
		y1 := y
		for y < h && wide(y) {
			y++
		}
		y2 := y - 1
		aboveEmpty := y1 == 0 || rowEmpty(y1-1)
		belowEmpty := y2 == h-1 || rowEmpty(y2+1)
		if aboveEmpty && belowEmpty {
			for yy := y1; yy <= y2; yy++ {
				for x := int32(0); x < w; x++ {
					fg[yy*w+x] = 0
				}
			}
		}
	}
}

// splitGlyphs 按列切分字形：整列为空的地方断开；
// 冒号这类上下两点占用同一批列，会被归为一个字形。
func splitGlyphs(fg []byte, w, h int32) []glyphSeg {
	dropWideLines(fg, w, h)
	colInk := make([]int32, w)
	for x := int32(0); x < w; x++ {
		for y := int32(0); y < h; y++ {
			if fg[y*w+x] != 0 {
				colInk[x]++
			}
		}
	}
	var out []glyphSeg
	x := int32(0)
	for x < w {
		if colInk[x] == 0 {
			x++
			continue
		}
		x1 := x
		for x < w && colInk[x] > 0 {
			x++
		}
		x2 := x - 1
		seg := cropGlyph(fg, w, h, x1, x2)
		if seg.W >= 1 && seg.H >= 2 && int(seg.W)*int(seg.H) <= glyphMaxDim*glyphMaxDim {
			out = append(out, seg)
		}
	}
	return out
}

func cropGlyph(fg []byte, w, h, x1, x2 int32) glyphSeg {
	y1, y2 := int32(-1), int32(-1)
	for y := int32(0); y < h; y++ {
		has := false
		for x := x1; x <= x2; x++ {
			if fg[y*w+x] != 0 {
				has = true
				break
			}
		}
		if has {
			if y1 < 0 {
				y1 = y
			}
			y2 = y
		}
	}
	if y1 < 0 {
		return glyphSeg{}
	}
	gw, gh := x2-x1+1, y2-y1+1
	bits := make([]byte, int(gw)*int(gh))
	for y := int32(0); y < gh; y++ {
		for x := int32(0); x < gw; x++ {
			bits[y*gw+x] = fg[(y1+y)*w+(x1+x)]
		}
	}
	return glyphSeg{W: gw, H: gh, Bits: bits}
}

// scoreGlyph 两个二值字形的相似度（并集交叠率），允许 ±1 像素错位
func scoreGlyph(seg glyphSeg, tpl glyphTpl) float64 {
	if abs32(seg.W-tpl.W) > 1 || abs32(seg.H-tpl.H) > 1 {
		return 0
	}
	cw := int32(math.Max(float64(seg.W), float64(tpl.W)))
	ch := int32(math.Max(float64(seg.H), float64(tpl.H)))
	best := 0.0
	for dy := int32(-1); dy <= 1; dy++ {
		for dx := int32(-1); dx <= 1; dx++ {
			var inter, union int32
			for y := int32(0); y < ch; y++ {
				for x := int32(0); x < cw; x++ {
					a := segBit(seg, x, y)
					b := tplBit(tpl, x+dx, y+dy)
					if a || b {
						union++
						if a && b {
							inter++
						}
					}
				}
			}
			if union > 0 {
				s := float64(inter) / float64(union)
				if s > best {
					best = s
				}
			}
		}
	}
	return best
}

func segBit(g glyphSeg, x, y int32) bool {
	if x < 0 || y < 0 || x >= g.W || y >= g.H {
		return false
	}
	return g.Bits[y*g.W+x] != 0
}

func tplBit(t glyphTpl, x, y int32) bool {
	if x < 0 || y < 0 || x >= t.W || y >= t.H {
		return false
	}
	return t.Bits[y*t.W+x] != 0
}

// recognizeText 逐字形匹配模板；unknown>0 表示有字形认不出（多半缺模板或截图质量差）
func recognizeText(seg []glyphSeg, templates map[string]glyphTpl) (text string, unknown int, worst float64) {
	worst = 1.0
	var b strings.Builder
	for _, g := range seg {
		bestCh, bestScore := byte(0), 0.0
		for ch, tpl := range templates {
			s := scoreGlyph(g, tpl)
			if s > bestScore {
				bestCh, bestScore = ch[0], s
			}
		}
		if bestScore < glyphScoreMin {
			unknown++
		} else {
			b.WriteByte(bestCh)
			if bestScore < worst {
				worst = bestScore
			}
		}
	}
	return b.String(), unknown, worst
}

// parseCoordText 从识别结果里取前两段连续数字作为 X/Y（允许中间夹冒号、空格等分隔符）
func parseCoordText(text string) (x, y int32, ok bool) {
	var runs []string
	var cur strings.Builder
	for i := 0; i < len(text); i++ {
		c := text[i]
		if c >= '0' && c <= '9' {
			cur.WriteByte(c)
			continue
		}
		if cur.Len() > 0 {
			runs = append(runs, cur.String())
			cur.Reset()
		}
	}
	if cur.Len() > 0 {
		runs = append(runs, cur.String())
	}
	if len(runs) < 2 {
		return 0, 0, false
	}
	parse := func(s string) (int32, bool) {
		if len(s) == 0 || len(s) > 6 {
			return 0, false
		}
		var v int32
		for i := 0; i < len(s); i++ {
			v = v*10 + int32(s[i]-'0')
		}
		if v < 0 || v > 32767 {
			return 0, false
		}
		return v, true
	}
	x, okX := parse(runs[0])
	y, okY := parse(runs[1])
	if !okX || !okY {
		return 0, 0, false
	}
	return x, y, true
}

// normalizeGlyphInput 学习字形时把输入坐标里的全角数字/冒号转成半角，去掉空格
func normalizeGlyphInput(s string) string {
	s = strings.ReplaceAll(s, " ", "")
	s = strings.ReplaceAll(s, "　", "")
	return strings.Map(func(r rune) rune {
		switch r {
		case '０', '１', '２', '３', '４', '５', '６', '７', '８', '９':
			return '0' + (r - '０')
		case '：':
			return ':'
		case '，':
			return ','
		case '．':
			return '.'
		}
		return r
	}, s)
}

// readScreenCoords 截取已绑定的游戏窗口坐标区并识别出当前 X/Y。
// 返回的错误带原因，直接用于界面提示。
func readScreenCoords(v visionConfig) (x, y int32, text string, err error) {
	if v.Process == "" && v.Pid == 0 {
		return 0, 0, "", fmt.Errorf("还没绑定游戏窗口")
	}
	if !v.regionReady() {
		return 0, 0, "", fmt.Errorf("还没框选坐标区")
	}
	if len(v.Glyphs) == 0 {
		return 0, 0, "", fmt.Errorf("还没学习字形")
	}
	hwnd, err := findProcessWindow(v.Process, v.Pid)
	if err != nil {
		return 0, 0, "", err
	}
	img, err := captureClientRegion(hwnd, v.RegionX, v.RegionY, v.RegionW, v.RegionH)
	if err != nil {
		return 0, 0, "", err
	}
	fg, w, h := binarizeRegion(img)
	segs := splitGlyphs(fg, w, h)
	if len(segs) == 0 {
		return 0, 0, "", fmt.Errorf("坐标区里没有切出字形，检查框选位置")
	}
	text, unknown, _ := recognizeText(segs, v.Glyphs)
	if unknown > 0 {
		miss := v.missingDigits()
		if miss != "" {
			return 0, 0, text, fmt.Errorf("有 %d 个字形认不出（缺数字模板：%s）", unknown, miss)
		}
		return 0, 0, text, fmt.Errorf("有 %d 个字形认不出，换个位置再学一次", unknown)
	}
	x, y, ok := parseCoordText(text)
	if !ok {
		return 0, 0, text, fmt.Errorf("识别结果「%s」里没有两段坐标数字", text)
	}
	return x, y, text, nil
}
