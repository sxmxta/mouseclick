// ==============================================================================
// Event handling and business logic can be added to this file
// Which is automatically created when it does not exist
// ==============================================================================

package app

import (
	"fmt"
	"time"

	"github.com/energye/lcl/api"
	"github.com/energye/lcl/lcl"
	"github.com/energye/lcl/types"
	"github.com/energye/lcl/types/colors"
	"github.com/energye/lcl/types/keys"
	"github.com/energye/lcl/types/messages"
)

const (
	hotkeyID              = 1
	recordHotkeyID        = 2      // 录制热键，与启停热键分开注册
	modNoRepeat           = 0x4000 // MOD_NOREPEAT，按住热键时不重复触发
	defaultRate           = 20     // 默认 20 次/秒
	minRate               = 1
	maxRate               = 50
	defaultDoubleGap      = 100 // 默认双击两次点击间隔 100 ms
	defaultDoubleInterval = 300 // 默认每组两次点击后等待 300 ms
	lockCaptionOn         = "锁定点击位置：已锁定 (%d, %d)"
	lockCaptionOff        = "锁定点击位置（勾选时固定为当前鼠标位置）"
	qqURL                 = "tencent://AddContact/?fromId=45&fromSubId=1&subcmd=all&uin=122798224"
	qqURLHTML             = "tencent://AddContact/?fromId=45&amp;fromSubId=1&amp;subcmd=all&amp;uin=122798224"
	hintHeight            = 38 // 底部提示固定两行，长文案自动换行不截断
)

type hotkeyOption struct {
	name string
	mod  uint32
	vk   uint32
}

var hotkeyOptions = []hotkeyOption{
	{"Ctrl+F8", modControl, uint32(keys.VkF8)},
	{"Ctrl+F9", modControl, uint32(keys.VkF9)},
	{"Ctrl+F10", modControl, uint32(keys.VkF10)},
	{"Alt+F8", modAlt, uint32(keys.VkF8)},
	{"Alt+F9", modAlt, uint32(keys.VkF9)},
	{"F8", 0, uint32(keys.VkF8)},
	{"F9", 0, uint32(keys.VkF9)},
	{"F10", 0, uint32(keys.VkF10)},
	{"F11", 0, uint32(keys.VkF11)},
	{"F12", 0, uint32(keys.VkF12)},
}

// defaultHotkeyIndex 默认 F8；游戏技能栏占用 F8 时可在下拉里切换 Ctrl+F8 / Alt+F8 等
const defaultHotkeyIndex = 5

// defaultRecordHotkeyIndex 默认 F10：按一下开始录，再按一下停
const defaultRecordHotkeyIndex = 7

