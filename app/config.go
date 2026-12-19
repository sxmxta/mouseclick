package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

const configFileName = "config.json"

const (
	modeSingle = "single" // 单击模式：按固定间隔连续点击
	modeDouble = "double" // 双击模式：每组连续点击两次，再等待组间隔
	modeScript = "script" // 脚本模式：按动作序列执行
)

// appConfig 小工具的可持久化配置
type appConfig struct {
	Rate           int    `json:"rate"`             // 单击模式点击速度，次/秒
	Button         string `json:"button"`           // left / middle / right
	Hotkey         string `json:"hotkey"`           // 热键名称，如 F8、Ctrl+F8
	RecordHotkey   string `json:"recordHotkey"`     // 录制热键，默认 F10
	Mode           string `json:"mode"`             // single / double
	Double         bool   `json:"double,omitempty"` // 旧版双击开关，仅用于迁移
	DoubleGap      int    `json:"doubleGap"`        // 双击两次点击之间的间隔，毫秒
	DoubleInterval int    `json:"doubleInterval"`   // 双击每组结束后的等待，毫秒
	Lock           bool   `json:"lock"`             // 是否锁定点击位置
	LockX          int32  `json:"lockX"`            // 锁定的屏幕坐标
	LockY          int32  `json:"lockY"`
	CloseToTray    bool   `json:"closeToTray"` // 点击窗口 X 时隐藏到托盘；否则退出

	InputMode        string             `json:"inputMode"`        // real=真实注入 / message=窗口消息
	RecordHideWindow bool               `json:"recordHideWindow"` // 录制时是否把窗口最小化隐藏
	Sequence         seqConfig          `json:"sequence"`         // 脚本（序列）模式
	Vision           visionConfig       `json:"vision"`           // 识图走到坐标的绑定窗口 / 坐标区 / 字形 / 校准
	OCRRegions       []ocrRegion        `json:"ocrRegions,omitempty"`
	OCRCondition     ocrConditionConfig `json:"ocrCondition"`
	OCR              ocrEngineSettings  `json:"ocr"`
}

// OCR 引擎参数的 UI/配置取值范围（config.normalized 与设置窗口共用）。
const (
	ocrEngineThreadsMax   = 64
	ocrEngineMaxSideMin   = 320
	ocrEngineMaxSideMax   = 2560
	ocrEngineDetThreshMin = 0.01
	ocrEngineDetThreshMax = 1.0
	ocrEngineDetBoxMin    = 0.01
	ocrEngineDetBoxMax    = 1.0
	ocrEngineUnclipMin    = 0.5
	ocrEngineUnclipMax    = 3.0
	ocrEngineMinAreaMin   = 1
	ocrEngineMinAreaMax   = 10000
	ocrEngineMinSideMin   = 1
	ocrEngineMinSideMax   = 100
	ocrEngineRecWidthMin  = 320
	ocrEngineRecWidthMax  = 8000
)

// OCR 识别档位：界面只暴露这几个预设，具体参数由 applyOCRTier 填入。
const (
	ocrTierSpeed     = "speed"
	ocrTierStandard  = "standard"
	ocrTierAccuracy  = "accuracy"
	ocrTierSmallText = "smalltext"
	ocrTierCustom    = "custom"
)

var (
	ocrTierValues       = []string{ocrTierSpeed, ocrTierStandard, ocrTierAccuracy, ocrTierSmallText, ocrTierCustom}
	ocrTierLabels       = []string{"速度优先", "标准", "高精度", "小字增强", "自定义"}
	ocrTierDescriptions = []string{
		"速度优先：检测 640，适合大字/清晰区域，最快；小字可能漏检。",
		"标准：检测 960，默认的速度/精度平衡，推荐先用这个。",
		"高精度：检测 1280，适合小字或密集文字，比标准慢一些。",
		"小字增强：检测 1600，最小字最稳，速度最慢。",
		"自定义：使用配置文件中的参数；普通使用建议选其它档位。",
	}
)

func ocrTierIndex(tier string) int {
	tier = strings.ToLower(strings.TrimSpace(tier))
	for i, v := range ocrTierValues {
		if v == tier {
			return i
		}
	}
	return 1 // 默认标准
}

func ocrTierLabel(tier string) string {
	i := ocrTierIndex(tier)
	if i >= 0 && i < len(ocrTierLabels) {
		return ocrTierLabels[i]
	}
	return ocrTierLabels[1]
}

