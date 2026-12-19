package app

import (
	"image"
	"sort"
)

// OCR 检测后处理：DB 概率图 -> 二值化 -> 8 连通域 -> 外接框 -> 同行合并 ->
// 置信度/最小边过滤 -> unclip -> 映射回原图坐标。

// ocrBox 是图像坐标系里的轴对齐矩形，Max 为开区间（与 image.Rectangle 一致）。
type ocrBox struct {
	MinX, MinY int
	MaxX, MaxY int
}

func (b ocrBox) width() int  { return b.MaxX - b.MinX }
func (b ocrBox) height() int { return b.MaxY - b.MinY }

func ocrMinInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func ocrMaxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func ocrClampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// ocrExtractBoxes 对概率图做阈值二值化并提取文本候选框。
// 返回的坐标位于概率图（模型输出）坐标空间。
func ocrExtractBoxes(prob []float32, h, w int, thresh float32, minArea int) []ocrBox {
	if h <= 0 || w <= 0 || len(prob) < h*w {
		return nil
	}
	bin := make([]uint8, h*w)
	for y := 0; y < h; y++ {
		row := prob[y*w : (y+1)*w]
		out := bin[y*w : (y+1)*w]
		for x, v := range row {
			if v > thresh {
				out[x] = 1
			}
		}
	}

	labels, n := ocrCCL(bin, w, h)
	if n == 0 {
		return nil
	}

	minX := make([]int, n+1)
	minY := make([]int, n+1)
	maxX := make([]int, n+1)
	maxY := make([]int, n+1)
	for i := 1; i <= n; i++ {
		minX[i] = w
		minY[i] = h
		maxX[i] = -1
		maxY[i] = -1
	}
	for i, lb := range labels {
		if lb == 0 {
			continue
		}
		x := i % w
		y := i / w
		if x < minX[lb] {
			minX[lb] = x
		}
		if y < minY[lb] {
			minY[lb] = y
		}
		if x > maxX[lb] {
			maxX[lb] = x
		}
		if y > maxY[lb] {
			maxY[lb] = y
		}
	}

	out := make([]ocrBox, 0, n)
	for i := 1; i <= n; i++ {
		if maxX[i] < minX[i] || maxY[i] < minY[i] {
			continue
		}
		b := ocrBox{MinX: minX[i], MinY: minY[i], MaxX: maxX[i] + 1, MaxY: maxY[i] + 1}
		if minArea > 0 && b.width()*b.height() < minArea {
			continue
		}
		out = append(out, b)
	}
	return ocrMergeLineBoxes(out)
}

// ocrMergeLineBoxes 合并属于同一视觉文本行的相邻框：
// 垂直重叠达到较矮框的一半（及以上），且水平间隙不超过较矮框高度。
// 这样同行被概率图切开的菜名/价格会合并，但不同列不会连在一起。
func ocrMergeLineBoxes(boxes []ocrBox) []ocrBox {
	if len(boxes) < 2 {
		return boxes
	}
	changed := true
	for changed {
		changed = false
		for i := 0; i < len(boxes); i++ {
			for j := i + 1; j < len(boxes); j++ {
				if ocrSameLine(boxes[i], boxes[j]) {
					boxes[i] = ocrUnionBox(boxes[i], boxes[j])
					boxes = append(boxes[:j], boxes[j+1:]...)
					changed = true
					j--
				}
			}
		}
	}
	return boxes
}

func ocrSameLine(a, b ocrBox) bool {
	overlapY := ocrMinInt(a.MaxY, b.MaxY) - ocrMaxInt(a.MinY, b.MinY)
	shorter := ocrMinInt(a.height(), b.height())
	if overlapY*2 < shorter {
		return false
	}
	gap := 0
	switch {
	case b.MinX > a.MaxX:
		gap = b.MinX - a.MaxX
	case a.MinX > b.MaxX:
		gap = a.MinX - b.MaxX
	}
	maxGap := ocrMinInt(a.height(), b.height())
	return gap <= maxGap
}

func ocrUnionBox(a, b ocrBox) ocrBox {
	return ocrBox{
		MinX: ocrMinInt(a.MinX, b.MinX),
		MinY: ocrMinInt(a.MinY, b.MinY),
		MaxX: ocrMaxInt(a.MaxX, b.MaxX),
		MaxY: ocrMaxInt(a.MaxY, b.MaxY),
	}
}

