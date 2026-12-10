package app

import (
	"github.com/energye/lcl/lcl"
	"github.com/energye/lcl/types"
)

// ---------- 使用说明：非模态小窗，不占主面板位置，开着也能继续操作 ----------

const scriptHelpText = `这个窗口可以一直开着，不影响操作。
─────────────────
脚本模式＝把鼠标键盘动作写成步骤，按顺序自动执行。
可以手动加步骤，也可以录一遍实际操作来生成。

【三步上手】
1. 加动作：点「新增步骤」，或按录制热键录一遍
2. 存步骤：填好参数点「保存本步」
   （切换选中行会自动保存，不会丢）
3. 执行：点「开始脚本」或按 F8；再按 F8 / Esc 停止
· 多轮循环：③ 里循环=「循环N次/一直循环」，
  「循环间隔」秒=每轮之间等多久（最后一轮不等）

【步骤怎么填】
· 动作：点击 / 长按 / 拖拽 / 滚轮 / 按键 / 自动走到坐标
· 位置：屏幕坐标；不想手填就点「取点」，
  3 秒后自动取鼠标当前位置
· 拖拽：要填起点和终点（取起点 / 取终点）
· 间隔：这步做完等多久再做下一步（毫秒）
· 重复：这步连着做几遍
· 延迟：脚本开始后先等多久再动手（秒）
· 填错的地方会红字提示，改对了才能保存

【录制】
· 按录制热键（默认 F10）开始，再按一次结束
· 点击、拖拽、滚轮、按键都会录下来；
  拖拽记的是真实轨迹，回放不会变成直线
· 录完自动插到当前选中行的后面
· 勾「录制时隐藏窗口」：倒计时后本工具自动最小化

【生效校验（可选）】
· 勾上后，每步做完看一眼「校验区」画面：
  有变化＝真做到了；没变化自动重试，
  重试几次还不行就停下并说明原因
· 点「框选校验区」圈出动作后最该变化的一小块
· 校验要求目标窗口在前台可见；
  用消息模式在后台跑时，建议关掉校验

【输入方式】
· 真实输入：模拟真鼠标键盘，基本都认。
  工具和游戏要同级权限（游戏用管理员，
  工具也要管理员）
· 窗口消息：把消息直接发进窗口，不抢鼠标；
  适合后台/多开，但有的游戏不理这种消息
· 消息模式必须先「绑定窗口」；
  绑定后只发给这个窗口，不会点到别处
· 真实输入时每一步开始前会自动把「绑定窗口」的
  目标切到前台并给焦点；切不过去会红字停止

【自动走到坐标】
让角色自己走到游戏里显示的坐标：
1. 输入方式行右侧点「绑定窗口」
2. 认数字：优先点「导入模板」，选含
   0.png–9.png 的文件夹（冒号用 mh.png）；
   没图就点「框选坐标位置」按提示学一遍
3. 点「校准移动」：角色站在空地，别动鼠标
   （左键点了不走会自动改试右键并记住）
4. 回步骤填目标坐标；误差 0＝必须精确到目标格
   间隔默认 200ms；超时秒默认 60，0＝一直走到为止
· 目标坐标行右边会实时显示识别到的当前坐标
  （实时坐标: 123:456），认不出时显示 —
· 运行时按住不松：坐标差 >3 格按右键跑，≤3 格
  按左键走微调；按住期间持续推送真实鼠标移动，
  光标保持在角色身体中心周围 110 像素、8 方向档位
· 1 秒没走动开始 8 方向探测：每个方向试走
  1.8 秒，哪个方向能走就沿它继续绕，走不动
  再回目标方向；8 个方向全不通才停

【热键】
· F8：开始 / 停止（可改）；Esc：随时停止
· 游戏里不响应：多半是权限问题，点托盘菜单
  「以管理员身份重启（游戏热键）」

【配置 / 日志】
· 导入 / 导出：整套脚本存成 JSON 文件，
  步骤、运行设置、识图模板都在里面
· 执行日志：右侧面板能看到每步做了啥、
  卡在哪，也能直接打开日志文件

【常见问题】
· 跑了但没点到：看「绑定窗口」是否还指向游戏
· 识图认不出：重新框选学习；导入的模板要和
  游戏字形大小一致（换分辨率要重新截图）
· 按热键没动静：看步骤列表有没有内容、
  热键是否被别的软件占用
`

// ensureHelpWindow 懒创建说明小窗：固定大小、无任务栏按钮、可拖动
func (m *TForm1) ensureHelpWindow() {
	if m.HelpForm != nil {
		return
	}
	w := int32(500)
	h := screenWorkHeight() - 80
	if h > 640 {
		h = 640
	}
	if h < 360 {
		h = 360
	}
	f := lcl.NewForm(m)
	f.SetCaption("脚本模式使用说明")
	f.SetBorderStyleToFormBorderStyle(types.BsToolWindow)
	f.SetFormStyle(types.FsStayOnTop)
	f.SetShowInTaskBar(types.StNever)
	f.SetKeyPreview(true)
	f.SetWidth(w)
	f.SetHeight(h)
	f.SetPosition(types.PoDesigned)

	memo := lcl.NewMemo(m)
	memo.SetParent(f)
	memo.SetLeft(8)
	memo.SetTop(8)
	memo.SetWidth(w - 24)
	memo.SetHeight(h - 60)
	memo.SetScrollBars(types.SsAutoVertical)
	memo.SetWordWrap(true)
	memo.SetReadOnly(true)
	memo.SetText(scriptHelpText)

	btn := lcl.NewButton(m)
	btn.SetParent(f)
	btn.SetCaption("关闭（Esc）")
	btn.SetLeft(w - 24 - 120)
	btn.SetTop(h - 44)
	btn.SetWidth(120)
	btn.SetHeight(28)
	btn.SetOnClick(func(lcl.IObject) { m.HelpForm.Hide() })

	f.SetOnClose(func(sender lcl.IObject, action *types.TCloseAction) {
		*action = types.CaHide
	})
	f.SetOnKeyDown(func(sender lcl.IObject, key *uint16, shift types.TShiftState) {
		if *key == 0x1B { // Esc 关闭
			*key = 0
			m.HelpForm.Hide()
		}
	})
	m.HelpForm = f
	m.HelpMemo = memo
}

// toggleHelpWindow 「说明」按钮：开 / 关说明小窗
func (m *TForm1) toggleHelpWindow() {
	m.ensureHelpWindow()
	if m.HelpForm.Visible() {
		m.HelpForm.Hide()
		return
	}
	// 首次打开放在主窗旁边，越界就换一侧；之后保持用户拖动的位置
	waL, waT, waR, waB := screenWorkArea()
	x := m.Left() + int32(m.Width()) + 8
	if x+int32(m.HelpForm.Width()) > waR {
		x = m.Left() - int32(m.HelpForm.Width()) - 8
	}
	if x < waL {
		x = waR - int32(m.HelpForm.Width()) - 8
	}
	y := m.Top()
	if y+int32(m.HelpForm.Height()) > waB {
		y = waB - int32(m.HelpForm.Height()) - 8
	}
	if y < waT {
		y = waT + 8
	}
	m.HelpForm.SetLeft(x)
	m.HelpForm.SetTop(y)
	m.HelpForm.Show()
	m.HelpForm.BringToFront()
}
