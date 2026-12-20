package app

import (
	"fmt"
	"strings"
	"time"

	"github.com/energye/lcl/lcl"
	"github.com/energye/lcl/types/colors"
)

// ---------- 识图走位界面：绑定窗口 / 框选坐标区 / 学习字形 / 校准移动 ----------

// initVisionUI 在脚本面板里创建「走到坐标」专用的控件，平时隐藏
func (m *TForm1) initVisionUI(parent lcl.IWinControl) {
	m.BtnVisionPick = m.seqButton(parent, "框选坐标位置", 158, 280, 110, 28, func(lcl.IObject) { m.startRegionPickFlow() })
	m.BtnVisionPick.SetHint("框选坐标数字所在区域：所有「自动走到坐标」步骤共用这一份（全局设置）")
	m.BtnVisionPick.SetShowHint(true)
	m.BtnMoveCalib = m.seqButton(parent, "校准移动", 274, 280, 110, 28, func(lcl.IObject) { m.startMoveCalibration() })
	m.BtnMoveCalib.SetHint("测量屏幕像素与坐标的换算、角色屏幕位置：所有「自动走到坐标」步骤共用")
	m.BtnMoveCalib.SetShowHint(true)
	m.LabelVisionState = m.seqLabel(parent, "", 260, 253, 124)
	m.LabelVisionState.Font().SetColor(colors.RGBToColor(110, 110, 110))
	m.LabelVisionState.SetHint("OCR 实时坐标（约 1.5 秒刷新；模板模式 0.5 秒）")
	m.LabelVisionState.SetShowHint(true)
	for _, c := range []lcl.IWinControl{m.BtnVisionPick, m.BtnMoveCalib} {
		c.SetVisible(false)
	}
	m.LabelVisionState.SetVisible(false)

	m.visionStateTimer = lcl.NewTimer(m)
	m.visionStateTimer.SetInterval(500)
	m.visionStateTimer.SetOnTimer(func(lcl.IObject) { m.refreshVisionLiveState() })

	m.bindTimer = lcl.NewTimer(m)
	m.bindTimer.SetInterval(1000)
	m.bindTimer.SetEnabled(false)
	m.bindTimer.SetOnTimer(func(lcl.IObject) { m.onBindTick() })

	m.regionTimer = lcl.NewTimer(m)
	m.regionTimer.SetInterval(1000)
	m.regionTimer.SetEnabled(false)
	m.regionTimer.SetOnTimer(func(lcl.IObject) { m.onRegionTick() })

	m.pickPollTimer = lcl.NewTimer(m)
	m.pickPollTimer.SetInterval(100)
	m.pickPollTimer.SetEnabled(false)
	m.pickPollTimer.SetOnTimer(func(lcl.IObject) { m.onPickPollTick() })

	m.calibTimer = lcl.NewTimer(m)
	m.calibTimer.SetInterval(1000)
	m.calibTimer.SetEnabled(false)
	m.calibTimer.SetOnTimer(func(lcl.IObject) { m.onCalibTick() })
}

// applyVisionConfig 载入配置里的识图设置
func (m *TForm1) applyVisionConfig(v visionConfig) {
	m.vision = v.normalized()
	m.glyphPending = nil
	if m.visionStateTimer != nil {
		if m.vision.useOCR() {
			m.visionStateTimer.SetInterval(1500) // OCR 比模板慢，空闲时降低刷新频率
		} else {
			m.visionStateTimer.SetInterval(500)
		}
	}
	setMessageTarget(m.vision.Process, m.vision.Pid)
	m.updateRouteTargetUI()
}

func (m *TForm1) persistVision() {
	if m.loadingConfig {
		return
	}
	v := m.vision
	m.cfg.update(func(c *appConfig) { c.Vision = v })
}