func ocrTierDescription(tier string) string {
	i := ocrTierIndex(tier)
	if i >= 0 && i < len(ocrTierDescriptions) {
		return ocrTierDescriptions[i]
	}
	return ocrTierDescriptions[1]
}

// applyOCRTier 把档位对应的参数填入设置；custom 保持原值。
func (s ocrEngineSettings) applyOCRTier() ocrEngineSettings {
	switch strings.ToLower(strings.TrimSpace(s.Tier)) {
	case ocrTierSpeed:
		s.Threads = 0
		s.MaxSideLen = 640
		s.DetThreshold = 0.25
		s.DetBoxThresh = 0.50
		s.DetUnclipRatio = 1.3
		s.DetMinBoxArea = ocrDefaultDetMinArea
		s.DetMinBoxSide = ocrDefaultDetMinSide
		s.RecMaxWidth = 1600
	case ocrTierAccuracy:
		s.Threads = 4
		s.MaxSideLen = 1280
		s.DetThreshold = 0.15
		s.DetBoxThresh = 0.35
		s.DetUnclipRatio = 1.6
		s.DetMinBoxArea = 6
		s.DetMinBoxSide = 2
		s.RecMaxWidth = 3200
	case ocrTierSmallText:
		s.Threads = 4
		s.MaxSideLen = 1600
		s.DetThreshold = 0.12
		s.DetBoxThresh = 0.30
		s.DetUnclipRatio = 1.8
		s.DetMinBoxArea = 4
		s.DetMinBoxSide = 2
		s.RecMaxWidth = 4000
	case ocrTierCustom:
		// 保留配置里的自定义值
	default:
		s.Tier = ocrTierStandard
		s.Threads = 0
		s.MaxSideLen = ocrDefaultMaxSideLen
		s.DetThreshold = float64(ocrDefaultDetThreshold)
		s.DetBoxThresh = float64(ocrDefaultDetBoxThresh)
		s.DetUnclipRatio = float64(ocrDefaultDetUnclip)
		s.DetMinBoxArea = ocrDefaultDetMinArea
		s.DetMinBoxSide = ocrDefaultDetMinSide
		s.RecMaxWidth = ocrDefaultRecMaxWidth
	}
	return s
}

// ocrEngineSettings 是 OCR 引擎的性能/精度/GPU 设置。
// 它只影响本机 OCR 引擎，不写入脚本配置；模型目录固定使用默认的 mouseclick/ocr，
// 与 CPU/GPU 共用同一套 det.onnx / rec.onnx / 字典。
type ocrEngineSettings struct {
	Tier           string  `json:"tier,omitempty"` // speed / standard / accuracy / smalltext / custom
	Threads        int     `json:"threads"`        // 0=ONNX Runtime 默认
	MaxSideLen     int     `json:"maxSideLen"`     // 检测输入最长边
	DetThreshold   float64 `json:"detThreshold"`   // 检测概率图二值化阈值
	DetBoxThresh   float64 `json:"detBoxThresh"`   // 候选框平均概率阈值
	DetUnclipRatio float64 `json:"detUnclipRatio"` // DB 框扩张比例
	DetMinBoxArea  int     `json:"detMinBoxArea"`  // 候选连通域最小面积
	DetMinBoxSide  int     `json:"detMinBoxSide"`  // 候选框最小边
	RecMaxWidth    int     `json:"recMaxWidth"`    // 识别输入最大宽度
	RuntimePath    string  `json:"runtimePath,omitempty"`
	UseGPU         bool    `json:"useGpu"`
}

func defaultOCREngineSettings() ocrEngineSettings {
	s := ocrEngineSettings{Tier: ocrTierStandard}
	return s.applyOCRTier()
}

