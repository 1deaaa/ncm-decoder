// 图形界面（重构版）：单列逻辑流 —— 拖放区 → 空态/列表 → 输出设置 → 进度 → 开始转换。
// 布局原则：每一行只做一件事；标题只出现一次（窗口标题）；空态有动画引导，
// 转换进度走补间动画；所有尺寸随 DPI 缩放（Fyne 矢量渲染）。
package main

import (
	_ "embed"
	"fmt"
	"image/color"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/app"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"golang.org/x/sys/windows"

	"github.com/1deaaa/ncm-decoder/internal/ncm"
)

//go:embed assets/icon-256.png
var appIconPNG []byte

type taskItem struct {
	src     string
	outPath string
	name    string
	meta    *ncm.Mata
	status  string // 待转换 / 转换中 / 完成 / 失败
	err     string
}

type guiState struct {
	mu         sync.Mutex
	tasks      []*taskItem
	converting bool
}

// runGUI 启动图形界面；initialPaths 为拖到 exe 上传入的路径（双击时为空）。
func runGUI(initialPaths []string) {
	if exe, err := os.Executable(); err == nil {
		_ = os.Chdir(filepath.Dir(exe))
	}
	application := app.NewWithID("ncm-decoder.app")
	appIcon := fyne.NewStaticResource("app-icon.png", appIconPNG)
	application.SetIcon(appIcon)
	application.Settings().SetTheme(newModernTheme())

	win := application.NewWindow("NCM 转原始格式")
	win.SetIcon(appIcon)
	win.Resize(fyne.NewSize(760, 600))
	win.CenterOnScreen()

	ui := newUI(win)
	application.Lifecycle().SetOnEnteredForeground(func() {
		fyne.Do(func() {
			ui.refreshDefaultAssocState()
		})
	})
	win.SetOnDropped(func(_ fyne.Position, uris []fyne.URI) {
		var paths []string
		for _, u := range uris {
			if p := uriToPath(u); p != "" {
				paths = append(paths, p)
			}
		}
		if len(paths) > 0 {
			ui.addPaths(paths)
		}
	})
	win.SetContent(ui.root)
	win.ShowAndRun()
	_ = initialPaths
}

// ================= 主题 =================

type modernTheme struct{ fyne.Theme }

func newModernTheme() fyne.Theme { return &modernTheme{Theme: theme.DefaultTheme()} }

func (t *modernTheme) Color(name fyne.ThemeColorName, variant fyne.ThemeVariant) color.Color {
	switch name {
	case theme.ColorNamePrimary:
		if variant == theme.VariantDark {
			return color.NRGBA{R: 0xF2, G: 0x55, B: 0x55, A: 0xFF}
		}
		return color.NRGBA{R: 0xD4, G: 0x35, B: 0x2B, A: 0xFF}
	case theme.ColorNameBackground:
		if variant == theme.VariantDark {
			return color.NRGBA{R: 0x1E, G: 0x1F, B: 0x24, A: 0xFF}
		}
		return color.NRGBA{R: 0xF6, G: 0xF7, B: 0xFA, A: 0xFF}
	}
	return t.Theme.Color(name, variant)
}

func (t *modernTheme) Size(name fyne.ThemeSizeName) float32 {
	switch name {
	case theme.SizeNamePadding:
		return t.Theme.Size(name) + 2
	case theme.SizeNameInputRadius:
		return 12
	case theme.SizeNameSelectionRadius:
		return 12
	}
	return t.Theme.Size(name)
}

// ================= 状态 =================

type ui struct {
	win   fyne.Window
	root  fyne.CanvasObject
	state *guiState

	list     *widget.List
	listData []*taskItem

	// 拖放区（空态）
	dropArea   fyne.CanvasObject
	dropIcon   *canvas.Image
	dropAnim   *fyne.Animation
	emptyStack fyne.CanvasObject

	outEntry         *widget.Entry
	subFolder        *widget.Check
	defaultOpenCheck *widget.Check
	progress         *widget.ProgressBar
	progressPct      *widget.Label
	statusLbl        *widget.Label

	convertBtn *widget.Button
	clearBtn   *widget.Button

	progressFrom float64
	progressMu   sync.Mutex

	listMu       sync.Mutex
	loading      bool
	syncingAssoc bool
}

