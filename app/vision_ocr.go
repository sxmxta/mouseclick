package app

import (
	"crypto/sha256"
	"fmt"
	"image"
	"strings"
	"sync"
)

// ---------- 地图坐标：本地 OCR 识别（默认坐标来源） ----------

var ocrCoordCache struct {
	mu    sync.Mutex
	valid bool
	key   [32]byte
	x, y  int32
	text  string
}

func ocrCoordFingerprint(img *image.Gray, v visionConfig) [32]byte {
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "ocrcoord|%d,%d,%d,%d|", v.RegionX, v.RegionY, v.RegionW, v.RegionH)
	_, _ = h.Write(img.Pix)
	var key [32]byte
	copy(key[:], h.Sum(nil))
	return key
}

// readScreenCoords 坐标识别统一入口：默认本地 OCR，配置可回退到数字字形模板。
func readScreenCoords(v visionConfig) (x, y int32, text string, err error) {
	if v.useOCR() {
		return readScreenCoordsOCR(v)
	}
	return readScreenCoordsTemplate(v)
}

func readScreenCoordsOCR(v visionConfig) (x, y int32, text string, err error) {
	if v.Process == "" && v.Pid == 0 {
		return 0, 0, "", fmt.Errorf("还没绑定游戏窗口")
	}
	if !v.regionReady() {
		return 0, 0, "", fmt.Errorf("还没框选坐标区")
	}
	hwnd, err := findProcessWindow(v.Process, v.Pid)
	if err != nil {
		return 0, 0, "", err
	}
	img, err := captureClientRegion(hwnd, v.RegionX, v.RegionY, v.RegionW, v.RegionH)
	if err != nil {
		return 0, 0, "", err
	}
	return recognizeCoordsOCRImage(img, v)
}

func recognizeCoordsOCRImage(src *image.Gray, v visionConfig) (x, y int32, text string, err error) {
	if ocrConditionImageBlank(src) {
		return 0, 0, "", fmt.Errorf("坐标区是纯色/无效截图，检查框选区域是否被遮挡")
	}
	key := ocrCoordFingerprint(src, v)
	ocrCoordCache.mu.Lock()
	if ocrCoordCache.valid && ocrCoordCache.key == key {
		x, y, text = ocrCoordCache.x, ocrCoordCache.y, ocrCoordCache.text
		ocrCoordCache.mu.Unlock()
		return x, y, text, nil
	}
	ocrCoordCache.mu.Unlock()

	type bestHit struct {
		x, y  int32
		text  string
		score float64
	}
	var best bestHit
	var notes []string

	variants := ocrCoordinateVariants(src)
	for _, va := range variants {
		line, lerr := OCRRecognizeLine(va.img)
		if lerr != nil {
			notes = append(notes, va.name+" 识别失败："+lerr.Error())
			continue
		}
		raw := strings.TrimSpace(line.Text)
		if raw == "" {
			notes = append(notes, va.name+" 无文字")
			continue
		}
		nx, ny, ok := parseCoordTextOCR(raw)
		if !ok {
			notes = append(notes, fmt.Sprintf("%s「%s」score=%.2f 未解析出坐标", va.name, raw, line.Score))
			continue
		}
		score := float64(line.Score)
		if score > best.score {
			best = bestHit{x: nx, y: ny, text: raw, score: score}
		}
		if score >= 0.80 {
			break // 正常方向已经足够可信，不再跑反向变体
		}
	}

	// 单行识别失败时再用整图检测+识别兜底（坐标区很小，检测通常也能找到一行）
	if best.score == 0 && len(variants) > 0 {
		for _, va := range variants {
			lines, lerr := OCRRecognizeImage(va.img)
			if lerr != nil {
				notes = append(notes, va.name+" 检测识别失败："+lerr.Error())
				continue
			}
			for _, ln := range lines {
				raw := strings.TrimSpace(ln.Text)
				if raw == "" {
					continue
				}
				nx, ny, ok := parseCoordTextOCR(raw)
				if !ok {
					notes = append(notes, fmt.Sprintf("%s「%s」score=%.2f 未解析出坐标", va.name, raw, ln.Score))
					continue
				}
				score := float64(ln.Score)
				if score > best.score {
					best = bestHit{x: nx, y: ny, text: raw, score: score}
				}
			}
			if best.score >= 0.80 {
				break
			}
		}
	}

	if best.score <= 0 {
		dumpVisionFail(src)
		msg := "OCR 未识别出坐标"
		if len(notes) > 0 {
			msg += "：" + strings.Join(notes, "；")
		}
		return 0, 0, "", fmt.Errorf("%s", msg)
	}
	if best.score < 0.15 {
		dumpVisionFail(src)
		return 0, 0, "", fmt.Errorf("OCR 识别置信度过低（%.2f，text=%q），请框紧坐标区或换识别档位", best.score, best.text)
	}

	ocrCoordCache.mu.Lock()
	ocrCoordCache.valid = true
	ocrCoordCache.key = key
	ocrCoordCache.x, ocrCoordCache.y, ocrCoordCache.text = best.x, best.y, best.text
	ocrCoordCache.mu.Unlock()
	return best.x, best.y, best.text, nil
}