func ocrEngineClampFloat(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func (s ocrEngineSettings) normalized() ocrEngineSettings {
	s.Tier = strings.ToLower(strings.TrimSpace(s.Tier))
	if s.Tier == "" {
		s.Tier = ocrTierStandard
	}
	validTier := false
	for _, v := range ocrTierValues {
		if v == s.Tier {
			validTier = true
			break
		}
	}
	if !validTier {
		s.Tier = ocrTierStandard
	}
	s = s.applyOCRTier()
	s.Threads = ocrClampInt(s.Threads, 0, ocrEngineThreadsMax)
	if s.MaxSideLen <= 0 {
		s.MaxSideLen = ocrDefaultMaxSideLen
	}
	s.MaxSideLen = ocrClampInt(s.MaxSideLen, ocrEngineMaxSideMin, ocrEngineMaxSideMax)
	if s.DetThreshold <= 0 {
		s.DetThreshold = float64(ocrDefaultDetThreshold)
	}
	s.DetThreshold = ocrEngineClampFloat(s.DetThreshold, ocrEngineDetThreshMin, ocrEngineDetThreshMax)
	if s.DetBoxThresh <= 0 {
		s.DetBoxThresh = float64(ocrDefaultDetBoxThresh)
	}
	s.DetBoxThresh = ocrEngineClampFloat(s.DetBoxThresh, ocrEngineDetBoxMin, ocrEngineDetBoxMax)
	if s.DetUnclipRatio <= 0 {
		s.DetUnclipRatio = float64(ocrDefaultDetUnclip)
	}
	s.DetUnclipRatio = ocrEngineClampFloat(s.DetUnclipRatio, ocrEngineUnclipMin, ocrEngineUnclipMax)
	if s.DetMinBoxArea <= 0 {
		s.DetMinBoxArea = ocrDefaultDetMinArea
	}
	s.DetMinBoxArea = ocrClampInt(s.DetMinBoxArea, ocrEngineMinAreaMin, ocrEngineMinAreaMax)
	if s.DetMinBoxSide <= 0 {
		s.DetMinBoxSide = ocrDefaultDetMinSide
	}
	s.DetMinBoxSide = ocrClampInt(s.DetMinBoxSide, ocrEngineMinSideMin, ocrEngineMinSideMax)
	if s.RecMaxWidth <= 0 {
		s.RecMaxWidth = ocrDefaultRecMaxWidth
	}
	s.RecMaxWidth = ocrClampInt(s.RecMaxWidth, ocrEngineRecWidthMin, ocrEngineRecWidthMax)
	s.RuntimePath = strings.TrimSpace(s.RuntimePath)
	return s
}

func (s ocrEngineSettings) toOCRConfig() OCRConfig {
	runtimePath := s.RuntimePath
	if !s.UseGPU {
		runtimePath = "" // 不用 GPU 时回到内嵌 CPU 运行时，避免无谓加载大的 DirectML 运行库
	}
	return OCRConfig{
		RuntimePath:    runtimePath,
		Threads:        s.Threads,
		MaxSideLen:     s.MaxSideLen,
		DetThreshold:   float32(s.DetThreshold),
		DetBoxThresh:   float32(s.DetBoxThresh),
		DetUnclipRatio: float32(s.DetUnclipRatio),
		DetMinBoxArea:  s.DetMinBoxArea,
		DetMinBoxSide:  s.DetMinBoxSide,
		RecMaxWidth:    s.RecMaxWidth,
		UseDirectML:    s.UseGPU,
	}
}

func defaultConfig() appConfig {
	return appConfig{
		Rate:             defaultRate,
		Button:           buttonName(btnLeft),
		Hotkey:           hotkeyOptions[defaultHotkeyIndex].name,
		RecordHotkey:     hotkeyOptions[defaultRecordHotkeyIndex].name,
		Mode:             modeSingle,
		DoubleGap:        defaultDoubleGap,
		DoubleInterval:   defaultDoubleInterval,
		InputMode:        inputModeReal,
		RecordHideWindow: true,
		Sequence:         defaultSeqConfig(),
		OCRCondition:     defaultOCRConditionConfig(),
		OCR:              defaultOCREngineSettings(),
	}
}

func buttonName(b clickButton) string {
	switch b {
	case btnMiddle:
		return "middle"
	case btnRight:
		return "right"
	default:
		return "left"
	}
}

func parseButton(name string) clickButton {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "middle", "中键", "中":
		return btnMiddle
	case "right", "右键", "右":
		return btnRight
	default:
		return btnLeft
	}
}

func hotkeyIndex(name string) int {
	for i, opt := range hotkeyOptions {
		if strings.EqualFold(strings.TrimSpace(name), opt.name) {
			return i
		}
	}
	return defaultHotkeyIndex
}

// recordHotkeyIndex 录制热键的下标，空值或缺省时回退到默认 F10
func recordHotkeyIndex(name string) int {
	name = strings.TrimSpace(name)
	if name == "" {
		return defaultRecordHotkeyIndex
	}
	for i, opt := range hotkeyOptions {
		if strings.EqualFold(name, opt.name) {
			return i
		}
	}
	return defaultRecordHotkeyIndex
}

// pickRecordHotkey 从默认项开始找第一个不与启停热键重名的选项
func pickRecordHotkey(exclude string) string {
	for i := 0; i < len(hotkeyOptions); i++ {
		idx := (defaultRecordHotkeyIndex + i) % len(hotkeyOptions)
		if hotkeyOptions[idx].name != exclude {
			return hotkeyOptions[idx].name
		}
	}
	return hotkeyOptions[defaultRecordHotkeyIndex].name
}

