package app

import (
	"fmt"
	"image"
	"math"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

// ---------- OCR 文本归一化、视觉行重建与属性-数值提取 ----------

// ocrNumber 是解析后的数值：Percent 仅表示原文本是否带 %，比较时按数值大小归一化。
type ocrNumber struct {
	Value   float64
	Percent bool
	Raw     string
}

// ocrTextBox 是归一化后的单个 OCR 文本框，用于去重与视觉行重建。
type ocrTextBox struct {
	Text  string
	Score float32
	Box   image.Rectangle
}

// ocrLineSegment 记录视觉行里某个 OCR 框在拼接文本中的 rune 范围，用于把
// 属性/数值位置映射回屏幕坐标（跨行补偿判定）。
type ocrLineSegment struct {
	Start int
	End   int
	Box   image.Rectangle
}

// ocrNumericToken 是视觉行文本中的一个数值 token（rune 范围、数值和所在框）。
type ocrNumericToken struct {
	Start  int
	End    int
	Number ocrNumber
	Raw    string
	Box    image.Rectangle
}

// ocrVisualLine 是按纵向位置聚类并从左到右拼接后的视觉行。
type ocrVisualLine struct {
	Index    int
	Text     string
	Box      image.Rectangle
	Segments []ocrLineSegment
	Tokens   []ocrNumericToken
}

// ocrConditionCandidate 是一条规则在某张图里找到的「属性出现位置 + 数值」候选实例。
type ocrConditionCandidate struct {
	Instance   string
	Line       int // 属性所在视觉行（0 起）
	AttrStart  int
	AttrEnd    int
	ValueLine  int // 数值所在视觉行（0 起）
	ValueStart int
	ValueEnd   int
	Number     ocrNumber
	CrossLine  bool
}

// normalizeOCRText 统一全角 ASCII、全角空格、中文冒号与全角/特殊正负号/百分号。
func normalizeOCRText(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch {
		case r == '\u3000':
			r = ' '
		case r >= 0xFF01 && r <= 0xFF5E:
			r -= 0xFEE0
		case r == '：':
			r = ':'
		case r == '＋':
			r = '+'
		case r == '－' || r == '−' || r == '﹣' || r == '—' || r == '–':
			r = '-'
		case r == '％':
			r = '%'
		}
		b.WriteRune(r)
	}
	return b.String()
}

