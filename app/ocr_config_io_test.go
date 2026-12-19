package app

import (
	"encoding/json"
	"strings"
	"testing"
)

func ocrTestConfigFile() ocrConfigFile {
	eng := defaultOCREngineSettings()
	eng.Tier = ocrTierAccuracy
	eng.UseGPU = true
	eng.RuntimePath = `C:\local\runtime\onnxruntime.dll`
	return ocrConfigFile{
		App:        "mouseclick",
		Kind:       ocrConfigKind,
		Version:    ocrConfigVersion,
		ExportedAt: "2026-12-19 10:00:00",
		Regions: []ocrRegion{
			{ID: "r1", Name: "属性面板", X: 100, Y: 100, W: 200, H: 100},
		},
		Condition: ocrConditionConfig{
			Enabled:        true,
			RegionID:       "r1",
			CaptureDelayMs: 250,
			RetryDelayMs:   300,
			Rules: []ocrConditionRule{
				{Attribute: "生命值", Match: ocrCondMatchExact, Op: ocrCondOpGe, Value: "60%"},
			},
		},
		Engine: &eng,
	}
}

func TestOCRConfigFileParseValid(t *testing.T) {
	data, err := json.Marshal(ocrTestConfigFile())
	if err != nil {
		t.Fatal(err)
	}
	bounds := ocrScreenBounds{Left: 0, Top: 0, Right: 1920, Bottom: 1080}
	parsed, err := parseOCRConfigFile(data, bounds)
	if err != nil {
		t.Fatalf("有效配置解析失败: %v", err)
	}
	if len(parsed.Regions) != 1 || parsed.Regions[0].ID != "r1" {
		t.Fatalf("区域解析不对: %+v", parsed.Regions)
	}
	if !parsed.Condition.Enabled || parsed.Condition.RegionID != "r1" || len(parsed.Condition.Rules) != 1 {
		t.Fatalf("条件解析不对: %+v", parsed.Condition)
	}
	if !parsed.HasEngine || !parsed.Engine.UseGPU || parsed.Engine.Tier != ocrTierAccuracy {
		t.Fatalf("引擎设置解析不对: %+v", parsed.Engine)
	}
	if parsed.Engine.RuntimePath != "" {
		t.Fatalf("导入不应带本机运行库路径: %q", parsed.Engine.RuntimePath)
	}
	if len(parsed.Warnings) != 0 {
		t.Fatalf("有效配置不应有警告: %v", parsed.Warnings)
	}
}

func TestOCRConfigFileParseRejectsBadFiles(t *testing.T) {
	bounds := ocrScreenBounds{Left: 0, Top: 0, Right: 1920, Bottom: 1080}
	marshal := func(f ocrConfigFile) []byte {
		data, _ := json.Marshal(f)
		return data
	}

	if _, err := parseOCRConfigFile([]byte("not json"), bounds); err == nil {
		t.Fatalf("非 JSON 应拒绝")
	}
	f := ocrTestConfigFile()
	f.App = "other"
	if _, err := parseOCRConfigFile(marshal(f), bounds); err == nil {
		t.Fatalf("app 不对应拒绝")
	}
	f = ocrTestConfigFile()
	f.Kind = "script-config"
	if _, err := parseOCRConfigFile(marshal(f), bounds); err == nil {
		t.Fatalf("kind 不对应拒绝")
	}
	f = ocrTestConfigFile()
	f.Version = ocrConfigVersion + 1
	if _, err := parseOCRConfigFile(marshal(f), bounds); err == nil {
		t.Fatalf("版本过新应拒绝")
	}
	f = ocrTestConfigFile()
	f.Regions[0].Name = " "
	if _, err := parseOCRConfigFile(marshal(f), bounds); err == nil {
		t.Fatalf("空区域名应拒绝")
	}
	f = ocrTestConfigFile()
	f.Regions[0].W = 2
	if _, err := parseOCRConfigFile(marshal(f), bounds); err == nil {
		t.Fatalf("过小区域应拒绝")
	}
	f = ocrTestConfigFile()
	f.Condition.Enabled = false
	f.Condition.Rules = []ocrConditionRule{{Attribute: "生命值", Match: "bad", Op: ocrCondOpGe, Value: "1"}}
	if _, err := parseOCRConfigFile(marshal(f), bounds); err == nil {
		t.Fatalf("非法规则应拒绝")
	}
	f = ocrTestConfigFile()
	f.Condition.Enabled = true
	f.Condition.RegionID = ""
	f.Regions = nil
	if _, err := parseOCRConfigFile(marshal(f), bounds); err == nil {
		t.Fatalf("启用条件但没有区域应拒绝")
	}
	f = ocrTestConfigFile()
	f.Regions = nil
	f.Condition.Rules = nil
	f.Condition.Enabled = false
	f.Condition.RegionID = ""
	if _, err := parseOCRConfigFile(marshal(f), bounds); err == nil {
		t.Fatalf("空配置应拒绝")
	}
}