type TForm1 struct {
	TForm1UI

	engine clicker

	hotkeyVK   uint32
	hotkeyMod  uint32
	hotkeyName string
	hotkeySet  bool

	recordHotkeyVK   uint32
	recordHotkeyMod  uint32
	recordHotkeyName string
	recordHotkeySet  bool

	shown bool

	trayIcon        lcl.ITrayIcon
	trayMenu        lcl.IPopupMenu
	trayToggleItem  lcl.IMenuItem
	forceExit       bool // 托盘“退出程序”时绕过关闭隐藏分支
	runtimeReleased bool // 退出清理只执行一次

	suppressHotkeyChange bool
	suppressRecKeyChange bool
	loadingConfig        bool
	cfg                  configStore
	lastButtonText       string
	lastCount            int64

	// 脚本（序列）模式
	RadioScript     lcl.IRadioButton
	PanelSeq        lcl.IPanel
	SeqScroll       lcl.IScrollBox
	ListSteps       lcl.IListBox
	EditX           lcl.IEdit
	EditY           lcl.IEdit
	EditX2          lcl.IEdit
	EditY2          lcl.IEdit
	EditParam       lcl.IEdit
	EditGap         lcl.IEdit
	EditRepeat      lcl.IEdit
	ComboAct        lcl.IComboBox
	ComboBtn        lcl.IComboBox
	ComboKey        lcl.IComboBox
	ComboLoop       lcl.IComboBox
	ComboRecKey     lcl.IComboBox
	lastActIdx      int32 // 上一次的动作类型，用于切到「走到坐标」时套用默认值
	LabelRecKey     lcl.ILabel
	CheckRecordHide lcl.ICheckBox
	recHide         bool
	EditLoopCnt     lcl.IEdit
	EditMaxDur      lcl.IEdit
	EditMaxClick    lcl.IEdit
	EditDelay       lcl.IEdit
	EditLoopGap     lcl.IEdit
	BtnStepAdd      lcl.IButton
	BtnStepApply    lcl.IButton
	BtnStepDel      lcl.IButton
	BtnStepUp       lcl.IButton
	BtnStepDown     lcl.IButton
	BtnStepClear    lcl.IButton
	BtnRecord       lcl.IButton
	BtnPickFrom     lcl.IButton
	BtnPickTo       lcl.IButton

	// 说明与分组标题（随动作显隐/改写）
	LabelSeqHead  lcl.ILabel // 模式说明（脚本模式顶部）
	LabelStepHead lcl.ILabel // ① 步骤
	LabelActHead  lcl.ILabel // ② 动作
	LabelPosStart lcl.ILabel
	LabelPosX1    lcl.ILabel
	LabelPosY1    lcl.ILabel
	LabelPosEnd   lcl.ILabel
	LabelPosX2    lcl.ILabel
	LabelPosY2    lcl.ILabel
	LabelKeyCap   lcl.ILabel
	LabelKeyTip   lcl.ILabel
	LabelBtn      lcl.ILabel
	LabelParam    lcl.ILabel
	LabelParamTip lcl.ILabel
	LabelGap      lcl.ILabel
	LabelGapMs    lcl.ILabel
	LabelRepeat   lcl.ILabel
	LabelRunHead  lcl.ILabel // ③ 运行
	LabelLoop     lcl.ILabel
	LabelLoopCnt  lcl.ILabel
	LabelMaxDur   lcl.ILabel
	LabelMaxSec   lcl.ILabel
	LabelMaxClick lcl.ILabel
	LabelDelay    lcl.ILabel
	LabelDelayTip lcl.ILabel
	LabelLoopGap  lcl.ILabel
	LabelGapSec   lcl.ILabel

	LabelSeqTip lcl.ILabel
	pickTimer   lcl.ITimer
	pickLeft    int
	pickTarget  int
	editingStep int32
	lastRunStep int32 // 运行中在列表里高亮的步骤号（1 起），0 表示未高亮
	seq         []seqStep
	seqCfg      seqConfig
	run         runner

	// 录制
	rec          recorder
	recTimer     lcl.ITimer
	recLeft      int
	recording    bool
	hintHoldTill time.Time

	// 识图走到坐标
	vision           visionConfig
	calib            *calibJob
	BtnVisionPick    lcl.IButton
	BtnMoveCalib     lcl.IButton
	BtnGlyphImport   lcl.IButton
	LabelVisionState lcl.ILabel // 目标行右侧的实时识别坐标（走到坐标动作时显示）
	visionStateTimer lcl.ITimer
	bindTimer        lcl.ITimer
	regionTimer      lcl.ITimer
	calibTimer       lcl.ITimer
	pickPollTimer    lcl.ITimer
	bindLeft         int
	regionLeft       int
	calibLeft        int
	regionPickStart  time.Time
	glyphPending     []glyphSeg
	lastVisionStatus string // 底部识图引导文案（变化时写一次日志）
	lastLiveNote     string // 实时识别失败原因（变化时写一次日志）

	// 输入方式（真实注入 / 窗口消息）
	LabelRoute    lcl.ILabel
	ComboBoxRoute lcl.IComboBox
	LabelRouteSeq lcl.ILabel
	ComboRouteSeq lcl.IComboBox
	LabelRouteTip lcl.ILabel
	BtnRouteBind  lcl.IButton
	suppressRoute bool

	// 脚本配置导入导出 + 执行日志面板（主窗右侧内嵌）
	BtnImportCfg  lcl.IButton
	BtnExportCfg  lcl.IButton
	BtnShowLog    lcl.IButton
	LogPanel      lcl.IPanel
	logMemo       lcl.IMemo
	logSeenTotal  int64
	logOpen       bool
	logShownLen   int32 // 面板里已显示的字符数（增量滚动定位用）
	logLineLens   []int // 面板里每行长度（裁剪旧行时同步扣减）
	BtnLogClose   lcl.IButton
	BtnLogClear   lcl.IButton
	BtnLogRefresh lcl.IButton
	BtnLogOpen    lcl.IButton

	// 使用说明（非模态小窗，开着不影响操作）
	BtnHelp  lcl.IButton
	HelpForm lcl.IForm
	HelpMemo lcl.IMemo

	// 每步的画面生效校验
	CheckVerify      lcl.ICheckBox
	BtnVerifyPick    lcl.IButton
	LabelVerifyRetry lcl.ILabel
	EditVerifyRetry  lcl.IEdit
	LabelVerifyInfo  lcl.ILabel
	verifyBufX       int32
	verifyBufY       int32
	verifyBufW       int32
	verifyBufH       int32
	regionPickKind   int // 1=坐标区 2=校验区

	// 字形学习：置顶输入条 + 连续采字
	GlyphPrompt      lcl.IForm
	GlyphPromptLabel lcl.ILabel
	GlyphPromptEdit  lcl.IEdit
	harvestTimer     lcl.ITimer
	harvestActive    bool
	harvestDeadline  time.Time
	harvestSig       string
	harvestStable    int
	harvestErrs      int

	// 连点模式的 OCR 停止条件（入口、设置窗口、配置草稿）
	ocrConditionUI
	// OCR 引擎设置（识别档位 / GPU 自动下载）
	ocrEngineUI
}

