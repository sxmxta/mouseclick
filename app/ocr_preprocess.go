package app

import (
	"fmt"
	"image"
	"image/draw"
	"math"
)

// PP-OCRv6 预处理：
//   - 检测：整图缩放到最长边不超过 MaxSideLen，并保证宽高为 32 的倍数；
//     BGR 通道按 ImageNet 均值/方差归一化，NCHW float32。
//   - 识别：裁剪行缩放到高 48，宽按比例且上限 RecMaxWidth；
//     BGR 通道按 (pixel/255 - 0.5) / 0.5 归一化，NCHW float32。

const (
	ocrDetAlign = 32
)

var (
	ocrDetMean = [3]float32{0.485, 0.456, 0.406}
	ocrDetStd  = [3]float32{0.229, 0.224, 0.225}
)

// ocrToRGBA 把任意 image.Image 规范成 bounds 从 (0,0) 开始、像素紧凑的 RGBA。
func ocrToRGBA(img image.Image) (*image.RGBA, error) {
	if img == nil {
		return nil, fmt.Errorf("OCR 输入图片为空")
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return nil, fmt.Errorf("OCR 输入图片尺寸为空：%dx%d", w, h)
	}
	if rgba, ok := img.(*image.RGBA); ok && b.Min.X == 0 && b.Min.Y == 0 &&
		rgba.Stride == w*4 && len(rgba.Pix) >= h*rgba.Stride {
		return rgba, nil
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(dst, dst.Bounds(), img, b.Min, draw.Src)
	return dst, nil
}

// ocrResizeRGBA 对 RGBA 做双线性缩放（半像素中心对齐，边界 clamp）。
func ocrResizeRGBA(src *image.RGBA, dstW, dstH int) *image.RGBA {
	srcW, srcH := src.Rect.Dx(), src.Rect.Dy()
	if dstW <= 0 {
		dstW = 1
	}
	if dstH <= 0 {
		dstH = 1
	}
	if dstW == srcW && dstH == srcH {
		return src
	}
	dst := image.NewRGBA(image.Rect(0, 0, dstW, dstH))
	sx := float64(srcW) / float64(dstW)
	sy := float64(srcH) / float64(dstH)

	x0s := make([]int, dstW)
	x1s := make([]int, dstW)
	fxs := make([]float32, dstW)
	for x := 0; x < dstW; x++ {
		fxPos := (float64(x)+0.5)*sx - 0.5
		x0 := int(math.Floor(fxPos))
		fx := float32(fxPos - float64(x0))
		if x0 < 0 {
			x0 = 0
			fx = 0
		}
		if x0 >= srcW {
			x0 = srcW - 1
			fx = 0
		}
		if fx < 0 {
			fx = 0
		}
		x1 := x0 + 1
		if x1 >= srcW {
			x1 = srcW - 1
		}
		x0s[x], x1s[x], fxs[x] = x0, x1, fx
	}

	for y := 0; y < dstH; y++ {
		fyPos := (float64(y)+0.5)*sy - 0.5
		y0 := int(math.Floor(fyPos))
		fy := float32(fyPos - float64(y0))
		if y0 < 0 {
			y0 = 0
			fy = 0
		}
		if y0 >= srcH {
			y0 = srcH - 1
			fy = 0
		}
		if fy < 0 {
			fy = 0
		}
		y1 := y0 + 1
		if y1 >= srcH {
			y1 = srcH - 1
		}

		row0 := src.Pix[y0*src.Stride:]
		row1 := src.Pix[y1*src.Stride:]
		outRow := dst.Pix[y*dst.Stride:]
		for x := 0; x < dstW; x++ {
			x0, x1, fx := x0s[x], x1s[x], fxs[x]
			w00 := (1 - fx) * (1 - fy)
			w10 := fx * (1 - fy)
			w01 := (1 - fx) * fy
			w11 := fx * fy
			o := x * 4
			p0 := x0 * 4
			p1 := x1 * 4
			for c := 0; c < 3; c++ {
				v := float32(row0[p0+c])*w00 +
					float32(row0[p1+c])*w10 +
					float32(row1[p0+c])*w01 +
					float32(row1[p1+c])*w11
				outRow[o+c] = uint8(v + 0.5)
			}
			outRow[o+3] = 255
		}
	}
	return dst
}

// ocrPrepareDetInput 生成检测模型输入张量 [1,3,rh,rw]。
// 缩放语义对齐 PaddleX DetResizeForTest（PP-OCRv6 limit_type=max, limit_side_len=MaxSideLen）：
// 仅当最长边超过上限时缩小，然后宽高各自取整到 32 的倍数（最小 32）。
func ocrPrepareDetInput(rgba *image.RGBA, maxSide int) (data []float32, rw, rh int, err error) {
	rgba, err = ocrToRGBA(rgba)
	if err != nil {
		return nil, 0, 0, err
	}
	srcW, srcH := rgba.Rect.Dx(), rgba.Rect.Dy()
	if maxSide <= 0 {
		maxSide = ocrDefaultMaxSideLen
	}
	ratio := 1.0
	if maxHOrW := ocrMaxInt(srcW, srcH); maxHOrW > maxSide {
		ratio = float64(maxSide) / float64(maxHOrW)
	}
	rw = int(math.Round(float64(srcW)*ratio/float64(ocrDetAlign))) * ocrDetAlign
	rh = int(math.Round(float64(srcH)*ratio/float64(ocrDetAlign))) * ocrDetAlign
	if rw < ocrDetAlign {
		rw = ocrDetAlign
	}
	if rh < ocrDetAlign {
		rh = ocrDetAlign
	}

	resized := ocrResizeRGBA(rgba, rw, rh)
	plane := rw * rh
	data = make([]float32, 3*plane)
	const scale = float32(1.0 / 255.0)
	for y := 0; y < rh; y++ {
		row := resized.Pix[y*resized.Stride:]
		for x := 0; x < rw; x++ {
			i := x * 4
			idx := y*rw + x
			// 输入按 BGR 通道顺序（与官方 DecodeImage img_mode: BGR 一致）；
			// 均值/方差按通道位置套用。
			b := float32(row[i+2])
			g := float32(row[i+1])
			r := float32(row[i+0])
			data[idx] = (b*scale - ocrDetMean[0]) / ocrDetStd[0]
			data[plane+idx] = (g*scale - ocrDetMean[1]) / ocrDetStd[1]
			data[2*plane+idx] = (r*scale - ocrDetMean[2]) / ocrDetStd[2]
		}
	}
	return data, rw, rh, nil
}

// ocrPrepareRecInput 生成识别模型输入张量 [1,3,48,w]，返回实际宽度 w。
func ocrPrepareRecInput(rgba *image.RGBA, maxWidth int) (data []float32, width int, err error) {
	rgba, err = ocrToRGBA(rgba)
	if err != nil {
		return nil, 0, err
	}
	srcW, srcH := rgba.Rect.Dx(), rgba.Rect.Dy()
	if maxWidth <= 0 {
		maxWidth = ocrDefaultRecMaxWidth
	}
	w := int(math.Ceil(float64(ocrRecHeight) * float64(srcW) / float64(srcH)))
	if w < 1 {
		w = 1
	}
	if w > maxWidth {
		w = maxWidth
	}
	resized := ocrResizeRGBA(rgba, w, ocrRecHeight)
	plane := w * ocrRecHeight
	data = make([]float32, 3*plane)
	const scale = float32(1.0 / 255.0)
	const mean = float32(0.5)
	const std = float32(0.5)
	for y := 0; y < ocrRecHeight; y++ {
		row := resized.Pix[y*resized.Stride:]
		for x := 0; x < w; x++ {
			i := x * 4
			idx := y*w + x
			b := float32(row[i+2]) * scale
			g := float32(row[i+1]) * scale
			r := float32(row[i+0]) * scale
			data[idx] = (b - mean) / std
			data[plane+idx] = (g - mean) / std
			data[2*plane+idx] = (r - mean) / std
		}
	}
	return data, w, nil
}