// updateVisionUI 「走到坐标」动作时把动作设置行和录制热键行换成视觉按钮
func (m *TForm1) updateVisionUI(isMove bool) {
	if m.BtnVisionPick == nil {
		return
	}
	m.BtnVisionPick.SetVisible(isMove)
	m.BtnMoveCalib.SetVisible(isMove)
	if m.BtnGlyphImport != nil {
		m.BtnGlyphImport.SetVisible(isMove && !m.vision.useOCR())
	}
	m.LabelVisionState.SetVisible(isMove)
	if m.visionStateTimer != nil {
		if isMove {
			m.refreshVisionLiveState()
			m.visionStateTimer.SetEnabled(true)
		} else {
			m.visionStateTimer.SetEnabled(false)
		}
	}
	m.ComboRecKey.SetVisible(!isMove)
	if m.CheckRecordHide != nil {
		m.CheckRecordHide.SetVisible(!isMove)
	}
	if isMove {
		m.LabelRecKey.SetVisible(false)
		m.LabelSeqTip.SetCaption("绑定 / 框选 / 校准都会先倒计时 3 秒")
	} else {
		m.LabelRecKey.SetCaption("录制热键")
		m.LabelRecKey.SetVisible(true)
		m.LabelSeqTip.SetCaption("取点会倒计时 3 秒，先把鼠标移到目标位置")
	}
}

// onPickFrom 「取点」按钮：取当前光标位置（绑定窗口统一走「输入方式」行的按钮）
func (m *TForm1) onPickFrom() {
	m.pickCursor(0)
}

// scriptIdle 需要「脚本没跑、没在录制、没有其它识图流程」才能开始新的识别操作
func (m *TForm1) scriptIdle(what string) bool {
	if m.recording || m.recTimer.Enabled() {
		m.showHint(what+"：先停止录制", true)
		return false
	}
	if m.run.state() != stateStopped {
		m.showHint(what+"：先停止脚本", true)
		return false
	}
	if m.calib != nil {
		m.showHint("正在校准移动，先等它结束（Esc 可取消）", true)
		return false
	}
	if m.bindTimer.Enabled() || m.regionTimer.Enabled() || m.calibTimer.Enabled() || m.pickPollTimer.Enabled() {
		return false
	}
	return true
}

// ---------- 绑定游戏窗口 ----------

func (m *TForm1) bindGameWindow() {
	if !m.scriptIdle("绑定窗口") {
		return
	}
	m.abortGlyphLearning()
	m.bindLeft = 3
	m.showHint("3 秒后绑定当前前台窗口：请先切到游戏（别最小化）", false)
	m.bindTimer.SetEnabled(true)
}

func (m *TForm1) onBindTick() {
	if m.run.state() != stateStopped || m.recording {
		m.bindTimer.SetEnabled(false)
		return
	}
	m.bindLeft--
	if m.bindLeft > 0 {
		m.showHint(fmt.Sprintf("%d 秒后绑定当前前台窗口…", m.bindLeft), false)
		return
	}
	m.bindTimer.SetEnabled(false)
	_, pid, exe, title, err := foregroundWindowInfo()
	if err != nil {
		m.showHint("绑定失败："+err.Error(), true)
		return
	}
	m.vision.Process = strings.ToLower(exe)
	m.vision.Pid = pid
	m.vision.WinTitle = title
	// 换了窗口：坐标区和移动校准作废，字形模板可以复用
	m.vision.RegionX, m.vision.RegionY, m.vision.RegionW, m.vision.RegionH = 0, 0, 0, 0
	m.vision.Calibrated = false
	m.glyphPending = nil
	m.persistVision()
	setMessageTarget(m.vision.Process, m.vision.Pid)
	m.updateRouteTargetUI()
	name := title
	if name == "" {
		if exe != "" {
			name = exe
		} else {
			name = fmt.Sprintf("进程 %d", pid)
		}
	}
	slogf("绑定游戏窗口：%s（exe=%s pid=%d）", name, exe, pid)
	m.showNotice("已绑定游戏窗口：" + name)
}

// ---------- 框选坐标区并学习字形 ----------

