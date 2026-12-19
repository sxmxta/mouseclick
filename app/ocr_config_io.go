package app

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/energye/lcl/lcl"
)

// OCR 配置导入/导出：区域 + 停止条件 + 识别档位/GPU 开关。
// 运行库路径属于本机信息，不写入导出文件；识别模型 CPU/GPU 共用，无需导出。
const (
	ocrConfigKind    = "ocr-config"
	ocrConfigVersion = 1
)

type ocrConfigFile struct {
	App        string             `json:"app"`
	Kind       string             `json:"kind"`
	Version    int                `json:"version"`
	ExportedAt string             `json:"exportedAt,omitempty"`
	Regions    []ocrRegion        `json:"regions"`
	Condition  ocrConditionConfig `json:"condition"`
	Engine     *ocrEngineSettings `json:"engine,omitempty"`
}

type ocrConfigImported struct {
	Regions   []ocrRegion
	Condition ocrConditionConfig
	Engine    ocrEngineSettings
	HasEngine bool
	Warnings  []string
}

// parseOCRConfigFile 解析并校验 OCR 配置文件；bounds 用于检查区域是否在当前屏幕内。
func parseOCRConfigFile(data []byte, bounds ocrScreenBounds) (ocrConfigImported, error) {
	var f ocrConfigFile
	if err := json.Unmarshal(data, &f); err != nil {
		return ocrConfigImported{}, fmt.Errorf("不是有效的 JSON")
	}
	if f.App != "" && !strings.EqualFold(f.App, "mouseclick") {
		return ocrConfigImported{}, fmt.Errorf("这不是本工具的配置文件（app=%s）", f.App)
	}
	if f.Kind != "" && f.Kind != ocrConfigKind {
		return ocrConfigImported{}, fmt.Errorf("文件类型不对（kind=%s）", f.Kind)
	}
	if f.Version > ocrConfigVersion {
		return ocrConfigImported{}, fmt.Errorf("配置版本 %d 太新，当前只支持 %d", f.Version, ocrConfigVersion)
	}

	regions := normalizeOCRRegions(f.Regions)
	cond := f.Condition.normalized()
	out := ocrConfigImported{Regions: regions, Condition: cond}

	for i, r := range regions {
		if strings.TrimSpace(r.Name) == "" {
			return out, fmt.Errorf("第 %d 个区域名称不能为空", i+1)
		}
		if r.W < 4 || r.H < 4 {
			return out, fmt.Errorf("区域「%s」尺寸太小（%d×%d）", r.Name, r.W, r.H)
		}
	}

	region, _, hasRegion := findOCRRegion(regions, cond.RegionID)
	if !hasRegion {
		if len(regions) > 0 {
			cond.RegionID = regions[0].ID
			region = regions[0]
			hasRegion = true
			out.Warnings = append(out.Warnings, "条件使用的区域不存在，已改为第一个区域")
		} else {
			cond.RegionID = ""
		}
	}
	if cond.Enabled {
		if _, err := cond.validateForRun(regions, ocrScreenBounds{}, false); err != nil {
			return out, fmt.Errorf("条件不完整：%v", err)
		}
	} else if len(cond.Rules) > 0 {
		if err := cond.validateRules(); err != nil {
			return out, fmt.Errorf("规则无效：%v", err)
		}
	}
	if len(regions) == 0 && len(cond.Rules) == 0 {
		return out, fmt.Errorf("文件里没有 OCR 区域或规则")
	}

	if bounds.valid() {
		if hasRegion && !bounds.containsRegion(region) {
			cond.Enabled = false
			out.Warnings = append(out.Warnings, "区域不在当前屏幕内，已关闭条件；请重新框选")
		}
		for _, r := range regions {
			if !bounds.containsRegion(r) {
				out.Warnings = append(out.Warnings, "区域「"+r.Name+"」不在当前屏幕内，请重新框选")
				break
			}
		}
	}

	if f.Engine != nil {
		eng := (*f.Engine).normalized()
		eng.RuntimePath = "" // 运行库路径是机器相关的，导入时保留本机设置
		out.Engine = eng
		out.HasEngine = true
	}
	out.Condition = cond
	return out, nil
}