// ocrCCL 对 0/1 二值图做 8 连通域标记（两遍扫描 + 并查集）。
// 返回紧凑编号后的标签图（0 为背景）和连通域数量。
func ocrCCL(bin []uint8, w, h int) ([]int32, int) {
	labels := make([]int32, w*h)
	parent := []int32{0} // 1-based：parent[label]
	nextLabel := int32(1)

	find := func(l int32) int32 {
		for parent[l] != l {
			parent[l] = parent[parent[l]]
			l = parent[l]
		}
		return l
	}
	union := func(a, b int32) {
		ra, rb := find(a), find(b)
		if ra == rb {
			return
		}
		if ra < rb {
			parent[rb] = ra
		} else {
			parent[ra] = rb
		}
	}

	for y := 0; y < h; y++ {
		rowOff := y * w
		for x := 0; x < w; x++ {
			if bin[rowOff+x] == 0 {
				continue
			}
			var ns [4]int32
			n := 0
			if x > 0 {
				if l := labels[rowOff+x-1]; l > 0 {
					ns[n] = l
					n++
				}
			}
			if y > 0 {
				top := rowOff - w
				if x > 0 {
					if l := labels[top+x-1]; l > 0 {
						ns[n] = l
						n++
					}
				}
				if l := labels[top+x]; l > 0 {
					ns[n] = l
					n++
				}
				if x+1 < w {
					if l := labels[top+x+1]; l > 0 {
						ns[n] = l
						n++
					}
				}
			}
			if n == 0 {
				labels[rowOff+x] = nextLabel
				parent = append(parent, nextLabel)
				nextLabel++
				continue
			}
			minL := ns[0]
			for k := 1; k < n; k++ {
				if ns[k] < minL {
					minL = ns[k]
				}
			}
			labels[rowOff+x] = minL
			for k := 0; k < n; k++ {
				union(minL, ns[k])
			}
		}
	}

	remap := make(map[int32]int32)
	var k int32
	for i, l := range labels {
		if l == 0 {
			continue
		}
		r := find(l)
		id, ok := remap[r]
		if !ok {
			k++
			id = k
			remap[r] = id
		}
		labels[i] = id
	}
	return labels, int(k)
}

// ocrFilterBoxes 在 unclip 之前，按最小边和框内平均概率过滤候选框。
func ocrFilterBoxes(prob []float32, probW int, boxes []ocrBox, minSide int, boxThresh float32) []ocrBox {
	if len(boxes) == 0 {
		return boxes
	}
	out := boxes[:0]
	for _, b := range boxes {
		if minSide > 0 && ocrMinInt(b.width(), b.height()) < minSide {
			continue
		}
		if boxThresh > 0 {
			var sum float32
			var count int
			for y := b.MinY; y < b.MaxY; y++ {
				row := y * probW
				for x := b.MinX; x < b.MaxX; x++ {
					sum += prob[row+x]
					count++
				}
			}
			if count == 0 || sum/float32(count) < boxThresh {
				continue
			}
		}
		out = append(out, b)
	}
	return out
}

// ocrUnclipBox 按 DB 的 unclip 公式 d = area * ratio / perimeter 向四周扩张（至少 1 像素）。
func ocrUnclipBox(b ocrBox, ratio float32) ocrBox {
	w, h := b.width(), b.height()
	perimeter := 2 * (w + h)
	if perimeter == 0 {
		return b
	}
	d := int(float32(w*h)*ratio/float32(perimeter) + 0.5)
	if d < 1 {
		d = 1
	}
	return ocrBox{MinX: b.MinX - d, MinY: b.MinY - d, MaxX: b.MaxX + d, MaxY: b.MaxY + d}
}

// ocrScaleBoxesToOriginal 把概率图坐标里的框映射到原图坐标（sx/sy 为原图像素/输出像素），
// 并裁剪到图像范围内。
func ocrScaleBoxesToOriginal(boxes []ocrBox, sx, sy float64, srcW, srcH int) {
	for i := range boxes {
		b := &boxes[i]
		b.MinX = int(float64(b.MinX)*sx + 0.5)
		b.MinY = int(float64(b.MinY)*sy + 0.5)
		b.MaxX = int(float64(b.MaxX)*sx + 0.5)
		b.MaxY = int(float64(b.MaxY)*sy + 0.5)
		b.MinX = ocrClampInt(b.MinX, 0, srcW)
		b.MinY = ocrClampInt(b.MinY, 0, srcH)
		b.MaxX = ocrClampInt(b.MaxX, 0, srcW)
		b.MaxY = ocrClampInt(b.MaxY, 0, srcH)
	}
}

// ocrSortBoxes 按阅读顺序排序：先从上到下分行（中心 Y 相差半个平均行高以内视为同行），
// 同行内从左到右。使用稳定排序保证结果稳定。
func ocrSortBoxes(boxes []ocrBox) {
	if len(boxes) < 2 {
		return
	}
	totalH := 0
	for _, b := range boxes {
		totalH += b.height()
	}
	tol := totalH / len(boxes) / 2
	if tol < 1 {
		tol = 1
	}
	sort.SliceStable(boxes, func(i, j int) bool {
		a, b := boxes[i], boxes[j]
		ca := (a.MinY + a.MaxY) / 2
		cb := (b.MinY + b.MaxY) / 2
		diff := ca - cb
		if diff > tol || diff < -tol {
			return ca < cb
		}
		return a.MinX < b.MinX
	})
}

// ocrCropRGBA 从紧凑 RGBA 图像中裁出框内区域，返回新的紧凑 RGBA。
func ocrCropRGBA(src *image.RGBA, b ocrBox) *image.RGBA {
	if src == nil {
		return nil
	}
	srcW, srcH := src.Rect.Dx(), src.Rect.Dy()
	x0 := ocrClampInt(b.MinX, 0, srcW)
	y0 := ocrClampInt(b.MinY, 0, srcH)
	x1 := ocrClampInt(b.MaxX, 0, srcW)
	y1 := ocrClampInt(b.MaxY, 0, srcH)
	w, h := x1-x0, y1-y0
	if w < 1 || h < 1 {
		return nil
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		srcOff := (y0+y)*src.Stride + x0*4
		dstOff := y * dst.Stride
		copy(dst.Pix[dstOff:dstOff+w*4], src.Pix[srcOff:srcOff+w*4])
	}
	return dst
}
