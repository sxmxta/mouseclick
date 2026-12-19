package app

import (
	"bufio"
	"fmt"
	"os"
	"strings"
)

// ocrDict 是 PP-OCRv6 字符字典，类别布局遵循 PaddleOCR CTC：
// 0 = blank，1..Len() = 字典字符，Len()+1 = 空格（use_space_char=true）。
type ocrDict struct {
	chars []rune
}

// ocrLoadDictBytes 从 "每行一个字符" 的字典字节流构建字典。
func ocrLoadDictBytes(data []byte) (*ocrDict, error) {
	var chars []rune
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimRight(line, "\r")
		if line == "" {
			continue
		}
		// 每行只取第一个 rune，避免行尾组合字符/空白影响映射。
		for _, r := range line {
			chars = append(chars, r)
			break
		}
	}
	if len(chars) == 0 {
		return nil, fmt.Errorf("OCR 字典为空")
	}
	return &ocrDict{chars: chars}, nil
}

// ocrLoadDictFile 读取字典文件（每行一个字符，空行跳过）。
func ocrLoadDictFile(path string) (*ocrDict, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("打开 OCR 字典失败：%s（%v）", path, err)
	}
	defer f.Close()

	var chars []rune
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		line := strings.TrimRight(sc.Text(), "\r")
		if line == "" {
			continue
		}
		for _, r := range line {
			chars = append(chars, r)
			break
		}
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("读取 OCR 字典失败：%s（%v）", path, err)
	}
	if len(chars) == 0 {
		return nil, fmt.Errorf("OCR 字典为空：%s", path)
	}
	return &ocrDict{chars: chars}, nil
}

func ocrNewDict(chars []rune) *ocrDict {
	cp := make([]rune, len(chars))
	copy(cp, chars)
	return &ocrDict{chars: cp}
}

func (d *ocrDict) Len() int { return len(d.chars) }

// ClassCount 是模型输出类别总数：blank + 字典字符 + space。
func (d *ocrDict) ClassCount() int { return len(d.chars) + 2 }

// SpaceClass 是空格字符对应的输出类别下标。
func (d *ocrDict) SpaceClass() int { return len(d.chars) + 1 }

// At 把输出类别下标映射成字符；blank、越界类别返回 false。
func (d *ocrDict) At(class int) (rune, bool) {
	switch {
	case class <= 0:
		return 0, false
	case class <= len(d.chars):
		return d.chars[class-1], true
	case class == d.SpaceClass():
		return ' ', true
	default:
		return 0, false
	}
}

// Validate 校验字典类别数与识别模型输出类别数是否一致。
func (d *ocrDict) Validate(modelClasses int) error {
	if d.ClassCount() != modelClasses {
		return fmt.Errorf(
			"OCR 字典与识别模型不匹配：字典 %d 字 + blank + space 共 %d 类，但模型输出 %d 类（tiny 与 small/medium 使用不同字典，请检查 ppocrv6_dict.txt 是否与 rec.onnx 同档）",
			d.Len(), d.ClassCount(), modelClasses,
		)
	}
	return nil
}
