package app

import (
	"fmt"
	"image"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
)

// ---------- 识图寻路的数据模型 ----------

const (
	maxGlyphs           = 32
	glyphMaxDim         = 64
	glyphScoreMin       = 0.80 // 字形匹配低于该分数视为认不出
	regionMaxDim        = 480
	coordSourceOCR      = "ocr"
	coordSourceTemplate = "template"
)

// glyphTpl 一个学习好的字形模板：二值位图，1 表示前景笔画
type glyphTpl struct {
	W    int32  `json:"w"`
	H    int32  `json:"h"`
	Bits []byte `json:"bits"`
}

// visionConfig 识图寻路的全局设置：绑定窗口、坐标截图区、字形模板、走位校准结果
type visionConfig struct {
	Process     string              `json:"process"`            // 目标进程 exe 名（小写保存）
	Pid         uint32              `json:"pid,omitempty"`      // 绑定时进程号，进程名查不到时兜底
	WinTitle    string              `json:"winTitle,omitempty"` // 最近绑定的窗口标题，仅用于界面显示
	RegionX     int32               `json:"regionX"`
	RegionY     int32               `json:"regionY"`
	RegionW     int32               `json:"regionW"`
	RegionH     int32               `json:"regionH"`
	Glyphs      map[string]glyphTpl `json:"glyphs,omitempty"`
	MoveButton  string              `json:"moveButton,omitempty"`  // 走位点击键：right=右键；空=左键（校准自动探测）
	CoordSource string              `json:"coordSource,omitempty"` // ocr=本地 OCR（默认）；template=数字字形模板
	AnchorX     float64             `json:"anchorX"`
	AnchorY     float64             `json:"anchorY"`
	Matrix      [4]float64          `json:"matrix"` // 屏幕像素增量→坐标增量，行主：[m11 m12; m21 m22]
	Calibrated  bool                `json:"calibrated"`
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
	v.CoordSource = strings.ToLower(strings.TrimSpace(v.CoordSource))
	if v.CoordSource != coordSourceTemplate {
		v.CoordSource = coordSourceOCR // 默认使用本地 OCR 识别坐标，模板仅作兼容回退
	}
	return v
}

// useOCR 坐标识别是否走本地 OCR（默认）；template 时才要求学习/导入字形模板。
func (v visionConfig) useOCR() bool { return v.CoordSource != coordSourceTemplate }