func newUI(win fyne.Window) *ui {
	cfg := loadAppConfig()
	u := &ui{win: win, state: &guiState{}, loading: true}

	// ---------- 1) 拖放区（空态大卡片，有任务后隐藏，改为列表）----------
	u.dropIcon = canvas.NewImageFromResource(theme.DocumentIcon())
	u.dropIcon.FillMode = canvas.ImageFillContain
	u.dropIcon.SetMinSize(fyne.NewSize(56, 56))
	dropTitle := widget.NewLabelWithStyle("把 .ncm 拖进来，或点下面「添加文件」", fyne.TextAlignCenter, fyne.TextStyle{Bold: true})
	dropHint := widget.NewLabelWithStyle("支持单个或批量拖放 · 可拖文件夹（自动递归）· 也可以直接把文件拖到 exe 上", fyne.TextAlignCenter, fyne.TextStyle{})
	dropCard := roundCard(container.NewVBox(
		container.NewCenter(u.dropIcon),
		container.NewCenter(dropTitle),
		container.NewCenter(dropHint),
	), 18)
	dropCard.Resize(fyne.NewSize(640, 150))
	u.dropArea = dropCard
	// 图标上下漂浮动画（2.4s 往返，EaseInOut）：以自身当前 Y 为基准漂移 ±8px，不写死坐标。
	var basePos fyne.Position
	u.dropAnim = fyne.NewAnimation(2400*time.Millisecond, func(t float32) {
		if t == 0 {
			basePos = u.dropIcon.Position()
		}
		off := float32(math.Sin(float64(t)*math.Pi)) * 8
		u.dropIcon.Move(fyne.NewPos(basePos.X, basePos.Y+off))
	})
	u.dropAnim.Curve = fyne.AnimationEaseInOut
	u.dropAnim.AutoReverse = true
	u.dropAnim.RepeatCount = fyne.AnimationRepeatForever

	// ---------- 2) 任务列表 ----------
	u.list = widget.NewList(
		func() int { return len(u.listData) },
		func() fyne.CanvasObject {
			icon := widget.NewIcon(theme.DocumentIcon())
			name := widget.NewLabel("[文件名]")
			detail := widget.NewLabel("[等待解析…]")
			st := widget.NewLabel("待转换")
			return container.NewBorder(nil, nil, icon, st, container.NewVBox(name, detail))
		},
		func(id widget.ListItemID, obj fyne.CanvasObject) {
			if id >= len(u.listData) {
				return
			}
			t := u.listData[id]
			row, _ := obj.(*fyne.Container)
			if row == nil || len(row.Objects) < 4 {
				return
			}
			icon, _ := row.Objects[0].(*widget.Icon)
			vbox, _ := row.Objects[1].(*fyne.Container)
			stLbl, _ := row.Objects[2].(*widget.Label)
			if vbox == nil || stLbl == nil || len(vbox.Objects) < 2 {
				return
			}
			nameLbl, _ := vbox.Objects[0].(*widget.Label)
			detailLbl, _ := vbox.Objects[1].(*widget.Label)
			if icon != nil {
				icon.SetResource(iconForStatus(t.status))
			}
			if nameLbl != nil {
				nameLbl.SetText(t.name)
			}
			if detailLbl != nil {
				detailLbl.SetText(t.detail())
			}
			if stLbl != nil {
				stLbl.SetText(t.statusText())
				switch t.status {
				case "完成":
					stLbl.Importance = widget.SuccessImportance
				case "失败":
					stLbl.Importance = widget.DangerImportance
				case "转换中":
					stLbl.Importance = widget.WarningImportance
				default:
					stLbl.Importance = widget.LowImportance
				}
			}
		},
	)
	u.list.Resize(fyne.NewSize(640, 260))

	u.emptyStack = container.NewStack(u.dropArea, u.list)
	u.syncEmptyState()

	// ---------- 3) 输出设置（标题 + 输入 + 勾选，一行逻辑）----------
	u.outEntry = widget.NewEntry()
	u.outEntry.SetPlaceHolder("留空 = 输出到歌曲同目录")
	u.outEntry.OnChanged = func(string) { u.syncOutputOptions() }
	browseBtn := widget.NewButtonWithIcon("浏览…", theme.FolderIcon(), func() {
		owner := foregroundOwnerHWND()
		initial := strings.TrimSpace(u.outEntry.Text)
		folder, err := nativePickFolder(owner, "选择输出目录", initial)
		if err != nil {
			nativeErrorBox(owner, "选择文件夹失败", err)
			return
		}
		if folder == "" {
			return
		}
		u.outEntry.SetText(folder)
		u.syncOutputOptions()
	})
	outTitle := widget.NewLabelWithStyle("输出目录", fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
	outHint := widget.NewLabel("留空则每首歌输出到它自己的同目录；填了则全部输出到这里。")
	u.subFolder = widget.NewCheck("在歌曲目录下新建 converted 子文件夹", func(bool) { u.syncOutputOptions() })
	u.defaultOpenCheck = widget.NewCheck("将本程序设为系统 .ncm 默认打开方式（双击不弹窗，静默输出到音乐文件所在目录）", func(checked bool) {
		u.onDefaultAssocToggled(checked)
	})
	u.outEntry.SetText(cfg.OutputDir)
	u.subFolder.SetChecked(cfg.SubFolder)
	syncDefaultNCMAssociationMetadata()
	u.setAssocChecked(isDefaultNCMAssociation())
	outputBox := container.NewVBox(
		outTitle,
		container.NewBorder(nil, nil, nil, browseBtn, u.outEntry),
		outHint,
		u.subFolder,
		u.defaultOpenCheck,
	)

	// ---------- 4) 添加按钮行（文件 / 文件夹 / 清空）----------
	addFileBtn := widget.NewButtonWithIcon("添加文件…", theme.DocumentIcon(), func() { u.pickFiles() })
	addDirBtn := widget.NewButtonWithIcon("添加文件夹…", theme.FolderIcon(), func() { u.pickFolder() })
	u.clearBtn = widget.NewButtonWithIcon("清空", theme.DeleteIcon(), func() { u.clear() })
	addRow := container.NewHBox(addFileBtn, addDirBtn, u.clearBtn)

	// ---------- 5) 进度 + 状态（平时只显示状态行，转换时淡入进度）----------
	u.progress = widget.NewProgressBar()
	u.progress.Hide()
	u.progressPct = widget.NewLabel("")
	u.progressPct.Hide()
	u.statusLbl = widget.NewLabel("就绪：拖入 .ncm 开始。")
	progressRow := container.NewBorder(nil, nil, nil, u.progressPct, u.progress)

	// ---------- 6) 主操作（开始转换，常驻底部，转换时禁用）----------
	u.convertBtn = widget.NewButtonWithIcon("开始转换", theme.MediaPlayIcon(), func() { u.startConvert() })
	u.convertBtn.Importance = widget.HighImportance

	// ---------- 组装：单列流 ----------
	footer := container.NewVBox(
		outputBox,
		widget.NewSeparator(),
		addRow,
		progressRow,
		u.statusLbl,
		u.convertBtn,
	)
	root := container.NewBorder(nil, footer, nil, nil, container.NewPadded(u.emptyStack))
	u.root = root
	u.loading = false
	u.syncOutputOptions()
	return u
}

func (u *ui) syncEmptyState() {
	if len(u.listData) == 0 {
		u.dropArea.Show()
		u.list.Hide()
		if u.dropAnim != nil {
			// 首次或回到空态时启动漂浮动画。
			go u.dropAnim.Start()
		}
	} else {
		u.dropArea.Hide()
		u.list.Show()
		if u.dropAnim != nil {
			u.dropAnim.Stop()
		}
	}
}

// roundCard 圆角卡片：背景矩形 + 内边距内容。
func roundCard(content fyne.CanvasObject, radius float32) fyne.CanvasObject {
	bg := canvas.NewRectangle(theme.Color(theme.ColorNameBackground))
	bg.CornerRadius = radius
	bg.StrokeColor = theme.Color(theme.ColorNameSeparator)
	bg.StrokeWidth = 1
	return container.NewStack(bg, container.NewPadded(content))
}

func iconForStatus(status string) fyne.Resource {
	switch status {
	case "完成":
		return theme.ConfirmIcon()
	case "失败":
		return theme.CancelIcon()
	case "转换中":
		return theme.MediaPlayIcon()
	default:
		return theme.DocumentIcon()
	}
}

func (t *taskItem) statusText() string {
	if t.status == "" {
		return "待转换"
	}
	return t.status
}

func (t *taskItem) detail() string {
	if t.err != "" {
		return "错误：" + t.err
	}
	if t.outPath != "" {
		return "→ " + t.outPath
	}
	if t.meta != nil {
		artist := ""
		if len(t.meta.Artist) > 0 && len(t.meta.Artist[0]) > 0 {
			artist = t.meta.Artist[0][0]
		}
		return strings.TrimSpace(fmt.Sprintf("%s · %s · %s", t.meta.MusicName, artist, t.meta.Format))
	}
	return "等待解析…"
}

func (u *ui) syncOutputOptions() {
	manual := strings.TrimSpace(u.outEntry.Text)
	if manual != "" {
		u.subFolder.Disable()
	} else {
		u.subFolder.Enable()
	}
	if !u.loading {
		_ = updateOutputConfig(manual, u.subFolder.Checked)
	}
	u.updatePreviews()
}

func (u *ui) setAssocChecked(checked bool) {
	if u.defaultOpenCheck == nil {
		return
	}
	u.syncingAssoc = true
	u.defaultOpenCheck.SetChecked(checked)
	u.syncingAssoc = false
}

func (u *ui) refreshDefaultAssocState() {
	u.setAssocChecked(isDefaultNCMAssociation())
}

func (u *ui) onDefaultAssocToggled(checked bool) {
	if u.syncingAssoc || u.loading {
		return
	}
	owner := foregroundOwnerHWND()
	if checked {
		needsSettings, err := setDefaultNCMAssociation()
		if err != nil {
			u.setAssocChecked(isDefaultNCMAssociation())
			nativeErrorBox(owner, "设置默认打开方式失败", err)
			u.setStatus("设置 .ncm 默认打开方式失败：" + err.Error())
			return
		}
		if needsSettings {
			u.setAssocChecked(isDefaultNCMAssociation())
			u.setStatus("已注册为 .ncm 可选程序；请在系统「默认应用」中将 .ncm 设为「NCM 转原始格式」")
			nativeMessageBox(owner, "已注册本程序为 .ncm 打开方式。\n\n由于系统当前已锁定其他默认程序，请在即将打开的 Windows「默认应用」页面中，将 .ncm 的默认应用选择为「NCM 转原始格式」。", "需要确认默认应用", mbOK|mbIconInfo)
			openDefaultAppsSettings()
			return
		}
		u.setAssocChecked(true)
		u.setStatus("已设为系统 .ncm 默认打开方式，双击文件将静默输出到音乐文件所在目录")
		return
	}

	stillDefault, err := unsetDefaultNCMAssociation()
	if err != nil {
		u.setAssocChecked(isDefaultNCMAssociation())
		nativeErrorBox(owner, "取消默认打开方式失败", err)
		u.setStatus("取消 .ncm 默认打开方式失败：" + err.Error())
		return
	}
	if stillDefault {
		u.setAssocChecked(true)
		u.setStatus("系统默认应用仍锁定为本程序，请在 Windows「默认应用」中改为其他程序")
		nativeMessageBox(owner, "已清理本程序的临时注册项，但系统当前仍通过 Windows 默认应用设置将 .ncm 锁定为本程序。\n\n如需改用其他软件打开，请在即将打开的设置页面中更换 .ncm 的默认应用。", "需要在系统设置中更换", mbOK|mbIconInfo)
		openDefaultAppsSettings()
		return
	}
	u.setAssocChecked(false)
	u.setStatus("已取消本程序作为系统 .ncm 默认打开方式")
}

func (u *ui) updatePreviews() {
	manual := strings.TrimSpace(u.outEntry.Text)
	sub := u.subFolder.Checked
	for _, t := range u.state.tasks {
		if t.meta != nil {
			dir := ncm.ResolveOutputDir(t.src, manual, sub)
			t.outPath = filepath.Join(dir, ncm.OutputName(t.src, t.meta))
		}
	}
	u.syncListData()
	if u.list != nil {
		u.list.Refresh()
	}
}

func (u *ui) addPaths(paths []string) {
	files, skipped, err := ncm.CollectNCMFiles(paths)
	if err != nil {
		nativeErrorBox(foregroundOwnerHWND(), "添加失败", err)
		return
	}
	if len(skipped) > 0 {
		u.setStatus(fmt.Sprintf("已忽略 %d 个非 .ncm 文件", len(skipped)))
	}
	if len(files) == 0 {
		if len(skipped) == 0 {
			u.setStatus("没有找到 .ncm 文件")
		}
		return
	}
	u.state.mu.Lock()
	existing := make(map[string]bool)
	for _, t := range u.state.tasks {
		existing[t.src] = true
	}
	added := 0
	for _, f := range files {
		if existing[f] {
			continue
		}
		it := &taskItem{src: f, name: filepath.Base(f), status: "待转换"}
		if meta, err := ncm.PreviewMeta(f); err == nil {
			it.meta = meta
			manual := strings.TrimSpace(u.outEntry.Text)
			dir := ncm.ResolveOutputDir(f, manual, u.subFolder.Checked)
			it.outPath = filepath.Join(dir, ncm.OutputName(f, meta))
		} else {
			it.err = err.Error()
		}
		u.state.tasks = append(u.state.tasks, it)
		added++
	}
	u.state.mu.Unlock()
	u.syncListData()
	u.syncEmptyState()
	u.list.Refresh()
	u.setStatus(fmt.Sprintf("已添加 %d 首，当前共 %d 首，点「开始转换」即可", added, len(u.state.tasks)))
}

func (u *ui) initialDir() string {
	// 尽量从当前目录或已有任务推断初始目录，让原生对话框打开更顺手。
	if len(u.state.tasks) > 0 {
		return filepath.Dir(u.state.tasks[0].src)
	}
	if exe, err := os.Executable(); err == nil {
		return filepath.Dir(exe)
	}
	if wd, err := os.Getwd(); err == nil {
		return wd
	}
	return ""
}

func (u *ui) pickFiles() {
	owner := foregroundOwnerHWND()
	paths, err := nativePickFiles(owner, "选择 .ncm 文件（可多选）", u.initialDir())
	if err != nil {
		nativeErrorBox(owner, "选择文件失败", err)
		return
	}
	if len(paths) == 0 {
		return
	}
	u.addPaths(paths)
}

func (u *ui) pickFolder() {
	owner := foregroundOwnerHWND()
	folder, err := nativePickFolder(owner, "选择包含 .ncm 的文件夹", u.initialDir())
	if err != nil {
		nativeErrorBox(owner, "选择文件夹失败", err)
		return
	}
	if folder == "" {
		return
	}
	u.addPaths([]string{folder})
}

var _ = windows.HWND(0)

func (u *ui) clear() {
	if u.state.converting {
		return
	}
	u.state.mu.Lock()
	u.state.tasks = nil
	u.state.mu.Unlock()
	u.syncListData()
	u.syncEmptyState()
	u.list.Refresh()
	u.setStatus("已清空。把新的 .ncm 拖进来即可。")
	u.resetProgress()
}

// 动画进度：每次从当前值补间到目标值（350ms EaseOut），避免跳变。
func (u *ui) animateProgressTo(target float64) {
	u.progressMu.Lock()
	from := u.progressFrom
	u.progressMu.Unlock()
	if math.Abs(from-target) < 0.001 {
		fyne.Do(func() { u.progress.SetValue(target) })
		u.progressMu.Lock()
		u.progressFrom = target
		u.progressMu.Unlock()
		return
	}
	anim := fyne.NewAnimation(350*time.Millisecond, func(t float32) {
		v := from + (target-from)*float64(t)
		fyne.Do(func() { u.progress.SetValue(v) })
	})
	anim.Curve = fyne.AnimationEaseOut
	anim.Start()
	u.progressMu.Lock()
	u.progressFrom = target
	u.progressMu.Unlock()
}

func (u *ui) startConvert() {
	if u.state.converting {
		return
	}
	u.state.mu.Lock()
	tasks := append([]*taskItem{}, u.state.tasks...)
	u.state.mu.Unlock()
	if len(tasks) == 0 {
		u.setStatus("还没添加任何 .ncm，先拖进来或点「添加文件…」")
		return
	}
	manual := strings.TrimSpace(u.outEntry.Text)
	sub := u.subFolder.Checked
	u.state.converting = true
	u.convertBtn.Disable()
	u.clearBtn.Disable()
	u.progress.Show()
	u.progressPct.Show()
	u.progress.SetValue(0)
	u.progressMu.Lock()
	u.progressFrom = 0
	u.progressMu.Unlock()
	u.progressPct.SetText("0%")

	go func() {
		ok, fail := 0, 0
		for i, t := range tasks {
			fyne.Do(func() {
				t.status = "转换中"
				u.list.Refresh()
				u.setStatus(fmt.Sprintf("正在转换 %d/%d：%s", i+1, len(tasks), filepath.Base(t.src)))
			})
			meta, err := ncm.PreviewMeta(t.src)
			if err != nil {
				fyne.Do(func() {
					t.status = "失败"
					t.err = err.Error()
					u.list.Refresh()
				})
				fail++
				u.animateProgressTo(float64(i+1) / float64(len(tasks)))
				fyne.Do(func() { u.progressPct.SetText(fmt.Sprintf("%d%%", int(float64(i+1)/float64(len(tasks))*100))) })
				continue
			}
			dir := ncm.ResolveOutputDir(t.src, manual, sub)
			outPath := filepath.Join(dir, ncm.OutputName(t.src, meta))
			_, _, err = ncm.Convert(t.src, outPath)
			fyne.Do(func() {
				if err != nil {
					t.status = "失败"
					t.err = err.Error()
					fail++
				} else {
					t.status = "完成"
					t.meta = meta
					t.outPath = outPath
					t.err = ""
					ok++
				}
				u.list.Refresh()
			})
			u.animateProgressTo(float64(i+1) / float64(len(tasks)))
			fyne.Do(func() { u.progressPct.SetText(fmt.Sprintf("%d%%", int(float64(i+1)/float64(len(tasks))*100))) })
		}
		fyne.Do(func() {
			u.state.converting = false
			u.convertBtn.Enable()
			u.clearBtn.Enable()
			u.setStatus(fmt.Sprintf("完成：成功 %d，失败 %d，共 %d", ok, fail, len(tasks)))
		})
	}()
}

func (u *ui) resetProgress() {
	u.progress.SetValue(0)
	u.progress.Hide()
	u.progressPct.SetText("")
	u.progressPct.Hide()
	u.progressMu.Lock()
	u.progressFrom = 0
	u.progressMu.Unlock()
}

func (u *ui) setStatus(s string) {
	fyne.Do(func() { u.statusLbl.SetText(s) })
}

func (u *ui) syncListData() {
	u.listMu.Lock()
	defer u.listMu.Unlock()
	u.listData = u.state.tasks
}

func uriToPath(uri fyne.URI) string {
	if uri == nil {
		return ""
	}
	if uri.Scheme() != "file" && uri.Scheme() != "" {
		return ""
	}
	p := uri.Path()
	if runtime.GOOS == "windows" && len(p) >= 3 && p[0] == '/' && p[2] == ':' {
		p = p[1:]
	}
	if abs, err := filepath.Abs(p); err == nil {
		return abs
	}
	return p
}
