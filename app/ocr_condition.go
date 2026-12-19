package app

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// OCR 停止条件（连点模式）：在现有本地 OCR 的 []OCRLine 结果上做规则解析与匹配，
// 不改动 OCR 检测 / 识别 / 预处理 / 解码 / 字典实现。
const (
	ocrCondDefaultCaptureDelayMs = 250
	ocrCondDefaultRetryDelayMs   = 300
	ocrCondMinDelayMs            = 50
	ocrCondMaxDelayMs            = 5000
	ocrCondMaxRegions            = 32
	ocrCondMaxRules              = 64
	ocrCondMaxAttributeRunes     = 64

	ocrCondMatchExact    = "exact"
	ocrCondMatchContains = "contains"

	ocrCondOpEq = "eq"
	ocrCondOpNe = "ne"
	ocrCondOpGt = "gt"
	ocrCondOpGe = "ge"
	ocrCondOpLt = "lt"
	ocrCondOpLe = "le"
)

var (
	ocrMatchValues = []string{ocrCondMatchExact, ocrCondMatchContains}
	ocrMatchLabels = []string{"精确", "包含"}
	ocrOpValues    = []string{ocrCondOpEq, ocrCondOpNe, ocrCondOpGt, ocrCondOpGe, ocrCondOpLt, ocrCondOpLe}
	ocrOpLabels    = []string{"=", "≠", ">", "≥", "<", "≤"}
)

// ocrRegion 是屏幕坐标系下的一个命名识别区域。
type ocrRegion struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	X    int32  `json:"x"`
	Y    int32  `json:"y"`
	W    int32  `json:"w"`
	H    int32  `json:"h"`
}

// ocrConditionRule 是一条属性数值规则；同一属性写多行表示需要多个不同实例。
type ocrConditionRule struct {
	Attribute string `json:"attribute"`
	Match     string `json:"match"` // exact / contains
	Op        string `json:"op"`    // eq / ne / gt / ge / lt / le
	Value     string `json:"value"` // 期望数值，支持正负号、小数、%
}

// ocrConditionConfig 是连点模式的 OCR 停止条件配置。
type ocrConditionConfig struct {
	Enabled        bool               `json:"enabled"`
	RegionID       string             `json:"regionId"`
	CaptureDelayMs int                `json:"captureDelayMs"` // 点击完成后等待多少毫秒再截图
	RetryDelayMs   int                `json:"retryDelayMs"`   // 画面未变化时等待多少毫秒补拍
	Rules          []ocrConditionRule `json:"rules"`
}

// ocrScreenBounds 是虚拟桌面（所有显示器）的物理像素范围。
type ocrScreenBounds struct {
	Left   int32
	Top    int32
	Right  int32
	Bottom int32
}

func (b ocrScreenBounds) valid() bool {
	return b.Right > b.Left && b.Bottom > b.Top
}

func (b ocrScreenBounds) containsRegion(r ocrRegion) bool {
	if !b.valid() || r.W < 4 || r.H < 4 {
		return false
	}
	x, y := int64(r.X), int64(r.Y)
	w, h := int64(r.W), int64(r.H)
	return x >= int64(b.Left) && y >= int64(b.Top) &&
		x+w <= int64(b.Right) && y+h <= int64(b.Bottom)
}

func defaultOCRConditionConfig() ocrConditionConfig {
	return ocrConditionConfig{
		CaptureDelayMs: ocrCondDefaultCaptureDelayMs,
		RetryDelayMs:   ocrCondDefaultRetryDelayMs,
	}
}

func normalizeOCRDelay(ms, def int) int {
	if ms <= 0 {
		return def
	}
	if ms < ocrCondMinDelayMs {
		return ocrCondMinDelayMs
	}
	if ms > ocrCondMaxDelayMs {
		return ocrCondMaxDelayMs
	}
	return ms
}

func nextOCRRegionID(used map[string]bool) string {
	for i := 1; ; i++ {
		id := fmt.Sprintf("r%d", i)
		if !used[id] {
			return id
		}
	}
}