// exportOCRConfig 把当前设置窗口里的 OCR 配置（未保存的草稿也算）导出成 JSON 文件。
func (m *TForm1) exportOCRConfig() {
	regions, cond, err := m.buildOCRConditionDraft()
	if err != nil {
		m.setOCRDraftError("导出失败："+err.Error(), true)
		return
	}
	if len(regions) == 0 && len(cond.Rules) == 0 {
		m.setOCRDraftError("还没有可导出的 OCR 区域或规则", true)
		return
	}
	eng := m.ocrEngine
	eng.RuntimePath = "" // 不导出本机运行库路径

	dlg := lcl.NewSaveDialog(m)
	defer dlg.Free()
	dlg.SetTitle("导出 OCR 配置")
	dlg.SetFilter("OCR 配置 (*.json)|*.json|所有文件 (*.*)|*.*")
	dlg.SetDefaultExt("json")
	dlg.SetFileName("mouseclick-ocr-" + time.Now().Format("20060102-150405") + ".json")
	if !dlg.Execute() {
		return
	}
	path := dlg.FileName()
	exp := ocrConfigFile{
		App:        "mouseclick",
		Kind:       ocrConfigKind,
		Version:    ocrConfigVersion,
		ExportedAt: time.Now().Format("2006-01-02 15:04:05"),
		Regions:    regions,
		Condition:  cond,
		Engine:     &eng,
	}
	data, err := json.MarshalIndent(exp, "", "  ")
	if err != nil {
		m.setOCRDraftError("导出失败："+err.Error(), true)
		return
	}
	data = append(data, '\n')
	if err := os.WriteFile(path, data, 0o644); err != nil {
		m.setOCRDraftError("导出失败："+err.Error(), true)
		return
	}
	m.setOCRDraftError("已导出 OCR 配置："+path, false)
	slogf("导出 OCR 配置：%s（区域 %d 个，规则 %d 条，档位=%s，GPU=%v）",
		path, len(regions), len(cond.Rules), ocrTierLabel(eng.Tier), eng.UseGPU)
}

// importOCRConfig 导入 OCR 区域、规则和识别档位；覆盖当前 OCR 配置并写回 config.json。
func (m *TForm1) importOCRConfig() {
	if m.engine.state() != stateStopped || m.run.state() != stateStopped {
		m.setOCRDraftError("运行中不能导入 OCR 配置，请先停止", true)
		return
	}
	dlg := lcl.NewOpenDialog(m)
	defer dlg.Free()
	dlg.SetTitle("导入 OCR 配置")
	dlg.SetFilter("OCR 配置 (*.json)|*.json|所有文件 (*.*)|*.*")
	if !dlg.Execute() {
		return
	}
	path := dlg.FileName()
	st, err := os.Stat(path)
	if err != nil {
		m.setOCRDraftError("导入失败："+err.Error(), true)
		return
	}
	if st.Size() > 4<<20 {
		m.setOCRDraftError("导入失败：配置文件超过 4MB，不像 OCR 配置", true)
		return
	}
	data, err := os.ReadFile(path)
	if err != nil {
		m.setOCRDraftError("导入失败："+err.Error(), true)
		return
	}
	parsed, err := parseOCRConfigFile(data, virtualScreenBounds())
	if err != nil {
		m.setOCRDraftError("导入失败："+err.Error(), true)
		return
	}
	if !confirmAction("导入 OCR 配置", fmt.Sprintf(
		"导入将覆盖当前 OCR 配置（%d 个区域 / %d 条规则），确定继续？",
		len(m.ocrRegions), len(m.ocrCond.Rules))) {
		return
	}

	warnings := append([]string{}, parsed.Warnings...)
	m.ocrRegions = cloneOCRRegions(parsed.Regions)
	m.ocrCond = parsed.Condition.clone()
	if parsed.HasEngine {
		eng := parsed.Engine.normalized()
		eng.RuntimePath = m.ocrEngine.RuntimePath // 保留本机已下载/配置的 GPU 运行库
		cfg := eng.toOCRConfig()
		if loaded := ocrRuntimeLoadedPath(); eng.UseGPU && eng.RuntimePath != "" && loaded != "" &&
			!strings.EqualFold(loaded, eng.RuntimePath) {
			cfg.RuntimePath = loaded // 本次进程已加载旧运行时，先继续用
			warnings = append(warnings, "GPU 运行库需重启程序后生效")
		}
		if err := SetDefaultOCREngineConfig(cfg); err != nil {
			warnings = append(warnings, "识别档位未应用："+err.Error())
		} else {
			m.ocrEngine = eng
			if eng.UseGPU && strings.TrimSpace(eng.RuntimePath) == "" {
				warnings = append(warnings, "本机没有 GPU 运行库，请在 OCR 引擎设置里保存一次自动下载")
			}
		}
	}
	m.cfg.update(func(c *appConfig) {
		c.OCRRegions = cloneOCRRegions(m.ocrRegions)
		c.OCRCondition = m.ocrCond.clone()
		c.OCR = m.ocrEngine
	})
	m.engine.clearOCRConditionStatus()
	m.lastOCRHintKey = ""
	if m.ocrSettingsForm != nil {
		m.resetOCRSettingsDraft()
	}
	m.refreshOCRConditionUI()

	msg := fmt.Sprintf("已导入 OCR 配置：%d 个区域，%d 条规则", len(m.ocrRegions), len(m.ocrCond.Rules))
	if len(warnings) > 0 {
		m.setOCRDraftError(msg+"（"+warnings[0]+"）", true)
	} else {
		m.setOCRDraftError(msg, false)
	}
	slogf("导入 OCR 配置：%s（%d 个区域，%d 条规则，条件=%v，档位=%s，GPU=%v，警告=%s）",
		path, len(m.ocrRegions), len(m.ocrCond.Rules), m.ocrCond.Enabled,
		ocrTierLabel(m.ocrEngine.Tier), m.ocrEngine.UseGPU, strings.Join(warnings, "；"))
	if len(warnings) > 0 {
		m.showHint("OCR 配置已导入："+warnings[0], true)
	}
}