// normalized 校验并回退非法值，避免手改配置后程序异常
func (c appConfig) normalized() appConfig {
	if c.Rate < minRate || c.Rate > maxRate {
		c.Rate = defaultRate
	}
	c.Button = buttonName(parseButton(c.Button))
	idx := hotkeyIndex(c.Hotkey)
	c.Hotkey = hotkeyOptions[idx].name
	recIdx := recordHotkeyIndex(c.RecordHotkey)
	c.RecordHotkey = hotkeyOptions[recIdx].name
	if c.RecordHotkey == c.Hotkey {
		c.RecordHotkey = pickRecordHotkey(c.Hotkey)
	}
	if c.Mode != modeSingle && c.Mode != modeDouble && c.Mode != modeScript {
		if c.Double {
			c.Mode = modeDouble
		} else {
			c.Mode = modeSingle
		}
	}
	c.Double = false
	if c.DoubleGap < minDoubleGap {
		c.DoubleGap = defaultDoubleGap
	}
	if c.DoubleGap > maxDoubleGap {
		c.DoubleGap = maxDoubleGap
	}
	if c.DoubleInterval < minDoubleInterval {
		c.DoubleInterval = defaultDoubleInterval
	}
	if c.DoubleInterval > maxDoubleInterval {
		c.DoubleInterval = maxDoubleInterval
	}
	if !c.Lock {
		c.LockX, c.LockY = 0, 0
	}
	c.Sequence = c.Sequence.normalized()
	c.Vision = c.Vision.normalized()
	c.OCRRegions = normalizeOCRRegions(c.OCRRegions)
	c.OCRCondition = c.OCRCondition.normalized()
	c.OCR = c.OCR.normalized()
	if c.InputMode != inputModeMessage {
		c.InputMode = inputModeReal
	}
	return c
}

// appDataDir 当前应用的数据目录。
// Windows 使用 %LOCALAPPDATA%\<应用名>，与框架 wv 的应用数据目录规则一致；
// macOS/Linux 使用系统配置目录。应用名取设计器注入的 app.Info.Name，手动构建时回退到 exe 名。
func appDataDir() string {
	var base string
	if runtime.GOOS == "windows" {
		base = os.Getenv("LOCALAPPDATA")
		if base == "" {
			if home, err := os.UserHomeDir(); err == nil {
				base = filepath.Join(home, "AppData", "Local")
			}
		}
	} else {
		base, _ = os.UserConfigDir()
	}
	if base == "" {
		base = "."
	}

	name := strings.TrimSpace(Info.Name)
	if name == "" {
		if exe, err := os.Executable(); err == nil {
			name = strings.TrimSuffix(filepath.Base(exe), filepath.Ext(exe))
		}
	}
	if name == "" {
		name = "mouseclick"
	}
	// 避免应用名里的路径分隔符把配置写到目录外
	name = strings.NewReplacer("\\", "-", "/", "-", ":", "-").Replace(name)
	return filepath.Join(base, name)
}

func configPath() string {
	return filepath.Join(appDataDir(), configFileName)
}

func loadAppConfig() appConfig {
	cfg := defaultConfig()
	data, err := os.ReadFile(configPath())
	if err != nil {
		return cfg
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return defaultConfig()
	}
	return cfg.normalized()
}

func saveAppConfig(cfg appConfig) error {
	if err := os.MkdirAll(appDataDir(), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	path := configPath()
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// configStore 缓存一份 UI 线程的配置，防抖写盘；关闭窗口时强制 flush
type configStore struct {
	mu      sync.Mutex
	writeMu sync.Mutex
	data    appConfig
	timer   *time.Timer
}

func (s *configStore) set(cfg appConfig) {
	s.mu.Lock()
	s.data = cfg
	s.mu.Unlock()
}

func (s *configStore) update(fn func(*appConfig)) {
	s.mu.Lock()
	fn(&s.data)
	s.mu.Unlock()
	s.schedule()
}

func (s *configStore) schedule() {
	s.mu.Lock()
	if s.timer != nil {
		s.timer.Stop()
	}
	s.timer = time.AfterFunc(300*time.Millisecond, s.flush)
	s.mu.Unlock()
}

func (s *configStore) flush() {
	s.mu.Lock()
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	cfg := s.data
	s.mu.Unlock()

	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_ = saveAppConfig(cfg)
}
