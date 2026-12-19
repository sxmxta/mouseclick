package app

import (
	"fmt"
	"math"
)

// ocrDecodeCTC 对识别模型的原始输出做贪心 CTC 解码。
// logits 按行主序排列，共 seqLen*classCount 个 float32。
// 返回识别文本与输出字符平均置信度。
func ocrDecodeCTC(logits []float32, seqLen, classCount int, dict *ocrDict) (string, float32, error) {
	if dict == nil {
		return "", 0, fmt.Errorf("OCR 字典未加载")
	}
	if err := dict.Validate(classCount); err != nil {
		return "", 0, err
	}
	if seqLen <= 0 || classCount <= 0 {
		return "", 0, nil
	}
	if len(logits) < seqLen*classCount {
		seqLen = len(logits) / classCount
	}
	if seqLen <= 0 {
		return "", 0, nil
	}

	var sb []rune
	var scoreSum float32
	scoreCount := 0
	prev := -1
	var probs []float32
	var tmp []float32

	for t := 0; t < seqLen; t++ {
		row := logits[t*classCount : (t+1)*classCount]
		if ocrLooksLikeProbabilities(row) {
			probs = row
		} else {
			if cap(tmp) < classCount {
				tmp = make([]float32, classCount)
			}
			tmp = tmp[:classCount]
			ocrSoftmaxInto(tmp, row)
			probs = tmp
		}
		best, bestP := ocrArgmax(probs)
		if best == 0 {
			// blank：清空重复记忆，使 blank 两侧相同字符都能保留。
			prev = -1
			continue
		}
		if best == prev {
			continue
		}
		prev = best
		ch, ok := dict.At(best)
		if !ok {
			continue
		}
		sb = append(sb, ch)
		scoreSum += bestP
		scoreCount++
	}

	var score float32
	if scoreCount > 0 {
		score = scoreSum / float32(scoreCount)
	}
	return string(sb), score, nil
}

func ocrArgmax(row []float32) (int, float32) {
	best := 0
	bestP := float32(math.Inf(-1))
	for i, v := range row {
		if v > bestP {
			bestP = v
			best = i
		}
	}
	return best, bestP
}

// ocrLooksLikeProbabilities 判断一行输出是否已经是 softmax 概率分布。
func ocrLooksLikeProbabilities(row []float32) bool {
	var sum float32
	for _, v := range row {
		if v < 0 || v > 1 {
			return false
		}
		sum += v
	}
	return sum > 0.99 && sum < 1.01
}

func ocrSoftmaxInto(dst, row []float32) {
	var maxV float32 = float32(math.Inf(-1))
	for _, v := range row {
		if v > maxV {
			maxV = v
		}
	}
	var sum float32
	for i, v := range row {
		e := float32(math.Exp(float64(v - maxV)))
		dst[i] = e
		sum += e
	}
	if sum == 0 {
		for i := range dst {
			dst[i] = 0
		}
		return
	}
	for i := range dst {
		dst[i] /= sum
	}
}