// OnFormCreate 窗体初始化事件
func (m *TForm1) OnFormCreate(sender lcl.IObject) {
	m.SetBorderStyleToFormBorderStyle(types.BsSingle)
	m.SetPosition(types.PoScreenCenter)
	m.EnabledMaximize(false)
	m.SetColor(colors.RGBToColor(246, 247, 250))
	m.Font().SetName("微软雅黑")
	m.Font().SetSize(9)

	m.applyStyle()
	m.initHotkey()
	m.engine.init(defaultRate)
	m.engine.setButton(btnLeft)
	m.initSequenceUI()
	m.initOCRConditionUI()
	m.applyConfig(loadAppConfig())

	m.RadioLeft.SetOnClick(func(lcl.IObject) { m.syncButton(); m.rememberButton() })
	m.RadioMiddle.SetOnClick(func(lcl.IObject) { m.syncButton(); m.rememberButton() })
	m.RadioRight.SetOnClick(func(lcl.IObject) { m.syncButton(); m.rememberButton() })

	m.RadioSingle.SetOnClick(func(lcl.IObject) { m.setMode(modeSingle) })
	m.RadioDouble.SetOnClick(func(lcl.IObject) { m.setMode(modeDouble) })

	m.TrackBarSpeed.SetOnChange(func(lcl.IObject) {
		rate := int(m.TrackBarSpeed.Position())
		if rate < minRate {
			rate = minRate
		}
		if rate > maxRate {
			rate = maxRate
		}
		m.engine.setRate(rate)
		m.updateTimingLabels()
		m.rememberRate(rate)
	})

	m.TrackBarDoubleGap.SetOnChange(func(lcl.IObject) {
		gap := int(m.TrackBarDoubleGap.Position())
		if gap < minDoubleGap {
			gap = minDoubleGap
		}
		if gap > maxDoubleGap {
			gap = maxDoubleGap
		}
		m.engine.setDoubleGap(gap)
		m.updateTimingLabels()
		if !m.loadingConfig {
			m.cfg.update(func(c *appConfig) { c.DoubleGap = gap })
		}
	})

	m.TrackBarDoubleInterval.SetOnChange(func(lcl.IObject) {
		interval := int(m.TrackBarDoubleInterval.Position())
		if interval < minDoubleInterval {
			interval = minDoubleInterval
		}
		if interval > maxDoubleInterval {
			interval = maxDoubleInterval
		}
		m.engine.setDoubleInterval(interval)
		m.updateTimingLabels()
		if !m.loadingConfig {
			m.cfg.update(func(c *appConfig) { c.DoubleInterval = interval })
		}
	})

	m.CheckBoxLock.SetOnClick(func(lcl.IObject) {
		if m.CheckBoxLock.Checked() {
			pos := lcl.Mouse.CursorPos()
			m.engine.setFixed(true, pos.X, pos.Y)
			m.CheckBoxLock.SetCaption(fmt.Sprintf(lockCaptionOn, pos.X, pos.Y))
			m.cfg.update(func(c *appConfig) {
				c.Lock = true
				c.LockX, c.LockY = pos.X, pos.Y
			})
		} else {
			m.engine.setFixed(false, 0, 0)
			m.CheckBoxLock.SetCaption(lockCaptionOff)
			m.cfg.update(func(c *appConfig) {
				c.Lock = false
				c.LockX, c.LockY = 0, 0
			})
		}
	})

	m.CheckBoxCloseToTray.SetOnClick(func(lcl.IObject) {
		m.cfg.update(func(c *appConfig) {
			c.CloseToTray = m.CheckBoxCloseToTray.Checked()
		})
	})

	m.LinkGitHub.SetOnLinkClick(func(sender lcl.IObject, link string, linkType types.TSysLinkType) {
		if linkType == types.SltURL {
			api.SysOpen(qqURL)
		}
	})
	m.LinkGitHub.SetCaption("<a href=\"" + qqURLHTML + "\">QQ:122798224</a>")
	m.LinkGitHub.SetHint("点击加 QQ：" + qqURL)
	m.LinkGitHub.SetShowHint(true)

	m.ButtonToggle.SetOnClick(func(lcl.IObject) { m.toggle() })

	m.TimerUI.SetOnTimer(func(lcl.IObject) { m.refreshUI() })

	m.SetOnWndProc(func(theMessage *types.TLMessage) {
		if theMessage.Msg == messages.WM_HOTKEY {
			recLog("wm_hotkey id=%d", int32(theMessage.WParam))
			switch int32(theMessage.WParam) {
			case hotkeyID:
				m.onHotkeyPress()
			case recordHotkeyID:
				m.onRecordHotkey()
			}
		}
		m.InheritedWndProc(theMessage)
	})

	m.lastButtonText = m.ButtonToggle.Caption()
	m.refreshUI()
}

// OnShow 窗体显示事件
func (m *TForm1) OnShow(sender lcl.IObject) {
	if m.shown {
		return
	}
	m.shown = true
	m.initTray()
	// 先装全局键盘钩子：游戏里 RegisterHotKey 收不到按键，钩子能收到
	if !startHotkeyHook(uintptr(m.Handle())) {
		recLog("hotkey hook unavailable, fallback to RegisterHotKey")
	}
	if !m.applyHotkey(m.hotkeyVK, m.hotkeyMod, m.hotkeyName) {
		m.showHint("热键 "+m.hotkeyName+" 注册失败，可能被其他程序占用，请换一个", true)
	}
	if !m.applyRecordHotkey(m.recordHotkeyVK, m.recordHotkeyMod, m.recordHotkeyName) {
		m.showHint("录制热键 "+m.recordHotkeyName+" 注册失败，可能被其他程序占用，请在脚本模式里换一个", true)
	}
}

// OnCloseQuery 窗口关闭事件：勾选“关闭隐藏窗口”时只隐藏，否则真正退出。
// 托盘菜单的退出会先设置 forceExit，因此不会被这里的隐藏逻辑拦住。
func (m *TForm1) OnCloseQuery(sender lcl.IObject, canClose *bool) {
	if !m.forceExit && m.CheckBoxCloseToTray.Checked() {
		*canClose = false
		m.persistSequence() // 先自动保存当前编辑并写入配置缓存，再 flush
		m.cfg.flush()
		m.hideMainWindow()
		return
	}
	m.releaseRuntime()
	*canClose = true
}

func (m *TForm1) applyStyle() {
	m.LabelStatus.SetParentFont(false)
	m.LabelStatus.Font().SetSize(13)
	m.LabelStatus.Font().SetBold(true)
	m.LabelStatus.Font().SetColor(statusColor(stateStopped))

	m.LabelCount.SetParentFont(false)

	m.LabelKey.SetParentFont(false)
	m.LabelKey.Font().SetColor(colors.RGBToColor(70, 74, 80))

	m.LabelMode.SetParentFont(false)
	m.LabelMode.Font().SetColor(colors.RGBToColor(70, 74, 80))

	m.LabelHotkey.SetParentFont(false)
	m.LabelHotkey.Font().SetColor(colors.RGBToColor(70, 74, 80))

	m.LabelSpeed.SetParentFont(false)
	m.LabelSpeed.Font().SetColor(colors.RGBToColor(70, 74, 80))

	m.ButtonToggle.SetParentFont(false)
	m.ButtonToggle.Font().SetSize(12)
	m.ButtonToggle.Font().SetBold(true)

	m.LabelDoubleGap.SetParentFont(false)
	m.LabelDoubleGap.Font().SetColor(colors.RGBToColor(70, 74, 80))

	m.LabelDoubleInterval.SetParentFont(false)
	m.LabelDoubleInterval.Font().SetColor(colors.RGBToColor(70, 74, 80))

	m.LabelHint.SetParentFont(false)
	m.LabelHint.SetWordWrap(true)
	m.LabelHint.SetHeight(hintHeight)
	m.LinkGitHub.SetParentFont(false)
	m.LinkGitHub.Font().SetColor(colors.RGBToColor(0, 102, 204))
}