func normalizeOCRRegions(in []ocrRegion) []ocrRegion {
	if len(in) == 0 {
		return nil
	}
	limit := len(in)
	if limit > ocrCondMaxRegions {
		limit = ocrCondMaxRegions
	}
	out := make([]ocrRegion, 0, limit)
	used := make(map[string]bool, limit)
	// 先保留所有非空且不重复的 ID，避免给缺失 ID 的区域生成后抢占已有 ID，
	// 导致原来有 ID 的区域被改名（ID 需要稳定）。
	for _, r := range in[:limit] {
		id := strings.TrimSpace(r.ID)
		if id != "" && !used[id] {
			used[id] = true
		}
	}
	assigned := make(map[string]bool, limit)
	for _, r := range in[:limit] {
		r.ID = strings.TrimSpace(r.ID)
		r.Name = strings.TrimSpace(r.Name)
		if r.ID == "" || assigned[r.ID] {
			r.ID = nextOCRRegionID(used)
			used[r.ID] = true
		}
		assigned[r.ID] = true
		out = append(out, r)
	}
	return out
}

func cloneOCRRegions(in []ocrRegion) []ocrRegion {
	if len(in) == 0 {
		return nil
	}
	out := make([]ocrRegion, len(in))
	copy(out, in)
	return out
}

func findOCRRegion(regions []ocrRegion, id string) (ocrRegion, int, bool) {
	id = strings.TrimSpace(id)
	if id == "" {
		return ocrRegion{}, -1, false
	}
	for i, r := range regions {
		if r.ID == id {
			return r, i, true
		}
	}
	return ocrRegion{}, -1, false
}

func cloneOCRConditionRules(in []ocrConditionRule) []ocrConditionRule {
	if len(in) == 0 {
		return nil
	}
	out := make([]ocrConditionRule, len(in))
	copy(out, in)
	return out
}

func (r ocrConditionRule) normalized() ocrConditionRule {
	r.Attribute = strings.TrimSpace(r.Attribute)
	r.Match = strings.ToLower(strings.TrimSpace(r.Match))
	if r.Match == "" {
		r.Match = ocrCondMatchExact
	}
	r.Op = strings.ToLower(strings.TrimSpace(r.Op))
	if r.Op == "" {
		r.Op = ocrCondOpGe
	}
	r.Value = strings.TrimSpace(r.Value)
	return r
}

func (c ocrConditionConfig) normalized() ocrConditionConfig {
	c.RegionID = strings.TrimSpace(c.RegionID)
	c.CaptureDelayMs = normalizeOCRDelay(c.CaptureDelayMs, ocrCondDefaultCaptureDelayMs)
	c.RetryDelayMs = normalizeOCRDelay(c.RetryDelayMs, ocrCondDefaultRetryDelayMs)
	if len(c.Rules) > ocrCondMaxRules {
		c.Rules = c.Rules[:ocrCondMaxRules]
	}
	if len(c.Rules) > 0 {
		rules := make([]ocrConditionRule, len(c.Rules))
		for i, r := range c.Rules {
			rules[i] = r.normalized()
		}
		c.Rules = rules
	} else {
		c.Rules = nil
	}
	return c
}

func (c ocrConditionConfig) clone() ocrConditionConfig {
	c.Rules = cloneOCRConditionRules(c.Rules)
	return c
}

func validOCRConditionMatch(match string) bool {
	return match == ocrCondMatchExact || match == ocrCondMatchContains
}

func validOCRConditionOp(op string) bool {
	switch op {
	case ocrCondOpEq, ocrCondOpNe, ocrCondOpGt, ocrCondOpGe, ocrCondOpLt, ocrCondOpLe:
		return true
	}
	return false
}

func ocrMatchIndex(match string) int {
	for i, v := range ocrMatchValues {
		if v == match {
			return i
		}
	}
	return 0
}

func ocrMatchLabel(match string) string {
	if i := ocrMatchIndex(match); i >= 0 && i < len(ocrMatchLabels) {
		return ocrMatchLabels[i]
	}
	return ocrMatchLabels[0]
}