func (m *TForm1) startRegionPickFlow() {
	if !m.scriptIdle("框选坐标区") {
		return
	}
	if m.vision.Process == "" && m.vision.Pid == 0 {
		m.showHint("先「绑定窗口」，再框选坐标区", true)
		return
	}
	m.abortGlyphLearning()
	m.regionPickKind = 1
	m.regionLeft = 3
	m.showHint("3 秒后框选坐标区：请切到游戏，把鼠标移到坐标数字附近", false)
	m.regionTimer.SetEnabled(true)
}

func (m *TForm1) onRegionTick() {
	if m.run.state() != stateStopped || m.recording {
		m.regionTimer.SetEnabled(false)
		return
	}
	m.regionLeft--
	if m.regionLeft > 0 {
		if m.regionPickKind == 2 {
			m.showHint(fmt.Sprintf("%d 秒后框选校验区…", m.regionLeft), false)
		} else {
			m.showHint(fmt.Sprintf("%d 秒后框选坐标区…", m.regionLeft), false)
		}
		return
	}
	m.regionTimer.SetEnabled(false)
	if !beginRegionPick() {
		m.showHint("鼠标钩子安装失败，框选未开始", true)
		return
	}
	m.regionPickStart = time.Now()
	m.pickPollTimer.SetEnabled(true)
	if m.regionPickKind == 2 {
		m.showHint("请按住左键在目标程序里拖一个框，圈出动作后会变化的区域（松开结束）", false)
	} else {
		m.showHint("请在游戏里按住左键拖一个框，圈住坐标数字（松开结束）", false)
	}
}

func (m *TForm1) onPickPollTick() {
	if m.run.state() != stateStopped || m.recording {
		endRegionPick()
		m.pickPollTimer.SetEnabled(false)
		return
	}
	info, active := pollRegionPick()
	if !active {
		m.pickPollTimer.SetEnabled(false)
		return
	}
	if !info.Done {
		if time.Since(m.regionPickStart) > 30*time.Second {
			endRegionPick()
			m.pickPollTimer.SetEnabled(false)
			m.showHint("框选超时，重新点「框选坐标位置」", true)
		}
		return
	}
	endRegionPick()
	m.pickPollTimer.SetEnabled(false)
	if m.regionPickKind == 2 {
		m.completeVerifyPick(info)
		return
	}
	m.completeRegionPick(info)
}

