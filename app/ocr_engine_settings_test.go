package app

import (
	"encoding/json"
	"path/filepath"
	"reflect"
	"testing"
)

func TestOCREngineSettingsDefaults(t *testing.T) {
	s := defaultOCREngineSettings()
	if s.Tier != ocrTierStandard {
		t.Fatalf("默认档位应为标准: %q", s.Tier)
	}
	if s.Threads != 0 || s.MaxSideLen != ocrDefaultMaxSideLen ||
		s.DetThreshold != float64(ocrDefaultDetThreshold) ||
		s.DetBoxThresh != float64(ocrDefaultDetBoxThresh) ||
		s.DetUnclipRatio != float64(ocrDefaultDetUnclip) ||
		s.DetMinBoxArea != ocrDefaultDetMinArea ||
		s.DetMinBoxSide != ocrDefaultDetMinSide ||
		s.RecMaxWidth != ocrDefaultRecMaxWidth ||
		s.RuntimePath != "" || s.UseGPU {
		t.Fatalf("OCR 引擎默认值不对: %+v", s)
	}
}

func ocrTestFloatEq(a, b float64) bool {
	d := a - b
	if d < 0 {
		d = -d
	}
	return d < 1e-6
}

func TestOCREngineTierPresets(t *testing.T) {
	cases := []struct {
		tier      string
		maxSide   int
		detThresh float64
		boxThresh float64
		unclip    float64
		threads   int
	}{
		{ocrTierSpeed, 640, 0.25, 0.50, 1.3, 0},
		{ocrTierStandard, 960, 0.2, 0.45, 1.4, 0},
		{ocrTierAccuracy, 1280, 0.15, 0.35, 1.6, 4},
		{ocrTierSmallText, 1600, 0.12, 0.30, 1.8, 4},
	}
	for _, c := range cases {
		s := ocrEngineSettings{Tier: c.tier}.normalized()
		if s.Tier != c.tier || s.MaxSideLen != c.maxSide || s.Threads != c.threads ||
			!ocrTestFloatEq(s.DetThreshold, c.detThresh) ||
			!ocrTestFloatEq(s.DetBoxThresh, c.boxThresh) ||
			!ocrTestFloatEq(s.DetUnclipRatio, c.unclip) {
			t.Fatalf("档位 %s 参数不对: %+v", c.tier, s)
		}
	}
}

func TestOCREngineSettingsNormalization(t *testing.T) {
	// 非法档位回退标准。
	s := ocrEngineSettings{Tier: "bogus", MaxSideLen: 99999}.normalized()
	if s.Tier != ocrTierStandard || s.MaxSideLen != ocrDefaultMaxSideLen {
		t.Fatalf("非法档位应回退标准: %+v", s)
	}

	// 自定义档位保留并夹紧数值。
	s = ocrEngineSettings{
		Tier:           ocrTierCustom,
		Threads:        -3,
		MaxSideLen:     99999,
		DetThreshold:   -1,
		DetBoxThresh:   2,
		DetUnclipRatio: 0,
		DetMinBoxArea:  0,
		DetMinBoxSide:  -5,
		RecMaxWidth:    10,
		RuntimePath:    "D:\\gpu\\onnxruntime.dll  ",
		UseGPU:         true,
	}.normalized()
	if s.Threads != 0 || s.MaxSideLen != ocrEngineMaxSideMax {
		t.Fatalf("自定义档位夹紧不对: %+v", s)
	}
	if s.DetThreshold != float64(ocrDefaultDetThreshold) || s.DetBoxThresh != ocrEngineDetBoxMax ||
		s.DetUnclipRatio != float64(ocrDefaultDetUnclip) ||
		s.DetMinBoxArea != ocrDefaultDetMinArea || s.DetMinBoxSide != ocrDefaultDetMinSide ||
		s.RecMaxWidth != ocrEngineRecWidthMin {
		t.Fatalf("自定义档位回退/夹紧不对: %+v", s)
	}
	if s.RuntimePath != `D:\gpu\onnxruntime.dll` || !s.UseGPU {
		t.Fatalf("路径/GPU 清洗不对: %+v", s)
	}
}

func TestOCREngineSettingsToOCRConfig(t *testing.T) {
	s := ocrEngineSettings{
		Tier:        ocrTierAccuracy,
		RuntimePath: `D:\gpu\onnxruntime.dll`,
		UseGPU:      true,
	}.normalized()
	cfg := s.toOCRConfig()
	if !cfg.UseDirectML || cfg.RuntimePath != s.RuntimePath ||
		cfg.MaxSideLen != 1280 || cfg.DetThreshold != float32(0.15) ||
		cfg.Threads != 4 {
		t.Fatalf("OCRConfig 映射不对: %+v", cfg)
	}

	// 关闭 GPU 时不加载外部 DirectML 运行时，回到内嵌 CPU 运行时。
	s.UseGPU = false
	cfg = s.toOCRConfig()
	if cfg.UseDirectML || cfg.RuntimePath != "" {
		t.Fatalf("关闭 GPU 后不应使用外部运行时: %+v", cfg)
	}
}

func TestOCREngineSettingsJSONRoundTrip(t *testing.T) {
	in := appConfig{
		Rate: 20,
		OCR: ocrEngineSettings{
			Tier:        ocrTierSmallText,
			RuntimePath: `D:\gpu\onnxruntime.dll`,
			UseGPU:      true,
		},
	}.normalized()
	data, err := json.Marshal(in)
	if err != nil {
		t.Fatalf("序列化失败: %v", err)
	}
	var out appConfig
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatalf("反序列化失败: %v", err)
	}
	out = out.normalized()
	if !reflect.DeepEqual(in.OCR, out.OCR) {
		t.Fatalf("OCR 引擎设置往返不一致:\n in=%+v\nout=%+v", in.OCR, out.OCR)
	}
}

func TestOCREngineSettingsSanitizeStaleGPUPath(t *testing.T) {
	// 从别的机器复制来的运行库路径不存在：应清空路径并回退 CPU，同时保留 GPU 开关。
	s := ocrEngineSettings{
		Tier:        ocrTierAccuracy,
		RuntimePath: filepath.Join(t.TempDir(), "missing", "onnxruntime.dll"),
		UseGPU:      true,
	}.normalized()
	got := sanitizeOCREngineSettingsForMachine(s)
	if !got.UseGPU {
		t.Fatalf("GPU 开关不应被关闭: %+v", got)
	}
	if got.RuntimePath != "" {
		t.Fatalf("无效的 GPU 路径应被清空: %q", got.RuntimePath)
	}
	if got.Tier != ocrTierAccuracy {
		t.Fatalf("其它设置不应改变: %+v", got)
	}
}

func TestOCREngineSettingsOldConfigCompatibility(t *testing.T) {
	var cfg appConfig
	if err := json.Unmarshal([]byte(`{"rate":20,"mode":"single"}`), &cfg); err != nil {
		t.Fatalf("解析旧配置失败: %v", err)
	}
	cfg = cfg.normalized()
	if cfg.OCR.Tier != ocrTierStandard || cfg.OCR.MaxSideLen != ocrDefaultMaxSideLen || cfg.OCR.UseGPU {
		t.Fatalf("旧配置缺 ocr 字段时应回退标准档: %+v", cfg.OCR)
	}
}
