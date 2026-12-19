package app

import (
	"strings"
	"testing"
)

func TestOCRFindDirectMLWheel(t *testing.T) {
	index := `<html><body>
<a href="../../packages/aa/bb/onnxruntime_directml-1.22.0-cp310-cp310-win_amd64.whl#sha256=abc123">cp310</a>
<a href="../../packages/cc/dd/onnxruntime_directml-1.22.0-cp311-cp311-win_amd64.whl#sha256=def456">cp311</a>
<a href="../../packages/ee/ff/onnxruntime_directml-1.22.0-cp310-cp310-manylinux_2_17_x86_64.whl#sha256=skip">linux</a>
</body></html>`
	u, sha, err := findOCRDirectMLWheel(index, ocrDirectMLIndexPrimary)
	if err != nil {
		t.Fatalf("解析 wheel 失败: %v", err)
	}
	if !strings.HasSuffix(u, "/packages/aa/bb/onnxruntime_directml-1.22.0-cp310-cp310-win_amd64.whl") {
		t.Fatalf("下载地址不对: %s", u)
	}
	if sha != "abc123" {
		t.Fatalf("sha256 解析不对: %q", sha)
	}

	if _, _, err := findOCRDirectMLWheel(`<a href="foo.whl">x</a>`, ocrDirectMLIndexPrimary); err == nil {
		t.Fatalf("没有匹配 wheel 时应报错")
	}
}