// coordsReady 坐标区可用：OCR 模式不需要字形模板。
func (v visionConfig) coordsReady() bool {
	return v.regionReady() && (v.useOCR() || len(v.Glyphs) > 0)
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

// binarizeRegionOtsu Otsu 阈值 + 少数侧为前景（亮底暗字/暗底亮字都能用），
// 作为亮核二值化失败后的备选
func binarizeRegionOtsu(img *image.Gray) (fg []byte, w, h int32) {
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

// glyphHit 一个切出字形的识别结果（known=false 表示认不出）
type glyphHit struct {
	ch    byte
	known bool
}

// recognizeHits 逐字形给出最佳匹配字符
func recognizeHits(segs []glyphSeg, templates map[string]glyphTpl) []glyphHit {
	hits := make([]glyphHit, len(segs))
	for i, g := range segs {
		bestCh, best := byte(0), 0.0
		for ch, tpl := range templates {
			if s := scoreGlyph(g, tpl); s > best {
				bestCh, best = ch[0], s
			}
		}
		hits[i] = glyphHit{ch: bestCh, known: best >= glyphScoreMin}
	}
	return hits
}

// collectHits 拼出认得的文字（认不出的跳过并计数）
func collectHits(hits []glyphHit) (string, int) {
	var b strings.Builder
	unknown := 0
	for _, h := range hits {
		if h.known {
			b.WriteByte(h.ch)
		} else {
			unknown++
		}
	}
	return b.String(), unknown
}

// parseColonCoords 以冒号为中心，取紧邻左右两段连续数字作为 X/Y；
// 坐标区边缘混进来的图标、杂字一律忽略（被截断的残片会触发贴边检测，不会走到这里）
func parseColonCoords(hits []glyphHit) (x, y int32, ok bool) {
	ci := -1
	for i, h := range hits {
		if h.known && h.ch == ':' {
			ci = i
			break
		}
	}
	if ci < 0 {
		return 0, 0, false
	}
	var left []byte
	for i := ci - 1; i >= 0; i-- {
		h := hits[i]
		if h.known && h.ch >= '0' && h.ch <= '9' {
			left = append(left, h.ch)
			continue
		}
		break
	}
	var right []byte
	for i := ci + 1; i < len(hits); i++ {
		h := hits[i]
		if h.known && h.ch >= '0' && h.ch <= '9' {
			right = append(right, h.ch)
			continue
		}
		break
	}
	// 反向收集的左段需要翻正
	for i, j := 0, len(left)-1; i < j; i, j = i+1, j-1 {
		left[i], left[j] = left[j], left[i]
	}
	if len(left) == 0 || len(right) == 0 || len(left) > 6 || len(right) > 6 {
		return 0, 0, false
	}
	x, okX := parseCoordRun(string(left))
	y, okY := parseCoordRun(string(right))
	if !okX || !okY {
		return 0, 0, false
	}
	return x, y, true
}

// parseCoordRun 一排数字转坐标值（0–32767）
func parseCoordRun(s string) (int32, bool) {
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
func binarizeRegion(img *image.Gray) (fg []byte, w, h int32) {
	t := otsuThreshold(img)
	// 字形是纯亮核心笔画：按画面最亮点取 80% 亮度当阈值，排除游戏背景里的
	// 亮色地形/光效（远低于字形核心的 255），避免噪点和笔画连成一片认错
	var maxL uint8
	for _, p := range img.Pix {
		if p > maxL {
			maxL = p
		}
	}
	hiT := uint8(uint16(maxL) * 4 / 5)
	if hiT > t {
		t = hiT
	}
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
	if bright == 0 && t > otsuThreshold(img) {
		// 高阈值把字全滤掉了（该游戏字号偏暗）：退回 Otsu 阈值再试一次
		t = otsuThreshold(img)
		bright = 0
		for y := int32(0); y < h; y++ {
			row := img.Pix[int(y)*img.Stride:]
			for x := int32(0); x < w; x++ {
				if row[x] > t {
					fg[y*w+x] = 1
					bright++
				} else {
					fg[y*w+x] = 0
				}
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
// scoreGlyph 两字形的相似度（并集交叠率）。
// 常规（高差 ≤1）：沿用整体 ±1 位移对齐；
// 段明显更高（上下粘了背景杂点）：在段内上下滑动模板窗口取最佳。
func scoreGlyph(seg glyphSeg, tpl glyphTpl) float64 {
	if abs32(seg.W-tpl.W) > 1 {
		return 0
	}
	if abs32(seg.H-tpl.H) <= 1 {
		return scoreGlyphAligned(seg, tpl)
	}
	if seg.H < tpl.H {
		return 0 // 段比模板矮太多：多半被截断，宁可认不出也不硬配
	}
	return scoreGlyphSliding(seg, tpl)
}

// scoreGlyphAligned 常规相似度：并集取两者最大范围，允许 ±1 像素错位
func scoreGlyphAligned(seg glyphSeg, tpl glyphTpl) float64 {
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
				if s := float64(inter) / float64(union); s > best {
					best = s
				}
			}
		}
	}
	return best
}

// scoreGlyphSliding 段高明显大于模板时，在段内上下滑动“模板高”的窗口，
// 让上下粘连的杂点不参与比较，仍按字核形状打分
func scoreGlyphSliding(seg glyphSeg, tpl glyphTpl) float64 {
	maxY := seg.H - tpl.H
	best := 0.0
	for oy := int32(0); oy <= maxY; oy++ {
		for dy := int32(-1); dy <= 1; dy++ {
			for dx := int32(-1); dx <= 1; dx++ {
				var inter, union int32
				for y := int32(0); y < tpl.H; y++ {
					for x := int32(0); x < tpl.W; x++ {
						a := segBit(seg, x+dx, y+oy+dy)
						b := tplBit(tpl, x, y)
						if a || b {
							union++
							if a && b {
								inter++
							}
						}
					}
				}
				if union > 0 {
					if s := float64(inter) / float64(union); s > best {
						best = s
					}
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

var lastVisionDump atomic.Int64

// dumpVisionFail 识别失败时把当时截图存到 logs/vision_fail.png（最多 5 秒一张），
// 用于对照“为什么认不出/认错”，也方便离线复现
func dumpVisionFail(img *image.Gray) {
	now := time.Now().Unix()
	last := lastVisionDump.Load()
	if now-last < 5 || !lastVisionDump.CompareAndSwap(last, now) {
		return
	}
	dir := filepath.Join(appDataDir(), "logs")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return
	}
	path := filepath.Join(dir, "vision_fail.png")
	f, err := os.Create(path)
	if err != nil {
		return
	}
	_ = png.Encode(f, img)
	f.Close()
	slogf("识别失败截图已保存：%s", path)
}

// recognizeRegionImage 对截取的坐标区灰度图做识别：
// 亮核 / Otsu 两种二值化都试，以冒号锚定左右数字段；两种都失败才报错
func recognizeRegionImage(img *image.Gray, v visionConfig) (x, y int32, text string, err error) {
	type attempt struct {
		x, y    int32
		text    string
		unknown int
		parsed  bool
		colon   bool
	}
	eval := func(fg []byte, w, h int32) attempt {
		segs := splitGlyphs(fg, w, h)
		at := attempt{}
		hits := recognizeHits(segs, v.Glyphs)
		at.text, at.unknown = collectHits(hits)
		if px, py, ok := parseColonCoords(hits); ok {
			at.x, at.y, at.parsed, at.colon = px, py, true, true
		} else if at.unknown == 0 {
			if px, py, ok := parseCoordText(at.text); ok {
				at.x, at.y, at.parsed = px, py, true
			}
		}
		return at
	}
	fgA, wA, hA := binarizeRegion(img)     // 亮核字（暗底白字为主）
	fgB, wB, hB := binarizeRegionOtsu(img) // Otsu 少数侧（亮底暗字/面板反光为主）
	a := eval(fgA, wA, hA)
	b := eval(fgB, wB, hB)
	if a.parsed && (a.colon || a.unknown == 0) {
		return a.x, a.y, a.text, nil
	}
	if b.parsed && (b.colon || b.unknown == 0) {
		slogf("识别：亮核二值化不通过，改用 Otsu 二值化结果")
		return b.x, b.y, b.text, nil
	}
	if a.text == "" && b.text == "" {
		return 0, 0, "", fmt.Errorf("坐标区里没有切出字形，检查框选位置（对照 logs/vision_fail.png：框要圈全左右两段数字）")
	}
	if a.unknown > 0 || b.unknown > 0 {
		best := a
		if b.unknown < a.unknown {
			best = b
		}
		miss := v.missingDigits()
		if miss != "" {
			return 0, 0, best.text, fmt.Errorf("有 %d 个字形认不出（缺数字模板：%s）", best.unknown, miss)
		}
		return 0, 0, best.text, fmt.Errorf("有 %d 个字形认不出：对照 logs/vision_fail.png 检查框是否圈全（右边可能被切）", best.unknown)
	}
	txt := a.text
	if txt == "" {
		txt = b.text
	}
	return 0, 0, txt, fmt.Errorf("识别结果「%s」里没有两段坐标数字：对照 logs/vision_fail.png 检查框是否圈全", txt)
}

// readScreenCoordsTemplate 用数字字形模板识别坐标；OCR 模式见 readScreenCoordsOCR。
func readScreenCoordsTemplate(v visionConfig) (x, y int32, text string, err error) {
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
	x, y, text, err = recognizeRegionImage(img, v)
	if err != nil {
		dumpVisionFail(img)
	}
	return x, y, text, err
}
