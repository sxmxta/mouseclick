package app

import (
	"image"
	"image/draw"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestRecognizeTestdataCoordsOCR(t *testing.T) {
	if testing.Short() {
		t.Skip("loads the real embedded OCR engine")
	}
	td := filepath.Join("..", "resources", "number", "testdata")
	entries, err := os.ReadDir(td)
	if err != nil {
		t.Skipf("testdata 不存在: %v", err)
	}
	checked := 0
	for _, e := range entries {
		if e.IsDir() || !strings.EqualFold(filepath.Ext(e.Name()), ".png") {
			continue
		}
		stem := strings.TrimSuffix(e.Name(), filepath.Ext(e.Name()))
		parts := strings.Split(stem, "-")
		if len(parts) != 2 {
			continue
		}
		wantX, errX := strconv.Atoi(parts[0])
		wantY, errY := strconv.Atoi(parts[1])
		if errX != nil || errY != nil {
			continue
		}
		f, err := os.Open(filepath.Join(td, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		src, _, err := image.Decode(f)
		f.Close()
		if err != nil {
			t.Fatal(err)
		}
		gray := image.NewGray(src.Bounds())
		draw.Draw(gray, gray.Bounds(), src, src.Bounds().Min, draw.Src)
		x, y, text, rerr := recognizeCoordsOCRImage(gray, visionConfig{})
		t.Logf("%s: text=%q parse=(%d,%d) err=%v", e.Name(), text, x, y, rerr)
		if rerr != nil || int(x) != wantX || int(y) != wantY {
			t.Errorf("%s: parse=(%d,%d) err=%v, want (%d,%d)", e.Name(), x, y, rerr, wantX, wantY)
		}
		checked++
	}
	if checked == 0 {
		t.Skip("没有坐标测试图")
	}
}