func (m *TForm1) initHotkey() {
	opt := hotkeyOptions[defaultHotkeyIndex]
	m.hotkeyName = opt.name
	m.hotkeyVK = opt.vk
	m.hotkeyMod = opt.mod

	for _, item := range hotkeyOptions {
		m.ComboBoxHotkey.Items().Add(item.name)
	}
	m.suppressHotkeyChange = true
	m.ComboBoxHotkey.SetItemIndex(defaultHotkeyIndex)
	m.suppressHotkeyChange = false
	m.ComboBoxHotkey.SetOnChange(func(lcl.IObject) { m.onHotkeyChanged() })
}

// applyConfig 把持久化配置应用到界面和引擎；调用时事件处理器尚未绑定
func (m *TForm1) applyConfig(cfg appConfig) {
	m.loadingConfig = true
	defer func() { m.loadingConfig = false }()

	cfg = cfg.normalized()
	m.TrackBarSpeed.SetPosition(int32(cfg.Rate))
	m.engine.setRate(cfg.Rate)

	m.RadioSingle.SetChecked(cfg.Mode == modeSingle)
	m.RadioDouble.SetChecked(cfg.Mode == modeDouble)
	if m.RadioScript != nil {
		m.RadioScript.SetChecked(cfg.Mode == modeScript)
	}
	m.TrackBarDoubleGap.SetPosition(int32(cfg.DoubleGap))
	m.TrackBarDoubleInterval.SetPosition(int32(cfg.DoubleInterval))
	m.engine.setDouble(cfg.Mode == modeDouble)
	m.engine.setDoubleGap(cfg.DoubleGap)
	m.engine.setDoubleInterval(cfg.DoubleInterval)

	btn := parseButton(cfg.Button)
	m.engine.setButton(btn)
	m.RadioLeft.SetChecked(btn == btnLeft)
	m.RadioMiddle.SetChecked(btn == btnMiddle)
	m.RadioRight.SetChecked(btn == btnRight)

	idx := hotkeyIndex(cfg.Hotkey)
	m.suppressHotkeyChange = true
	m.ComboBoxHotkey.SetItemIndex(int32(idx))
	m.suppressHotkeyChange = false
	opt := hotkeyOptions[idx]
	m.hotkeyVK, m.hotkeyMod, m.hotkeyName = opt.vk, opt.mod, opt.name

	recIdx := recordHotkeyIndex(cfg.RecordHotkey)
	if m.ComboRecKey != nil {
		m.suppressRecKeyChange = true
		m.ComboRecKey.SetItemIndex(int32(recIdx))
		m.suppressRecKeyChange = false
	}
	recOpt := hotkeyOptions[recIdx]
	m.recordHotkeyVK, m.recordHotkeyMod, m.recordHotkeyName = recOpt.vk, recOpt.mod, recOpt.name

	if cfg.Lock {
		m.CheckBoxLock.SetChecked(true)
		m.engine.setFixed(true, cfg.LockX, cfg.LockY)
		m.CheckBoxLock.SetCaption(fmt.Sprintf(lockCaptionOn, cfg.LockX, cfg.LockY))
	} else {
		m.CheckBoxLock.SetChecked(false)
		m.engine.setFixed(false, 0, 0)
		m.CheckBoxLock.SetCaption(lockCaptionOff)
	}
	m.CheckBoxCloseToTray.SetChecked(cfg.CloseToTray)
	if m.CheckRecordHide != nil {
		m.CheckRecordHide.SetChecked(cfg.RecordHideWindow)
	}
	m.applySeqConfig(cfg.Sequence)
	m.applyVisionConfig(cfg.Vision)
	m.ocrRegions = cloneOCRRegions(cfg.OCRRegions)
	m.ocrCond = cfg.OCRCondition.clone()
	m.applyOCREngineSettings(cfg.OCR)
	cfg.OCR = m.ocrEngine // 本机无法使用的 GPU 运行库路径会被清空
	setInputRouteByName(cfg.InputMode)
	m.syncRouteCombos(cfg.InputMode)
	m.applyModeUI()
	m.cfg.set(cfg)
}

func (m *TForm1) isDoubleMode() bool {
	return m.RadioDouble.Checked()
}

func (m *TForm1) isScriptMode() bool {
	return m.RadioScript != nil && m.RadioScript.Checked()
}