// completeRegionPick 把屏幕拖框换算成窗口客户区坐标，保存区域并立即切出字形
func (m *TForm1) completeRegionPick(info regionPickInfo) {
	minX, maxX := info.X1, info.X2
	if minX > maxX {
		minX, maxX = maxX, minX
	}
	minY, maxY := info.Y1, info.Y2
	if minY > maxY {
		minY, maxY = maxY, minY
	}
	w, h := maxX-minX, maxY-minY
	if w < 4 || h < 4 {
		m.showHint("框太小了，重新框一个稍大的范围（只圈坐标数字）", true)
		return
	}
	hwnd, err := findProcessWindow(m.vision.Process, m.vision.Pid)
	if err != nil {
		m.showHint("区域未保存："+err.Error(), true)
		return
	}
	ox, oy, ok := clientOrigin(hwnd)
	if !ok {
		m.showHint("取不到窗口位置，区域未保存", true)
		return
	}
	cw, ch, ok := clientSize(hwnd)
	if !ok {
		m.showHint("取不到窗口尺寸，区域未保存", true)
		return
	}
	rx, ry := minX-ox, minY-oy
	if rx < 0 {
		rx = 0
	}
	if ry < 0 {
		ry = 0
	}
	if rx+4 > cw || ry+4 > ch {
		m.showHint("框选位置不在游戏窗口里，区域未保存", true)
		return
	}
	if rx+w > cw {
		w = cw - rx
	}
	if ry+h > ch {
		h = ch - ry
	}
	m.vision.RegionX, m.vision.RegionY, m.vision.RegionW, m.vision.RegionH = rx, ry, w, h
	m.persistVision()
	m.stopGlyphHarvest("")
	slogf("坐标区已设置：客户区 (%d,%d) %d×%d", rx, ry, w, h)
	if m.vision.useOCR() {
		m.glyphPending = nil
		m.showNotice("坐标区已保存：使用本地 OCR 识别坐标（无需学习字形）")
		return
	}

	img, err := captureClientRegion(hwnd, rx, ry, w, h)
	if err != nil {
		m.glyphPending = nil
		m.showHint("区域已保存，但抓图失败："+err.Error(), true)
		return
	}
	fg, bw, bh := binarizeRegion(img)
	segs := splitGlyphs(fg, bw, bh)
	m.glyphPending = segs
	if len(segs) == 0 {
		m.showHint("区域已保存，但没切出字形：把框收窄到只剩坐标数字再试一次", true)
		return
	}
	if m.vision.missingDigits() == "" {
		// 数字模板已齐：框里的地图名等无关字形一律忽略，不再进入逐字学习
		m.glyphPending = nil
		m.showNotice("坐标区已保存：识别会以冒号取左右数字，地图名等无关字形自动忽略")
		return
	}
	// 数字还缺：只把“数字大小”的字形拿去学习（中文/图标通常更宽更高），
	// 避免配对时字数对不上
	var learnSegs []glyphSeg
	for _, seg := range segs {
		if seg.W <= 9 && seg.H <= 14 {
			learnSegs = append(learnSegs, seg)
		}
	}
	if len(learnSegs) == 0 {
		learnSegs = segs
	}
	m.glyphPending = learnSegs
	m.hintHoldTill = time.Now().Add(10 * time.Second)
	cx, cy := ox+rx+w/2, oy+ry+h/2
	m.openGlyphPrompt(fmt.Sprintf("已切出 %d 个字形：输入游戏里此刻显示的坐标（如 123:456），回车学习", len(learnSegs)), cx, cy)
	m.showHint(fmt.Sprintf("已切出 %d 个字形：在弹出的置顶小条里输入游戏当前显示的坐标（回车保存）", len(learnSegs)), false)
}

// ---------- 移动校准 ----------

func (m *TForm1) startMoveCalibration() {
	if !m.scriptIdle("校准移动") {
		return
	}
	if m.vision.Process == "" && m.vision.Pid == 0 {
		m.showHint("先「绑定窗口」并框选坐标区", true)
		return
	}
	if !m.vision.coordsReady() {
		m.showHint("先「框选坐标位置」坐标区，再校准移动", true)
		return
	}
	if m.vision.useOCR() {
		if _, err := DefaultOCREngine(); err != nil {
			m.showHint("本地 OCR 初始化失败："+err.Error(), true)
			return
		}
		if inputRouteCurrent() == routeMessage {
			if messageTargetBound() {
				if msg := ocrPreflightTargetWindow(m.vision.Process, m.vision.Pid); msg != "" {
					m.showHint(msg, true)
					return
				}
			} else {
				m.showHint("OCR 校准需要目标画面可见：窗口消息模式请先绑定窗口并切到游戏前台", true)
				return
			}
		}
	}
	m.abortGlyphLearning()
	m.calibLeft = 3
	m.showHint("3 秒后自动校准移动：请切到游戏，让角色站在开阔地面，期间不要动鼠标", false)
	m.calibTimer.SetEnabled(true)
}

func (m *TForm1) onCalibTick() {
	if m.run.state() != stateStopped || m.recording {
		m.calibTimer.SetEnabled(false)
		return
	}
	m.calibLeft--
	if m.calibLeft > 0 {
		m.showHint(fmt.Sprintf("%d 秒后开始校准…", m.calibLeft), false)
		return
	}
	m.calibTimer.SetEnabled(false)
	m.calib = startCalibration(m.vision)
	slogf("移动校准：开始（4 个方向探针）")
}