// compactOCRText 归一化并去掉所有空白；匹配时忽略 OCR 在汉字/数字之间插入的空格。
func compactOCRText(s string) string {
	s = normalizeOCRText(s)
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if !unicode.IsSpace(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// parseOCRNumber 解析期望值或 OCR 数值：支持整数、小数、正负号与尾随 %。
func parseOCRNumber(s string) (ocrNumber, error) {
	raw := compactOCRText(s)
	if raw == "" {
		return ocrNumber{}, fmt.Errorf("数值为空")
	}
	runes := []rune(raw)
	i := 0
	if runes[i] == '+' || runes[i] == '-' {
		i++
	}
	digits := 0
	for i < len(runes) && unicode.IsDigit(runes[i]) {
		i++
		digits++
	}
	if i < len(runes) && runes[i] == '.' {
		if i+1 >= len(runes) || !unicode.IsDigit(runes[i+1]) {
			return ocrNumber{}, fmt.Errorf("小数点后缺少数字")
		}
		i++
		for i < len(runes) && unicode.IsDigit(runes[i]) {
			i++
			digits++
		}
	}
	if digits == 0 {
		return ocrNumber{}, fmt.Errorf("没有数字")
	}
	percent := false
	if i < len(runes) && runes[i] == '%' {
		percent = true
		i++
	}
	if i != len(runes) {
		return ocrNumber{}, fmt.Errorf("包含无法识别的内容")
	}
	core := raw
	if percent {
		core = strings.TrimSuffix(core, "%")
	}
	v, err := strconv.ParseFloat(core, 64)
	if err != nil {
		return ocrNumber{}, fmt.Errorf("解析失败")
	}
	return ocrNumber{Value: v, Percent: percent, Raw: raw}, nil
}

func ocrNumberDisplay(n ocrNumber) string {
	s := strconv.FormatFloat(n.Value, 'f', -1, 64)
	if n.Percent {
		s += "%"
	}
	return s
}

// ocrTokenEnd 尝试从 start 开始识别一个数值 token，返回结束位置（不含）与是否成功。
func ocrTokenEnd(runes []rune, start int) (int, bool) {
	if start >= len(runes) {
		return 0, false
	}
	i := start
	if runes[i] == '+' || runes[i] == '-' {
		if i > 0 {
			prev := runes[i-1]
			if unicode.IsDigit(prev) || prev == '%' || prev == '.' {
				return 0, false
			}
		}
		i++
	}
	digits := 0
	for i < len(runes) && unicode.IsDigit(runes[i]) {
		i++
		digits++
	}
	if i < len(runes) && runes[i] == '.' && i+1 < len(runes) && unicode.IsDigit(runes[i+1]) {
		i++
		for i < len(runes) && unicode.IsDigit(runes[i]) {
			i++
			digits++
		}
	}
	if digits == 0 {
		return 0, false
	}
	end := i
	if i < len(runes) && runes[i] == '%' {
		i++
		end = i
	}
	return end, true
}

func ocrScanNumericTokens(runes []rune) []ocrNumericToken {
	var out []ocrNumericToken
	for i := 0; i < len(runes); {
		end, ok := ocrTokenEnd(runes, i)
		if !ok {
			i++
			continue
		}
		raw := string(runes[i:end])
		num, err := parseOCRNumber(raw)
		if err != nil {
			i = end
			continue
		}
		out = append(out, ocrNumericToken{Start: i, End: end, Number: num, Raw: raw})
		i = end
	}
	return out
}

func ocrRectArea(r image.Rectangle) int64 {
	if r.Empty() {
		return 0
	}
	return int64(r.Dx()) * int64(r.Dy())
}

// ocrBoxesDuplicate 高度重叠或包含的 OCR 框视为重复识别框。
func ocrBoxesDuplicate(a, b image.Rectangle) bool {
	aa, ab := ocrRectArea(a), ocrRectArea(b)
	if aa <= 0 || ab <= 0 {
		return false
	}
	inter := a.Intersect(b)
	ia := ocrRectArea(inter)
	if ia <= 0 {
		return false
	}
	minArea := aa
	if ab < minArea {
		minArea = ab
	}
	if ia*5 >= minArea*4 { // 交叠占较小框 80% 以上
		return true
	}
	iou := float64(ia) / float64(aa+ab-ia)
	return iou >= 0.5
}

func ocrRuneLen(s string) int {
	return len([]rune(s))
}

// ocrDedupBoxes 过滤空文本并对高度重叠的重复框去重；保留置信度更高/文本更长的框。
// 框文本只做归一化与去首尾空白，保留内部空白供视觉行拼接时判断边界。
func ocrDedupBoxes(lines []OCRLine) []ocrTextBox {
	boxes := make([]ocrTextBox, 0, len(lines))
	for _, ln := range lines {
		raw := normalizeOCRText(ln.Text)
		text := strings.TrimSpace(raw)
		if strings.TrimSpace(compactOCRText(raw)) == "" {
			continue
		}
		box := ln.Box.Canon()
		boxes = append(boxes, ocrTextBox{Text: text, Score: ln.Score, Box: box})
	}
	sort.SliceStable(boxes, func(i, j int) bool {
		if boxes[i].Score != boxes[j].Score {
			return boxes[i].Score > boxes[j].Score
		}
		li, lj := ocrRuneLen(compactOCRText(boxes[i].Text)), ocrRuneLen(compactOCRText(boxes[j].Text))
		if li != lj {
			return li > lj
		}
		if boxes[i].Box.Min.Y != boxes[j].Box.Min.Y {
			return boxes[i].Box.Min.Y < boxes[j].Box.Min.Y
		}
		return boxes[i].Box.Min.X < boxes[j].Box.Min.X
	})
	kept := make([]ocrTextBox, 0, len(boxes))
	for _, b := range boxes {
		dup := false
		for _, k := range kept {
			if ocrBoxesDuplicate(b.Box, k.Box) {
				dup = true
				break
			}
		}
		if !dup {
			kept = append(kept, b)
		}
	}
	return kept
}

// ocrBoxIsNumeric 判断单个 OCR 框归一化后是否整体就是一个数值 token。
func ocrBoxIsNumeric(text string) bool {
	runes := []rune(compactOCRText(text))
	if len(runes) == 0 {
		return false
	}
	end, ok := ocrTokenEnd(runes, 0)
	if !ok || end != len(runes) {
		return false
	}
	_, err := parseOCRNumber(string(runes))
	return err == nil
}

func ocrBoxesHorizAdjacent(a, b image.Rectangle) bool {
	gap := b.Min.X - a.Max.X
	h := ocrMinInt(a.Dy(), b.Dy())
	if h <= 0 {
		h = 1
	}
	limit := h / 3
	if limit < 2 {
		limit = 2
	}
	return gap <= limit
}

// ocrNeedsBoxSpace 判断同一视觉行里相邻两个框之间是否需要补一个空格：
// 紧邻的纯数字框直接拼接（如 "12"+"7" → "127"）；分隔符边界直接拼接；
// 其余情况补空格，避免不同框的文字/数值粘连后被误解析。
func ocrNeedsBoxSpace(prev, cur ocrTextBox) bool {
	p := []rune(prev.Text)
	c := []rune(cur.Text)
	if len(p) == 0 || len(c) == 0 {
		return false
	}
	if unicode.IsSpace(p[len(p)-1]) || unicode.IsSpace(c[0]) {
		return false
	}
	if ocrValueSeparator(p[len(p)-1]) || ocrValueSeparator(c[0]) {
		return false
	}
	if ocrBoxIsNumeric(prev.Text) && ocrBoxIsNumeric(cur.Text) {
		return !ocrBoxesHorizAdjacent(prev.Box, cur.Box)
	}
	return true
}

func ocrBoxesSameRow(a, b image.Rectangle) bool {
	ha, hb := a.Dy(), b.Dy()
	if ha <= 0 {
		ha = 1
	}
	if hb <= 0 {
		hb = 1
	}
	minH := ha
	if hb < minH {
		minH = hb
	}
	overlapY := ocrMinInt(a.Max.Y, b.Max.Y) - ocrMaxInt(a.Min.Y, b.Min.Y)
	if overlapY > 0 && overlapY*2 >= minH {
		return true
	}
	ca := float64(a.Min.Y+a.Max.Y) / 2
	cb := float64(b.Min.Y+b.Max.Y) / 2
	return math.Abs(ca-cb) < float64(minH)/2
}

func ocrUnionRect(a, b image.Rectangle) image.Rectangle {
	if a.Empty() {
		return b
	}
	if b.Empty() {
		return a
	}
	return image.Rect(
		ocrMinInt(a.Min.X, b.Min.X),
		ocrMinInt(a.Min.Y, b.Min.Y),
		ocrMaxInt(a.Max.X, b.Max.X),
		ocrMaxInt(a.Max.Y, b.Max.Y),
	)
}

func ocrBoxRangeBox(line ocrVisualLine, start, end int) image.Rectangle {
	var box image.Rectangle
	for _, seg := range line.Segments {
		if seg.Start < end && seg.End > start {
			box = ocrUnionRect(box, seg.Box)
		}
	}
	if box.Empty() {
		return line.Box
	}
	return box
}

// ocrBuildVisualLines 从 OCR 原始行重建视觉行：去重 -> 纵向聚类 -> 行内按 x 拼接 -> 扫描数值 token。
func ocrBuildVisualLines(raw []OCRLine) []ocrVisualLine {
	boxes := ocrDedupBoxes(raw)
	if len(boxes) == 0 {
		return nil
	}

	parent := make([]int, len(boxes))
	for i := range parent {
		parent[i] = i
	}
	var find func(int) int
	find = func(x int) int {
		for parent[x] != x {
			parent[x] = parent[parent[x]]
			x = parent[x]
		}
		return x
	}
	union := func(a, b int) {
		ra, rb := find(a), find(b)
		if ra != rb {
			parent[rb] = ra
		}
	}
	for i := 0; i < len(boxes); i++ {
		for j := i + 1; j < len(boxes); j++ {
			if ocrBoxesSameRow(boxes[i].Box, boxes[j].Box) {
				union(i, j)
			}
		}
	}
	groups := map[int][]ocrTextBox{}
	rootOrder := make([]int, 0)
	for i, b := range boxes {
		r := find(i)
		if _, ok := groups[r]; !ok {
			rootOrder = append(rootOrder, r)
		}
		groups[r] = append(groups[r], b)
	}

	lines := make([]ocrVisualLine, 0, len(rootOrder))
	for _, root := range rootOrder {
		items := groups[root]
		sort.SliceStable(items, func(i, j int) bool {
			if items[i].Box.Min.X != items[j].Box.Min.X {
				return items[i].Box.Min.X < items[j].Box.Min.X
			}
			return items[i].Box.Min.Y < items[j].Box.Min.Y
		})
		var sb strings.Builder
		var segs []ocrLineSegment
		var box image.Rectangle
		pos := 0
		for i, it := range items {
			if i > 0 && ocrNeedsBoxSpace(items[i-1], it) {
				sb.WriteRune(' ')
				pos++
			}
			runes := []rune(it.Text)
			start := pos
			pos += len(runes)
			sb.WriteString(it.Text)
			segs = append(segs, ocrLineSegment{Start: start, End: pos, Box: it.Box})
			box = ocrUnionRect(box, it.Box)
		}
		text := sb.String()
		lineRunes := []rune(text)
		toks := ocrScanNumericTokens(lineRunes)
		for i := range toks {
			toks[i].Box = ocrBoxRangeBox(ocrVisualLine{Box: box, Segments: segs}, toks[i].Start, toks[i].End)
		}
		lines = append(lines, ocrVisualLine{
			Text:     text,
			Box:      box,
			Segments: segs,
			Tokens:   toks,
		})
	}
	sort.SliceStable(lines, func(i, j int) bool {
		if lines[i].Box.Min.Y != lines[j].Box.Min.Y {
			return lines[i].Box.Min.Y < lines[j].Box.Min.Y
		}
		return lines[i].Box.Min.X < lines[j].Box.Min.X
	})
	for i := range lines {
		lines[i].Index = i
	}
	return lines
}

func ocrValueSeparator(r rune) bool {
	if unicode.IsSpace(r) {
		return true
	}
	switch r {
	case ':', '-', '+', '_', '=', '|', '/', '\\', '·', '•', '、', ',', '，', ';', '；':
		return true
	}
	return false
}

func ocrAllSeparators(runes []rune) bool {
	for _, r := range runes {
		if !ocrValueSeparator(r) {
			return false
		}
	}
	return true
}

// ocrOnlyValueNoise 判断一段文本是否只由空白、标点、图标等非文字/非数字内容组成。
// 精确匹配用它检查「属性名前」和「属性名与数值之间」：允许 OCR 混入随机符号干扰，
// 但不允许再出现其它文字或数字，避免把「攻击速度」误当成「攻击」。
func ocrOnlyValueNoise(runes []rune) bool {
	for _, r := range runes {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return false
		}
	}
	return true
}

func ocrSameRunes(a, b []rune) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func ocrLinesVerticalNeighbor(cur, next ocrVisualLine) bool {
	h1, h2 := float64(cur.Box.Dy()), float64(next.Box.Dy())
	if h1 <= 0 {
		h1 = 1
	}
	if h2 <= 0 {
		h2 = 1
	}
	h := h1
	if h2 > h {
		h = h2
	}
	c1 := float64(cur.Box.Min.Y+cur.Box.Max.Y) / 2
	c2 := float64(next.Box.Min.Y+next.Box.Max.Y) / 2
	dy := c2 - c1
	if dy <= 0 || dy > 2.0*h {
		return false
	}
	gap := float64(next.Box.Min.Y - cur.Box.Max.Y)
	return gap <= 1.5*h
}

func ocrCrossValueNear(attrBox, tokBox image.Rectangle) bool {
	if attrBox.Empty() || tokBox.Empty() {
		return true
	}
	h := attrBox.Dy()
	if h <= 0 {
		h = tokBox.Dy()
	}
	if h <= 0 {
		h = 16
	}
	if tokBox.Max.X < attrBox.Min.X {
		return false
	}
	gap := tokBox.Min.X - attrBox.Max.X
	maxGap := 3 * h
	if maxGap < 60 {
		maxGap = 60
	}
	return gap <= maxGap
}

// ocrLineCompactWithIndex 去掉行文本中的空白，返回紧凑 rune 序列以及
// 每个紧凑位置对应的原始 rune 起始索引；idx 末尾追加 len(origRunes) 作为哨兵。
func ocrLineCompactWithIndex(s string) (compact []rune, idx []int) {
	orig := []rune(s)
	idx = make([]int, 0, len(orig)+1)
	for i, r := range orig {
		if unicode.IsSpace(r) {
			continue
		}
		compact = append(compact, r)
		idx = append(idx, i)
	}
	idx = append(idx, len(orig))
	return compact, idx
}

// ocrFindAttributeCandidates 按一条规则提取所有候选实例（属性名 + 右侧第一个数值，必要时下一行补偿一次）。
// 属性匹配忽略 OCR 文本中的空白，并映射回原始行位置用于分隔符校验与坐标定位。
func ocrFindAttributeCandidates(rule ocrConditionRule, lines []ocrVisualLine) []ocrConditionCandidate {
	rule = rule.normalized()
	attrRunes := []rune(compactOCRText(rule.Attribute))
	if len(attrRunes) == 0 {
		return nil
	}
	exact := rule.Match == ocrCondMatchExact
	var out []ocrConditionCandidate

	for li, line := range lines {
		lineRunes := []rune(line.Text)
		compact, idx := ocrLineCompactWithIndex(line.Text)
		if len(compact) < len(attrRunes) {
			continue
		}
		for co := 0; co+len(attrRunes) <= len(compact); {
			if !ocrSameRunes(compact[co:co+len(attrRunes)], attrRunes) {
				co++
				continue
			}
			origStart := idx[co]
			origEnd := idx[co+len(attrRunes)-1] + 1
			if exact && !ocrOnlyValueNoise(lineRunes[:origStart]) {
				co += len(attrRunes)
				continue
			}
			attrBox := ocrBoxRangeBox(line, origStart, origEnd)
			var firstTok *ocrNumericToken
			for ti := range line.Tokens {
				if line.Tokens[ti].Start >= origEnd {
					firstTok = &line.Tokens[ti]
					break
				}
			}
			if firstTok != nil {
				if exact && !ocrOnlyValueNoise(lineRunes[origEnd:firstTok.Start]) {
					co += len(attrRunes)
					continue
				}
				out = append(out, ocrConditionCandidate{
					Instance:   fmt.Sprintf("l%d-a%d-v%d:%d", li, origStart, li, firstTok.Start),
					Line:       li,
					AttrStart:  origStart,
					AttrEnd:    origEnd,
					ValueLine:  li,
					ValueStart: firstTok.Start,
					ValueEnd:   firstTok.End,
					Number:     firstTok.Number,
				})
				co += len(attrRunes)
				continue
			}
			// 本行属性右侧没有数值：允许向下一视觉行补偿一次。
			if exact && !ocrOnlyValueNoise(lineRunes[origEnd:]) {
				co += len(attrRunes)
				continue
			}
			if li+1 < len(lines) && ocrLinesVerticalNeighbor(line, lines[li+1]) {
				next := lines[li+1]
				for _, tok := range next.Tokens {
					if !ocrCrossValueNear(attrBox, tok.Box) {
						continue
					}
					out = append(out, ocrConditionCandidate{
						Instance:   fmt.Sprintf("l%d-a%d-v%d:%d", li, origStart, li+1, tok.Start),
						Line:       li,
						AttrStart:  origStart,
						AttrEnd:    origEnd,
						ValueLine:  li + 1,
						ValueStart: tok.Start,
						ValueEnd:   tok.End,
						Number:     tok.Number,
						CrossLine:  true,
					})
					break
				}
			}
			co += len(attrRunes)
		}
	}
	return out
}

// 供测试与界面展示使用的辅助函数。

func ocrVisualLinesText(lines []ocrVisualLine) []string {
	out := make([]string, 0, len(lines))
	for _, ln := range lines {
		out = append(out, ln.Text)
	}
	return out
}