// applyModeUI 按当前模式切换配置面板，并调整公共控件的位置和窗口高度
func (m *TForm1) applyModeUI() {
	script := m.isScriptMode()
	double := m.isDoubleMode()
	m.lastCount = -1 // 强制刷新计数文字（脚本模式显示"已执行"）

	// 常规参数控件：脚本模式整体隐藏
	m.LabelKey.SetVisible(!script)
	m.PanelKey.SetVisible(!script)
	m.LabelHotkey.SetVisible(!script)
	m.ComboBoxHotkey.SetVisible(!script)
	if m.LabelRoute != nil {
		m.LabelRoute.SetVisible(!script)
	}
	if m.ComboBoxRoute != nil {
		m.ComboBoxRoute.SetVisible(!script)
	}
	m.CheckBoxLock.SetVisible(!script)
	m.LinkGitHub.SetVisible(true)

	m.LabelSpeed.SetVisible(!script && !double)
	m.TrackBarSpeed.SetVisible(!script && !double)
	m.LabelDoubleGap.SetVisible(!script && double)
	m.TrackBarDoubleGap.SetVisible(!script && double)
	m.LabelDoubleInterval.SetVisible(!script && double)
	m.TrackBarDoubleInterval.SetVisible(!script && double)

	// 模式单选按钮始终可见
	m.LabelMode.SetVisible(true)
	m.RadioSingle.SetVisible(true)
	m.RadioDouble.SetVisible(true)
	if m.RadioScript != nil {
		m.RadioScript.SetVisible(true)
	}
	if m.PanelSeq != nil {
		m.PanelSeq.SetVisible(script)
	}

	if script {
		m.hideOCRConditionSettings()
		m.hideOCREngineSettings()
		m.layoutOCRConditionRow(0) // 脚本模式隐藏 OCR 行和状态行
		m.lastOCRHintKey = ""
		m.showSeqMode(true)
		m.layoutSeqWindow()
		m.updateTimingLabels()
		return
	}
	m.showSeqMode(false)
	if m.visionStateTimer != nil {
		m.visionStateTimer.SetEnabled(false)
	}
	if m.LabelVisionState != nil {
		m.LabelVisionState.SetVisible(false)
	}

	var delta, extra int32
	if !double {
		delta = -56 // 单击面板更矮，公共控件整体上移
		extra = 30  // 连点模式额外显示一行 OCR 停止条件
	}
	m.LabelHotkey.SetTop(244 + delta)
	m.ComboBoxHotkey.SetTop(240 + delta)
	m.LabelRoute.SetTop(244 + delta)
	m.ComboBoxRoute.SetTop(240 + delta)
	m.CheckBoxLock.SetTop(275 + delta)
	m.layoutOCRConditionRow(275 + delta + 27)
	m.ButtonToggle.SetTop(315 + delta + extra)
	m.LabelHint.SetTop(371 + delta + extra)
	m.LinkGitHub.SetTop(371 + delta + extra + hintHeight + 6)
	if double {
		m.SetHeight(447)
		m.syncLogPanel()
		m.showHint("双击：两下为一组，组间等待 · "+m.hotkeyName+" 开始 / 再按暂停", false)
	} else {
		m.SetHeight(391 + extra)
		m.syncLogPanel()
		m.showHint("连点：在鼠标位置持续点击 · "+m.hotkeyName+" 开始 / 再按暂停", false)
	}
	m.refreshOCRConditionUI()
	m.updateTimingLabels()
}

// setMode 切换单击/双击/脚本模式；三种模式的参数各自保留
func (m *TForm1) setMode(mode string) {
	if m.isScriptMode() && mode != modeScript {
		// 离开脚本模式前自动保存当前行，避免切走丢改动
		if _, ok, why := m.commitCurrentStepFields(); !ok {
			m.showHint("离开脚本模式："+why+"（该行修改未保存）", true)
		} else {
			m.persistSequence()
		}
	}
	m.cancelCalib()
	m.abortGlyphLearning()
	m.hideOCRConditionSettings()
	m.hideOCREngineSettings()
	m.engine.clearOCRConditionStatus()
	m.lastOCRHintKey = ""
	if mode == modeScript {
		m.engine.stop()
		m.run.stop()
		m.run.clearResult()
		m.RadioScript.SetChecked(true)
		m.RadioSingle.SetChecked(false)
		m.RadioDouble.SetChecked(false)
	} else {
		m.run.stop()
		m.run.clearResult()
		if mode == modeDouble {
			m.RadioDouble.SetChecked(true)
			m.RadioSingle.SetChecked(false)
		} else {
			m.RadioSingle.SetChecked(true)
			m.RadioDouble.SetChecked(false)
		}
		if m.RadioScript != nil {
			m.RadioScript.SetChecked(false)
		}
		m.engine.setDouble(mode == modeDouble)
	}
	m.applyModeUI()
	if !m.loadingConfig {
		m.cfg.update(func(c *appConfig) { c.Mode = mode })
	}
}

func (m *TForm1) updateTimingLabels() {
	rate := int(m.TrackBarSpeed.Position())
	gap := int(m.TrackBarDoubleGap.Position())
	interval := int(m.TrackBarDoubleInterval.Position())
	m.LabelSpeed.SetCaption(rateText(rate))
	m.LabelDoubleGap.SetCaption(fmt.Sprintf("双击间隔：%d ms（30–300，两次点击之间）", gap))
	m.LabelDoubleInterval.SetCaption(fmt.Sprintf("组间隔：%d ms（20–1000，两组之间）", interval))
}

func (m *TForm1) selectedButton() clickButton {
	switch {
	case m.RadioMiddle.Checked():
		return btnMiddle
	case m.RadioRight.Checked():
		return btnRight
	default:
		return btnLeft
	}
}

func (m *TForm1) rememberButton() {
	if m.loadingConfig {
		return
	}
	b := m.selectedButton()
	m.cfg.update(func(c *appConfig) { c.Button = buttonName(b) })
}

func (m *TForm1) rememberRate(rate int) {
	if m.loadingConfig {
		return
	}
	m.cfg.update(func(c *appConfig) { c.Rate = rate })
}

func (m *TForm1) syncButton() {
	m.engine.setButton(m.selectedButton())
}