func ocrOpIndex(op string) int {
	for i, v := range ocrOpValues {
		if v == op {
			return i
		}
	}
	return 3 // 默认 >=
}

func ocrOpLabel(op string) string {
	if i := ocrOpIndex(op); i >= 0 && i < len(ocrOpLabels) {
		return ocrOpLabels[i]
	}
	return ocrOpLabels[3]
}

// text 返回给日志 / 界面看的规则摘要。
func (r ocrConditionRule) text() string {
	attr := strings.TrimSpace(r.Attribute)
	if attr == "" {
		attr = "（空属性）"
	}
	return fmt.Sprintf("[%s] %s %s %s", ocrMatchLabel(r.Match), attr, ocrOpLabel(r.Op), strings.TrimSpace(r.Value))
}

func (r ocrConditionRule) validate() error {
	attr := strings.TrimSpace(r.Attribute)
	if attr == "" {
		return fmt.Errorf("属性名不能为空")
	}
	if utf8.RuneCountInString(attr) > ocrCondMaxAttributeRunes {
		return fmt.Errorf("属性名太长（最多 %d 个字符）", ocrCondMaxAttributeRunes)
	}
	if !validOCRConditionMatch(r.Match) {
		return fmt.Errorf("匹配方式无效：%s（只能是精确/包含）", r.Match)
	}
	if !validOCRConditionOp(r.Op) {
		return fmt.Errorf("比较符无效：%s", r.Op)
	}
	if strings.TrimSpace(r.Value) == "" {
		return fmt.Errorf("期望数值不能为空")
	}
	if _, err := parseOCRNumber(r.Value); err != nil {
		return fmt.Errorf("期望数值“%s”无效：支持整数、小数、正负号和 %%", r.Value)
	}
	return nil
}

func (c ocrConditionConfig) validateRules() error {
	if len(c.Rules) == 0 {
		return fmt.Errorf("还没有配置 OCR 条件规则")
	}
	if len(c.Rules) > ocrCondMaxRules {
		return fmt.Errorf("规则数量太多（最多 %d 条）", ocrCondMaxRules)
	}
	for i, r := range c.Rules {
		if err := r.validate(); err != nil {
			return fmt.Errorf("第 %d 条规则：%v", i+1, err)
		}
	}
	return nil
}

// selectedRegion 校验并返回条件使用的区域（不检查屏幕范围）。
func (c ocrConditionConfig) selectedRegion(regions []ocrRegion) (ocrRegion, error) {
	id := strings.TrimSpace(c.RegionID)
	if id == "" {
		return ocrRegion{}, fmt.Errorf("还没有选择 OCR 识别区域")
	}
	r, _, ok := findOCRRegion(regions, id)
	if !ok {
		return ocrRegion{}, fmt.Errorf("OCR 区域不存在（%s），请重新框选", id)
	}
	if strings.TrimSpace(r.Name) == "" {
		return ocrRegion{}, fmt.Errorf("OCR 区域名称不能为空")
	}
	if r.W < 4 || r.H < 4 {
		return ocrRegion{}, fmt.Errorf("OCR 区域尺寸太小（%d×%d），请重新框选", r.W, r.H)
	}
	return r, nil
}

// validateForRun 校验启用 / 开始连点所需的完整配置。
func (c ocrConditionConfig) validateForRun(regions []ocrRegion, bounds ocrScreenBounds, checkBounds bool) (ocrRegion, error) {
	region, err := c.selectedRegion(regions)
	if err != nil {
		return ocrRegion{}, err
	}
	if err := c.validateRules(); err != nil {
		return ocrRegion{}, err
	}
	if checkBounds && !bounds.containsRegion(region) {
		return ocrRegion{}, fmt.Errorf("OCR 区域“%s”(%d,%d %d×%d) 不在当前屏幕范围内，请重新框选", region.Name, region.X, region.Y, region.W, region.H)
	}
	return region, nil
}