// parseCoordTextOCR 把 OCR 文本里的两段数字解析成 X/Y；兼容全角、空格、
// 冒号/逗号/点分隔和常见数字混淆（O/0、I/1、S/5、B/8、Z/2）。
// 候选值按“两段数字都尽量长、长度尽量接近”打分，避免把行尾等级/人数当成 Y。
func parseCoordTextOCR(text string) (x, y int32, ok bool) {
	raw := normalizeCoordOCRText(text)
	type candidate struct {
		x, y     int32
		minLen   int
		diff     int
		rawColon bool
	}
	var cands []candidate
	add := func(cx, cy int32, lx, ly int, rawColon bool) {
		cands = append(cands, candidate{x: cx, y: cy, minLen: ocrMinInt(lx, ly), diff: ocrAbsInt(lx - ly), rawColon: rawColon})
	}

	// A) 原始文本里紧贴冒号的两段：能正确切开「盟重省330:330 1」这种带尾巴的行。
	if cx, cy, lx, ly, okc := parseOCRColonPair(raw); okc {
		add(cx, cy, lx, ly, true)
	}
	// B) 去掉所有空格后的常规解析；能处理「3 2 6 : 3 2 2」。
	if norm := normalizeGlyphInput(text); norm != "" {
		if cx, cy, okc := parseCoordText(norm); okc {
			runs := ocrDigitRuns(norm)
			if len(runs) >= 2 {
				add(cx, cy, len([]rune(runs[0])), len([]rune(runs[1])), false)
			}
		}
	}
	// C) 原始文本里正好两段数字：处理「326 322」「S26:322」。
	if runs := ocrDigitRuns(raw); len(runs) == 2 {
		if cx, okx := parseOCRDigitRun(runs[0]); okx {
			if cy, oky := parseOCRDigitRun(runs[1]); oky {
				add(cx, cy, len([]rune(runs[0])), len([]rune(runs[1])), false)
			}
		}
	}
	if len(cands) == 0 {
		return 0, 0, false
	}
	best := cands[0]
	bestScore := best.minLen*10 - best.diff
	for _, c := range cands[1:] {
		score := c.minLen*10 - c.diff
		if score > bestScore || (score == bestScore && c.rawColon && !best.rawColon) {
			best, bestScore = c, score
		}
	}
	return best.x, best.y, true
}

func ocrAbsInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// parseOCRColonPair 取原始文本里紧贴冒号/全角冒号的两段数字；跳过“坐标：”这类
// 左侧没有数字的冒号。返回两段的长度用于候选打分。
func parseOCRColonPair(raw string) (x, y int32, lx, ly int, ok bool) {
	for i := 0; i < len(raw); i++ {
		if raw[i] != ':' {
			continue
		}
		// 左侧：从冒号往左跳过空格，再收集连续数字样字符
		j := i - 1
		for j >= 0 && raw[j] == ' ' {
			j--
		}
		k := j
		for k >= 0 && ocrDigitLike(rune(raw[k])) {
			k--
		}
		left := raw[k+1 : j+1]
		// 右侧：从冒号往右跳过空格，再收集连续数字样字符
		j = i + 1
		for j < len(raw) && raw[j] == ' ' {
			j++
		}
		k = j
		for k < len(raw) && ocrDigitLike(rune(raw[k])) {
			k++
		}
		right := raw[j:k]
		if left == "" || right == "" {
			continue
		}
		cx, okx := parseOCRDigitRun(left)
		cy, oky := parseOCRDigitRun(right)
		if okx && oky {
			return cx, cy, len([]rune(left)), len([]rune(right)), true
		}
	}
	return 0, 0, 0, 0, false
}