func (m *TForm1) toggle() {
	if m.gpuDownloading {
		m.showHint("GPU 运行库下载中，请稍候再开始", true)
		return
	}
	if m.isScriptMode() {
		if m.calib != nil {
			m.cancelCalib()
			m.showHint("移动校准已取消，再按一次开始脚本", false)
			m.refreshUI()
			return
		}
		if m.run.state() == stateStopped {
			if _, ok, why := m.commitCurrentStepFields(); !ok {
				m.showHint(why, true)
				return
			}
			cfg := m.readSeqConfigFromUI()
			if len(cfg.Steps) == 0 {
				m.showHint("请先添加至少一个步骤", true)
				return
			}
			m.abortGlyphLearning()
			m.hideOCRConditionSettings()
			m.hideOCREngineSettings()
			m.persistSequence()
			if msg := m.movePreflight(cfg.Steps); msg != "" {
				slogf("启动被预检拦截：%s", msg)
				m.showHint(msg, true)
				return
			}
			if !m.run.start(cfg, m.vision) {
				m.showHint("启动失败：序列为空", true)
				return
			}
		} else {
			m.run.stop()
		}
		m.refreshUI()
		return
	}
	if m.engine.state() == stateStopped {
		m.hideOCRConditionSettings()
		m.hideOCREngineSettings()
		if m.ocrCond.Enabled && !m.isDoubleMode() {
			req, why := m.prepareOCRStart()
			if why != "" {
				m.engine.clearOCRConditionStatus()
				m.showHint(why, true)
				m.refreshUI()
				return
			}
			m.lastOCRHintKey = ""
			m.engine.clearOCRConditionStatus()
			if !m.engine.startWithOCR(req) {
				m.showHint("启动失败：连点器已在运行", true)
			} else {
				m.showHint("连点中 · OCR 条件已启用（状态见 OCR 行下方）", false)
			}
		} else {
			m.lastOCRHintKey = ""
			m.engine.clearOCRConditionStatus()
			if !m.engine.start() {
				m.showHint("启动失败：连点器已在运行", true)
			}
		}
	} else {
		m.engine.stop()
	}
	m.refreshUI()
}

// movePreflight 脚本里有走到坐标步骤时，启动前先确认绑定/坐标区/字形/校准都齐了，
// 避免跑到一半才失败
func (m *TForm1) movePreflight(steps []seqStep) string {
	need := false
	for _, st := range steps {
		if st.Action == actMove {
			need = true
			break
		}
	}
	if !need {
		return ""
	}
	v := m.vision
	if v.Process == "" && v.Pid == 0 {
		return "步骤里有自动走到坐标：先在「输入方式」行点「绑定窗口」"
	}
	if !v.coordsReady() {
		return "步骤里有自动走到坐标：先「框选坐标位置」坐标区"
	}
	if v.useOCR() {
		if _, err := DefaultOCREngine(); err != nil {
			return "步骤里有自动走到坐标：本地 OCR 初始化失败：" + err.Error()
		}
		if inputRouteCurrent() == routeMessage {
			if messageTargetBound() {
				if msg := ocrPreflightTargetWindow(v.Process, v.Pid); msg != "" {
					return msg
				}
			} else {
				return "OCR 走位需要目标画面可见：窗口消息模式请先绑定窗口并切到游戏前台"
			}
		}
	}
	if !v.Calibrated {
		return "步骤里有自动走到坐标：先「校准移动」"
	}
	return ""
}

func (m *TForm1) onHotkeyChanged() {
	if m.suppressHotkeyChange {
		return
	}
	idx := int(m.ComboBoxHotkey.ItemIndex())
	if idx < 0 || idx >= len(hotkeyOptions) {
		return
	}
	opt := hotkeyOptions[idx]
	oldName, oldVK, oldMod := m.hotkeyName, m.hotkeyVK, m.hotkeyMod

	// 新启停键正好是当前录制键时，先把自己注册的录制键挪开；
	// 否则 RegisterHotKey 会被本进程的录制热键占住，直接失败。
	recMoved := false
	oldRecName, oldRecVK, oldRecMod := m.recordHotkeyName, m.recordHotkeyVK, m.recordHotkeyMod
	var movedRec hotkeyOption
	if opt.name == m.recordHotkeyName {
		movedRec = hotkeyOptions[recordHotkeyIndex(pickRecordHotkey(opt.name))]
		if !m.applyRecordHotkey(movedRec.vk, movedRec.mod, movedRec.name) {
			m.syncHotkeyCombo(oldName)
			m.showHint("换不了录制热键，启停热键保持 "+oldName+" 不变", true)
			return
		}
		recMoved = true
	}

	if m.applyHotkey(opt.vk, opt.mod, opt.name) {
		m.cfg.update(func(c *appConfig) { c.Hotkey = opt.name })
		if recMoved {
			m.syncRecKeyCombo(movedRec.name)
			m.cfg.update(func(c *appConfig) { c.RecordHotkey = movedRec.name })
			m.showHint("录制热键已改为 "+movedRec.name+"，避免和启停热键重复", false)
		}
		return
	}

	// 注册失败：回滚下拉框并恢复原热键；刚才挪过的录制键也恢复
	m.syncHotkeyCombo(oldName)
	m.applyHotkey(oldVK, oldMod, oldName)
	if recMoved {
		if m.applyRecordHotkey(oldRecVK, oldRecMod, oldRecName) {
			m.syncRecKeyCombo(oldRecName)
		} else {
			// 原键已被别的程序抢占，就保留刚才挪到的键，至少录制还能用
			m.applyRecordHotkey(movedRec.vk, movedRec.mod, movedRec.name)
			m.syncRecKeyCombo(movedRec.name)
		}
	}
	m.showHint("热键 "+opt.name+" 注册失败，可能被其他程序占用", true)
}

