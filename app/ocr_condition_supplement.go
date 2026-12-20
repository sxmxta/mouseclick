package app

import (
	"image"
	"image/draw"
	"strings"
)

// ocrSupplementVisualLines 给“属性出现但整行没有数值 token”的视觉行补扫一次：
// 检测模型偶尔会漏掉很小的数值框（尤其是 1~2 位数字），此时用识别模型直接读
// 该行行带通常仍能读出数值。补扫出的数值只追加到视觉行的 token 列表，
// 不改变原文本/坐标，避免影响属性匹配与界面展示。
func ocrSupplementVisualLines(img image.Image, lines []ocrVisualLine, rules []ocrConditionRule, recognize ocrLineRecognizeFunc) []ocrVisualLine {
	if recognize == nil || img == nil || len(lines) == 0 || len(rules) == 0 {
		return lines
	}
	keys := make(map[string]bool, len(rules))
	for _, rule := range rules {
		if key := compactOCRText(rule.Attribute); key != "" {
			keys[key] = true
		}
	}
	if len(keys) == 0 {
		return lines
	}
	bounds := img.Bounds()
	for i := range lines {
		ln := &lines[i]
		if len(ln.Tokens) > 0 || ln.Box.Empty() {
			continue
		}
		text := compactOCRText(ln.Text)
		hit := false
		for key := range keys {
			if strings.Contains(text, key) {
				hit = true
				break
			}
		}
		if !hit {
			continue
		}
		band := image.Rect(bounds.Min.X, ln.Box.Min.Y-1, bounds.Max.X, ln.Box.Max.Y+1).Intersect(bounds)
		if band.Empty() {
			continue
		}
		rec, err := recognize(ocrCropImageGray(img, band))
		if err != nil {
			continue
		}
		runes := []rune(normalizeOCRText(rec.Text))
		toks := ocrScanNumericTokens(runes)
		toks = ocrMergeSplitNumericTokens(runes, toks)
		if len(toks) == 0 {
			continue
		}
		// 把补扫出的数值追加到视觉行文本末尾，让 token 坐标、界面核对结果
		// 与规则评估保持一致；属性匹配仍使用原文本，不受影响。
		text2 := ln.Text
		for _, tok := range toks {
			if tok.Start < 0 || tok.End > len(runes) || tok.End <= tok.Start {
				continue
			}
			rawRunes := runes[tok.Start:tok.End]
			text2 += " " + string(rawRunes)
			start := len([]rune(text2)) - len(rawRunes)
			tok.Start = start
			tok.End = start + len(rawRunes)
			tok.Box = band
			ln.Tokens = append(ln.Tokens, tok)
			ln.Segments = append(ln.Segments, ocrLineSegment{Start: start, End: tok.End, Box: band})
		}
		ln.Text = text2
	}
	return lines
}

// ocrCropImageGray 把任意图片的指定矩形裁成灰度图，供单行识别补扫使用。
func ocrCropImageGray(img image.Image, r image.Rectangle) *image.Gray {
	r = r.Intersect(img.Bounds())
	if r.Empty() {
		return image.NewGray(image.Rect(0, 0, 1, 1))
	}
	gray := image.NewGray(image.Rect(0, 0, r.Dx(), r.Dy()))
	draw.Draw(gray, gray.Bounds(), img, r.Min, draw.Src)
	return gray
}