func TestOCRConfigFileParseFixesRegionAndBounds(t *testing.T) {
	f := ocrTestConfigFile()
	f.Condition.RegionID = "missing"
	bounds := ocrScreenBounds{Left: 0, Top: 0, Right: 1920, Bottom: 1080}
	data, _ := json.Marshal(f)
	parsed, err := parseOCRConfigFile(data, bounds)
	if err != nil {
		t.Fatalf("缺区域应自动改为第一个区域: %v", err)
	}
	if parsed.Condition.RegionID != "r1" {
		t.Fatalf("应改为第一个区域: %q", parsed.Condition.RegionID)
	}
	if len(parsed.Warnings) == 0 || !strings.Contains(parsed.Warnings[0], "第一个区域") {
		t.Fatalf("应有区域修正提示: %v", parsed.Warnings)
	}

	f = ocrTestConfigFile()
	f.Regions[0].X = 5000
	data, _ = json.Marshal(f)
	parsed, err = parseOCRConfigFile(data, bounds)
	if err != nil {
		t.Fatalf("屏幕外区域应允许导入但关闭条件: %v", err)
	}
	if parsed.Condition.Enabled {
		t.Fatalf("屏幕外区域应关闭条件")
	}
	if len(parsed.Warnings) == 0 || !strings.Contains(strings.Join(parsed.Warnings, "；"), "不在当前屏幕") {
		t.Fatalf("应提示重新框选: %v", parsed.Warnings)
	}
}

func TestOCRConfigFileParseDisabledIncompleteAllowed(t *testing.T) {
	f := ocrTestConfigFile()
	f.Condition.Enabled = false
	f.Condition.Rules = nil
	f.Engine = nil
	data, _ := json.Marshal(f)
	parsed, err := parseOCRConfigFile(data, ocrScreenBounds{Left: 0, Top: 0, Right: 1920, Bottom: 1080})
	if err != nil {
		t.Fatalf("关闭条件时允许不完整草稿: %v", err)
	}
	if parsed.HasEngine || parsed.Condition.Enabled || len(parsed.Condition.Rules) != 0 {
		t.Fatalf("解析结果不对: %+v", parsed)
	}
}

func TestOCRConfigFileNormalizesRegionIDs(t *testing.T) {
	f := ocrTestConfigFile()
	f.Regions = []ocrRegion{
		{ID: "", Name: "A", W: 10, H: 10},
		{ID: "r1", Name: "B", W: 10, H: 10},
		{ID: "r1", Name: "C", W: 10, H: 10},
	}
	f.Condition.RegionID = "r1"
	data, _ := json.Marshal(f)
	parsed, err := parseOCRConfigFile(data, ocrScreenBounds{Left: -100, Top: 0, Right: 1920, Bottom: 1080})
	if err != nil {
		t.Fatalf("区域 ID 归一化失败: %v", err)
	}
	seen := map[string]bool{}
	for _, r := range parsed.Regions {
		if r.ID == "" || seen[r.ID] {
			t.Fatalf("区域 ID 重复/为空: %+v", parsed.Regions)
		}
		seen[r.ID] = true
	}
}