func (m *TForm1) syncHotkeyCombo(name string) {
	if m.ComboBoxHotkey == nil {
		return
	}
	m.suppressHotkeyChange = true
	for i, item := range hotkeyOptions {
		if item.name == name {
			m.ComboBoxHotkey.SetItemIndex(int32(i))
			break
		}
	}
	m.suppressHotkeyChange = false
}

// onRecordHotkeyChanged 录制热键下拉变化：不能和启停热键重复，注册失败要回滚
func (m *TForm1) onRecordHotkeyChanged() {
	if m.suppressRecKeyChange || m.ComboRecKey == nil {
		return
	}
	idx := int(m.ComboRecKey.ItemIndex())
	if idx < 0 || idx >= len(hotkeyOptions) {
		return
	}
	oldName, oldVK, oldMod := m.recordHotkeyName, m.recordHotkeyVK, m.recordHotkeyMod
	opt := hotkeyOptions[idx]
	if opt.name == m.hotkeyName {
		m.syncRecKeyCombo(oldName)
		m.showHint("录制热键不能和启停热键相同", true)
		return
	}
	if m.applyRecordHotkey(opt.vk, opt.mod, opt.name) {
		m.cfg.update(func(c *appConfig) { c.RecordHotkey = opt.name })
		m.showHint("录制热键已改为 "+opt.name, false)
		return
	}
	m.syncRecKeyCombo(oldName)
	m.applyRecordHotkey(oldVK, oldMod, oldName)
	m.showHint("录制热键 "+opt.name+" 注册失败，可能被其他程序占用", true)
}

func (m *TForm1) syncRecKeyCombo(name string) {
	if m.ComboRecKey == nil {
		return
	}
	m.suppressRecKeyChange = true
	m.ComboRecKey.SetItemIndex(int32(recordHotkeyIndex(name)))
	m.suppressRecKeyChange = false
}

func (m *TForm1) applyRecordHotkey(vk, mod uint32, name string) bool {
	if hotkeyHookInstalled() {
		// 早期钩子安装失败时可能注册过系统热键，切到钩子模式前先注销，避免双重触发
		unregisterHotKey(uintptr(m.Handle()), recordHotkeyID)
		setHotkeyBinding(recordHotkeyID, vk, mod)
		m.recordHotkeySet = true
		m.recordHotkeyVK = vk
		m.recordHotkeyMod = mod
		m.recordHotkeyName = name
		recLog("record hotkey ok (hook): %s vk=%d mod=0x%x", name, vk, mod)
		return true
	}
	if m.recordHotkeySet {
		unregisterHotKey(uintptr(m.Handle()), recordHotkeyID)
		m.recordHotkeySet = false
	}
	if registerHotKey(uintptr(m.Handle()), recordHotkeyID, vk, mod) {
		m.recordHotkeySet = true
		m.recordHotkeyVK = vk
		m.recordHotkeyMod = mod
		m.recordHotkeyName = name
		recLog("record hotkey ok: %s vk=%d mod=0x%x", name, vk, mod)
		return true
	}
	recLog("record hotkey failed: %s vk=%d mod=0x%x", name, vk, mod)
	return false
}

func (m *TForm1) applyHotkey(vk, mod uint32, name string) bool {
	if hotkeyHookInstalled() {
		// 早期钩子安装失败时可能注册过系统热键，切到钩子模式前先注销，避免双重触发
		unregisterHotKey(uintptr(m.Handle()), hotkeyID)
		setHotkeyBinding(hotkeyID, vk, mod)
		m.hotkeySet = true
		m.hotkeyVK = vk
		m.hotkeyMod = mod
		m.hotkeyName = name
		m.updateHotkeyTexts()
		recLog("start hotkey ok (hook): %s vk=%d mod=0x%x", name, vk, mod)
		return true
	}
	if m.hotkeySet {
		unregisterHotKey(uintptr(m.Handle()), hotkeyID)
		m.hotkeySet = false
	}
	if registerHotKey(uintptr(m.Handle()), hotkeyID, vk, mod) {
		m.hotkeySet = true
		m.hotkeyVK = vk
		m.hotkeyMod = mod
		m.hotkeyName = name
		m.updateHotkeyTexts()
		return true
	}
	return false
}

func (m *TForm1) updateHotkeyTexts() {
	if m.isScriptMode() {
		if m.run.state() == stateStopped {
			m.ButtonToggle.SetCaption("开始脚本 (" + m.hotkeyName + ")")
			m.lastButtonText = m.ButtonToggle.Caption()
		}
		m.showHint("按 "+m.hotkeyName+" 运行 · "+m.recordHotkeyName+" 录制 · Esc 急停", false)
		return
	}
	if m.engine.state() == stateStopped {
		m.ButtonToggle.SetCaption("开始 (" + m.hotkeyName + ")")
		m.lastButtonText = m.ButtonToggle.Caption()
	}
	if m.isDoubleMode() {
		m.showHint("双击：两下为一组，组间等待 · "+m.hotkeyName+" 开始 / 再按暂停", false)
	} else {
		m.showHint("连点：在鼠标位置持续点击 · "+m.hotkeyName+" 开始 / 再按暂停", false)
	}
}

func (m *TForm1) showHint(text string, isError bool) {
	if m.LabelHint.Caption() != text {
		m.LabelHint.SetCaption(text)
	}
	if isError {
		m.LabelHint.Font().SetColor(colors.RGBToColor(200, 60, 60))
		// 报错停在界面上多留几秒，避免被周期刷新的空闲提示立刻覆盖
		if m.run.state() == stateStopped {
			m.hintHoldTill = time.Now().Add(4 * time.Second)
		}
	} else {
		m.LabelHint.Font().SetColor(colors.RGBToColor(0, 70, 200))
	}
}