func normalizeCoordOCRText(s string) string {
	s = strings.ReplaceAll(s, "　", " ")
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

func ocrDigitLike(r rune) bool {
	if r >= '0' && r <= '9' {
		return true
	}
	switch r {
	case 'O', 'o', 'D', 'Q', 'U', 'I', 'i', 'l', '|', '!', 'Z', 'z', 'S', 's', 'G', 'T', 'B', 'A':
		return true
	}
	return false
}

func ocrDigitRuns(s string) []string {
	var out []string
	for i := 0; i < len(s); {
		if !ocrDigitLike(rune(s[i])) {
			i++
			continue
		}
		st := i
		for i < len(s) && ocrDigitLike(rune(s[i])) {
			i++
		}
		out = append(out, s[st:i])
	}
	return out
}

func ocrFixDigitConfusions(s string) string {
	return strings.Map(func(r rune) rune {
		switch r {
		case 'O', 'o', 'D', 'Q', 'U':
			return '0'
		case 'I', 'i', 'l', '|', '!':
			return '1'
		case 'Z', 'z':
			return '2'
		case 'S', 's':
			return '5'
		case 'G':
			return '6'
		case 'T':
			return '7'
		case 'B':
			return '8'
		case 'A':
			return '4'
		}
		return r
	}, s)
}

func parseOCRDigitRun(run string) (int32, bool) {
	run = ocrFixDigitConfusions(run)
	if run == "" || len(run) > 6 {
		return 0, false
	}
	var v int32
	for i := 0; i < len(run); i++ {
		c := run[i]
		if c < '0' || c > '9' {
			return 0, false
		}
		v = v*10 + int32(c-'0')
	}
	if v < 0 || v > 32767 {
		return 0, false
	}
	return v, true
}

type ocrCoordVariant struct {
	name string
	img  *image.Gray
}

// ocrCoordinateVariants 生成正常/反色两份放大图：游戏坐标常见亮字暗底，
// 反色成暗字亮底往往更贴近 PP-OCRv6 的训练分布。
func ocrCoordinateVariants(src *image.Gray) []ocrCoordVariant {
	if src == nil || src.Bounds().Dx() <= 0 || src.Bounds().Dy() <= 0 {
		return nil
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	lo, hi := uint8(255), uint8(0)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			v := src.GrayAt(x, y).Y
			if v < lo {
				lo = v
			}
			if v > hi {
				hi = v
			}
		}
	}
	if int(hi)-int(lo) < 6 {
		return nil
	}
	scale := 3
	if w*scale > 1600 || h*scale > 400 {
		scale = 2
	}
	pad := 8
	stretched := image.NewGray(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			v := src.GrayAt(x, y).Y
			stretched.Pix[y*stretched.Stride+x] = uint8((int(v) - int(lo)) * 255 / (int(hi) - int(lo)))
		}
	}
	normal := ocrUpscaleGray(stretched, scale, pad, false)
	invert := ocrUpscaleGray(stretched, scale, pad, true)
	return []ocrCoordVariant{
		{name: "正常", img: normal},
		{name: "反色", img: invert},
	}
}

func ocrUpscaleGray(src *image.Gray, scale, pad int, invert bool) *image.Gray {
	if src == nil || scale < 1 {
		return nil
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	ow, oh := w*scale+pad*2, h*scale+pad*2
	dst := image.NewGray(image.Rect(0, 0, ow, oh))
	bg := uint8(0)
	if invert {
		bg = 255
	}
	for i := range dst.Pix {
		dst.Pix[i] = bg
	}
	for y := 0; y < h*scale; y++ {
		sy := y / scale
		for x := 0; x < w*scale; x++ {
			sx := x / scale
			v := src.GrayAt(b.Min.X+sx, b.Min.Y+sy).Y
			if invert {
				v = 255 - v
			}
			dst.Pix[(pad+y)*dst.Stride+pad+x] = v
		}
	}
	return dst
}