// pollCalibJob 界面定时器轮询校准结果，回到界面线程再改配置
func (m *TForm1) pollCalibJob() {
	if m.calib == nil {
		return
	}
	v, errMsg, ok := m.calib.takeResult()
	if !ok {
		return
	}
	m.calib = nil
	if errMsg != "" {
		slogf("移动校准失败：%s", errMsg)
		m.showHint("校准失败："+errMsg, true)
		return
	}
	m.vision = v.normalized()
	m.persistVision()
	btnName := "左键"
	if m.vision.moveButton() == btnRight {
		btnName = "右键"
	}
	slogf("移动校准完成：锚点(%.0f,%.0f) 矩阵[%.4f %.4f; %.4f %.4f] 走位按键=%s",
		m.vision.AnchorX, m.vision.AnchorY, m.vision.Matrix[0], m.vision.Matrix[1], m.vision.Matrix[2], m.vision.Matrix[3], btnName)
	m.showNotice("移动校准完成（走位按键：" + btnName + "）：现在可以运行自动走到坐标步骤")
}

// cancelCalib 取消正在跑的校准任务（如切模式、开始录制、退出）
func (m *TForm1) cancelCalib() {
	if m.calib != nil {
		m.calib.cancel.Store(true)
		m.calib = nil
	}
	if m.bindTimer != nil {
		m.bindTimer.SetEnabled(false)
	}
	if m.regionTimer != nil {
		m.regionTimer.SetEnabled(false)
	}
	if m.calibTimer != nil {
		m.calibTimer.SetEnabled(false)
	}
	if m.pickPollTimer != nil && m.pickPollTimer.Enabled() {
		endRegionPick()
		m.pickPollTimer.SetEnabled(false)
	}
}

// visionStatusText 走到坐标模式下底部的常驻引导（不截图，识别结果看「实时坐标」行）
func (m *TForm1) visionStatusText() string {
	v := m.vision
	if v.Process == "" && v.Pid == 0 {
		return "自动走到坐标：先按「输入方式」行右侧的「绑定窗口」（3 秒后取当前前台窗口）"
	}
	if !v.coordsReady() {
		return "自动走到坐标：按「框选坐标位置」圈住坐标数字"
	}
	if v.useOCR() {
		if !v.Calibrated {
			return "自动走到坐标：OCR 坐标已就绪，点「校准移动」"
		}
		return ""
	}
	if len(v.Glyphs) == 0 {
		return "自动走到坐标：点「导入模板」导入数字模板，或「框选坐标位置」学习"
	}
	return ""
}

// refreshVisionLiveState 刷新「实时坐标」行（每 500ms）；识别失败只在原因变化时记一条日志
func (m *TForm1) refreshVisionLiveState() {
	if m.LabelVisionState == nil || !m.Visible() || !m.isScriptMode() || !m.LabelVisionState.Visible() {
		return // 窗口不在屏幕/不在脚本模式/不在走位动作时不反复截图+OCR
	}
	text, note := m.visionLiveText()
	m.LabelVisionState.SetCaption(text)
	if note != m.lastLiveNote {
		if note != "" {
			slogf("实时识别失败：%s", note)
		}
		m.lastLiveNote = note
	}
}

// visionLiveText 目标行右侧的实时识别：只显示「实时坐标: 123:456」；note 为失败原因（供日志）
func (m *TForm1) visionLiveText() (text string, note string) {
	v := m.vision
	if (v.Process == "" && v.Pid == 0) || !v.regionReady() {
		return "实时坐标: —", ""
	}
	if m.run.state() != stateStopped || m.recording || m.calib != nil {
		return "实时坐标: —", ""
	}
	x, y, raw, err := readScreenCoords(v)
	if err != nil {
		return "实时坐标: —", err.Error()
	}
	if raw == "" && x == 0 && y == 0 {
		return "实时坐标: —", ""
	}
	return fmt.Sprintf("实时坐标: %d:%d", x, y), ""
}