func (m *TForm1) refreshUI() {
	if m.logOpen {
		m.refreshLogView()
	}
	script := m.isScriptMode()
	state := m.engine.state()
	n := m.engine.clicks()
	if script {
		state = m.run.state()
		n = m.run.clicks()
	}
	var text, btnText string
	switch state {
	case stateRunning:
		text = "● 运行中"
		if script {
			btnText = "停止脚本 (" + m.hotkeyName + ")"
		} else {
			btnText = "暂停 (" + m.hotkeyName + ")"
		}
	case stateArming:
		text = "● 即将开始…"
		if script {
			btnText = "取消启动 (" + m.hotkeyName + ")"
		} else {
			btnText = "取消 (" + m.hotkeyName + ")"
		}
	default:
		text = "● 已暂停"
		if script {
			btnText = "开始脚本 (" + m.hotkeyName + ")"
		} else {
			btnText = "开始 (" + m.hotkeyName + ")"
		}
	}
	if m.LabelStatus.Caption() != text {
		m.LabelStatus.SetCaption(text)
		m.LabelStatus.Font().SetColor(statusColor(state))
	}
	if btnText != m.lastButtonText {
		m.ButtonToggle.SetCaption(btnText)
		m.lastButtonText = btnText
	}
	if n != m.lastCount {
		m.lastCount = n
		if script {
			m.LabelCount.SetCaption(fmt.Sprintf("已执行 %d 次", n))
		} else {
			m.LabelCount.SetCaption(fmt.Sprintf("已点击 %d 次", n))
		}
	}
	if script {
		m.pollCalibJob()
		m.refreshSeqHint(state, n)
		m.highlightRunningStep(state)
	} else {
		m.refreshOCRConditionUI()
		m.refreshOCRHint(state, n)
	}
}

// refreshSeqHint 脚本模式下把进度写到底部提示
func (m *TForm1) refreshSeqHint(state runState, clicked int64) {
	if m.pickLeft > 0 {
		return // 取点倒计时期间不覆盖提示
	}
	if m.recording || m.recTimer.Enabled() {
		return // 录制与倒计时期间保留录制提示
	}
	if m.bindTimer.Enabled() || m.regionTimer.Enabled() || m.calibTimer.Enabled() || m.pickPollTimer.Enabled() {
		return // 绑定 / 框选 / 校准倒计时期间保留各自的提示
	}
	if m.calib != nil {
		m.showHint("移动校准："+m.calib.statusText()+"（Esc 取消）", false)
		return
	}
	step, total, loop, reason := m.run.progress()
	// 失败原因要立即显示，不能被“刚录完 / 刚绑定”的临时提示压住
	if state == stateStopped && (reason == limitMoveFail || reason == limitStepFail) {
		msg := m.run.failReason()
		if msg == "" {
			msg = "步骤执行失败"
		}
		m.showHint(msg, true)
		return
	}
	// 连续采字进行中：底部持续显示缺哪些数字
	if state == stateStopped && m.harvestActive && !m.promptVisible() {
		m.showHint(m.harvestStatusText(), false)
		return
	}
	if state == stateStopped && !m.hintHoldTill.IsZero() && time.Now().Before(m.hintHoldTill) {
		return // 停止状态下，刚录完 / 刚报错的提示多留一会儿
	}
	switch state {
	case stateRunning:
		if m.stepActionAt(step) == actMove {
			info := m.run.moveInfoText()
			if info == "" {
				info = "自动走到坐标：正在读取当前坐标…"
			}
			m.showHint(info+"（Esc 急停）", false)
			return
		}
		m.showHint(fmt.Sprintf("第 %d/%d 步 · 第 %d 轮 · 已执行 %d 次（Esc 急停）", step, total, loop, clicked), false)
	case stateArming:
		m.showHint("延迟启动中，按热键可取消", false)
	default:
		switch reason {
		case limitDuration:
			m.showHint("已到总时长，自动停止", false)
		case limitClicks:
			m.showHint("已达执行次数上限，自动停止", false)
		case limitEscape:
			m.showHint("Esc 急停，已停止", false)
		case limitDone:
			m.showHint("序列已跑完，自动停止", false)
		default:
			if m.ComboAct.ItemIndex() == actMoveIndex && m.PanelSeq.Visible() {
				if s := m.visionStatusText(); s != "" {
					if s != m.lastVisionStatus {
						m.lastVisionStatus = s
						slogf("自动走到坐标状态：%s", s)
					}
					m.showHint(s, false)
					return
				}
			}
			m.lastVisionStatus = ""
			if len(m.seq) == 0 {
				m.showHint("点「● 录制」录一段操作，或「新增步骤」手工加一步", false)
			} else {
				m.showHint("按 "+m.hotkeyName+" 运行 · "+m.recordHotkeyName+" 录制 · Esc 急停", false)
			}
		}
	}
}

// stepActionAt 取第 step 步（1 起）的动作类型
func (m *TForm1) stepActionAt(step int32) string {
	if step >= 1 && int(step) <= len(m.seq) {
		return m.seq[step-1].Action
	}
	return ""
}

func statusColor(state runState) types.TColor {
	switch state {
	case stateRunning:
		return colors.RGBToColor(34, 160, 82)
	case stateArming:
		return colors.RGBToColor(230, 140, 30)
	default:
		return colors.RGBToColor(120, 124, 130)
	}
}

func rateText(rate int) string {
	return fmt.Sprintf("点击速度：%d 次/秒（间隔 %d ms，范围 1–50）", rate, 1000/rate)
}
