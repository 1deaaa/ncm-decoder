//go:build windows

// Windows 原生文件选择器：直接调用系统 comdlg32/shell32 API，不走 Fyne 自绘对话框。
// - 选文件：GetOpenFileNameW（支持多选、.ncm 过滤、模态相对主窗口）
// - 选文件夹：SHBrowseForFolderW（资源管理器风格，带新建文件夹按钮）
// - 错误提示：MessageBoxW
// owner 为 0 时以桌面为父窗口；传入 Fyne 主窗口句柄时对话框模态居中于其上方。
package main

import (
	"fmt"
	"path/filepath"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user32   = windows.NewLazySystemDLL("user32.dll")
	comdlg32 = windows.NewLazySystemDLL("comdlg32.dll")
	shell32  = windows.NewLazySystemDLL("shell32.dll")
	ole32    = windows.NewLazySystemDLL("ole32.dll")

	procGetOpenFileNameW     = comdlg32.NewProc("GetOpenFileNameW")
	procCommDlgExtendedErr   = comdlg32.NewProc("CommDlgExtendedError")
	procMessageBoxW          = user32.NewProc("MessageBoxW")
	procSHBrowseForFolderW   = shell32.NewProc("SHBrowseForFolderW")
	procSHGetPathFromIDListW = shell32.NewProc("SHGetPathFromIDListW")
	procCoTaskMemFree        = ole32.NewProc("CoTaskMemFree")
	procGetForegroundWindow  = user32.NewProc("GetForegroundWindow")
)

const (
	ofnAllowMultiSelect = 0x00000200
	ofnExplorer         = 0x00080000
	ofnFileMustExist    = 0x00001000
	ofnPathMustExist    = 0x00000800
	ofnHideReadOnly     = 0x00000004
	ofnNoChangeDir      = 0x00000008
	ofnEnableSizing     = 0x00800000

	mbOK          = 0x00000000
	mbIconError   = 0x00000010
	mbIconWarning = 0x00000030
	mbIconInfo    = 0x00000040
	mbSystemModal = 0x00001000

	fnErrBufferTooSmall = 0x3003
)

// openFileNameW 对应 OPENFILENAMEW（Unicode 版），布局与微软头文件一致；
// 64 位下 LP 指针均为 8 字节。
type openFileNameW struct {
	LStructSize       uint32
	HwndOwner         windows.HWND
	HInstance         windows.Handle
	LpstrFilter       *uint16
	LpstrCustomFilter *uint16
	NMaxCustFilter    uint32
	NFilterIndex      uint32
	LpstrFile         *uint16
	NMaxFile          uint32
	LpstrFileTitle    *uint16
	NMaxFileTitle     uint32
	LpstrInitialDir   *uint16
	LpstrTitle        *uint16
	Flags             uint32
	NFileOffset       uint16
	NFileExtension    uint16
	LpstrDefExt       *uint16
	LCustData         uintptr
	LpfnHook          uintptr
	LpstrTemplateName *uint16
	PvReserved        unsafe.Pointer
	DwReserved        uint32
	FlagsEx           uint32
}

type browseInfoW struct {
	HwndOwner      windows.HWND
	PidlRoot       unsafe.Pointer
	PSZDisplayName *uint16
	LpszTitle      *uint16
	UlFlags        uint32
	LpfnCallback   uintptr
	LParam         uintptr
	IImage         int32
}

const bifReturnOnlyFsDirs = 0x00000001

// nativePickFiles 弹出原生“打开文件”多选对话框，返回选中的绝对路径；取消返回 nil。
func nativePickFiles(owner windows.HWND, title string, initialDir string) ([]string, error) {
	// 过滤器：双 null 结尾。
	filter := "NCM 文件 (*.ncm)\x00*.ncm\x00所有文件 (*.*)\x00*.*\x00\x00"
	filter16, err := syscall.UTF16FromString(filter)
	if err != nil {
		return nil, fmt.Errorf("构建过滤器失败: %w", err)
	}
	title16, err := syscall.UTF16PtrFromString(title)
	if err != nil {
		return nil, err
	}
	var initDir16 *uint16
	if initialDir != "" {
		initDir16, err = syscall.UTF16PtrFromString(initialDir)
		if err != nil {
			return nil, err
		}
	}
	// 多选需要大缓冲（65536 个 uint16）。
	fileBuf := make([]uint16, 65536)
	ofn := openFileNameW{
		LStructSize:     uint32(unsafe.Sizeof(openFileNameW{})),
		HwndOwner:       owner,
		LpstrFilter:     &filter16[0],
		NFilterIndex:    1,
		LpstrFile:       &fileBuf[0],
		NMaxFile:        uint32(len(fileBuf)),
		LpstrInitialDir: initDir16,
		LpstrTitle:      title16,
		Flags:           ofnAllowMultiSelect | ofnExplorer | ofnFileMustExist | ofnPathMustExist | ofnHideReadOnly | ofnNoChangeDir | ofnEnableSizing,
	}
	r1, _, callErr := procGetOpenFileNameW.Call(uintptr(unsafe.Pointer(&ofn)))
	if r1 == 0 {
		errCode, _, _ := procCommDlgExtendedErr.Call()
		if errCode == 0 {
			// 用户取消：CommDlgExtendedError 为 0。
			return nil, nil
		}
		if errCode == fnErrBufferTooSmall {
			return nil, fmt.Errorf("选择的文件过多（超出系统对话框缓冲区），请分批选择")
		}
		_ = callErr
		return nil, fmt.Errorf("打开文件对话框失败（扩展错误 %d）", errCode)
	}
	return parseMultiSelectBuffer(fileBuf), nil
}

// parseMultiSelectBuffer 解析 GetOpenFileName 多选缓冲：
// - 单文件：单个完整路径，后跟双 null。
// - 多文件：第一个字符串是目录，其余是文件名，末尾双 null。
func parseMultiSelectBuffer(buf []uint16) []string {
	var parts []string
	start := 0
	for i, c := range buf {
		if c == 0 {
			if i == start {
				break // 双 null 结束
			}
			parts = append(parts, syscall.UTF16ToString(buf[start:i]))
			start = i + 1
		}
	}
	if len(parts) == 0 {
		return nil
	}
	if len(parts) == 1 {
		return []string{parts[0]}
	}
	dir := parts[0]
	out := make([]string, 0, len(parts)-1)
	for _, name := range parts[1:] {
		out = append(out, filepath.Join(dir, name))
	}
	return out
}

// nativePickFolder 弹出原生“浏览文件夹”对话框，返回选中目录；取消返回空串。
func nativePickFolder(owner windows.HWND, title string, initialDir string) (string, error) {
	// 需要初始化 COM 以支持新风格（BIF_NEWDIALOGSTYLE 需要 OleInitialize）。
	// 用 CoInitializeEx（单线程套间）；已初始化时返回 RPC_E_CHANGED_MODE (0x80010106)，忽略继续。
	ole32ProcCoInit := ole32.NewProc("CoInitializeEx")
	_, _, _ = ole32ProcCoInit.Call(0, 0x02) // COINIT_APARTMENTTHREADED=2
	// 不调用 CoUninitialize，由进程退出回收（Fyne 本身也会初始化 COM，重复初始化安全）。

	title16, err := syscall.UTF16PtrFromString(title)
	if err != nil {
		return "", err
	}
	var displayName [260]uint16
	bi := browseInfoW{
		HwndOwner:      owner,
		PSZDisplayName: &displayName[0],
		LpszTitle:      title16,
		UlFlags:        bifReturnOnlyFsDirs | 0x00000040, // BIF_NEWDIALOGSTYLE
	}
	if initialDir != "" {
		// 通过 pidlRoot 指向初始目录（解析显示名）。失败则从当前目录开始，不致命。
		init16, err := syscall.UTF16PtrFromString(initialDir)
		if err == nil {
			var pidl unsafe.Pointer
			procSHParse := shell32.NewProc("SHParseDisplayName")
			r, _, _ := procSHParse.Call(uintptr(unsafe.Pointer(init16)), 0, uintptr(unsafe.Pointer(&pidl)), 0, 0)
			if r == 0 && pidl != nil {
				bi.PidlRoot = pidl
				defer procCoTaskMemFree.Call(uintptr(pidl))
			}
		}
	}
	pidlPtr, _, _ := procSHBrowseForFolderW.Call(uintptr(unsafe.Pointer(&bi)))
	if pidlPtr == 0 {
		return "", nil
	}
	defer procCoTaskMemFree.Call(pidlPtr)
	var pathBuf [1024]uint16
	r, _, _ := procSHGetPathFromIDListW.Call(pidlPtr, uintptr(unsafe.Pointer(&pathBuf[0])))
	if r == 0 {
		return "", fmt.Errorf("读取所选文件夹失败")
	}
	return syscall.UTF16ToString(pathBuf[:]), nil
}

// nativeMessageBox 弹原生消息框（替代 Fyne dialog，避免自绘风格不一致）。
func nativeMessageBox(owner windows.HWND, text, title string, flags uint32) {
	t16, err1 := syscall.UTF16PtrFromString(text)
	c16, err2 := syscall.UTF16PtrFromString(title)
	if err1 != nil || err2 != nil {
		return
	}
	procMessageBoxW.Call(uintptr(owner), uintptr(unsafe.Pointer(t16)), uintptr(unsafe.Pointer(c16)), uintptr(flags|mbSystemModal))
}

// nativeErrorBox 便捷错误框。
func nativeErrorBox(owner windows.HWND, title string, err error) {
	if err == nil {
		return
	}
	nativeMessageBox(owner, err.Error(), title, mbOK|mbIconError)
}

// foregroundOwnerHWND 取当前前台窗口句柄作为对话框父窗口（拿不到则用桌面 0）。
func foregroundOwnerHWND() windows.HWND {
	h, _, _ := procGetForegroundWindow.Call()
	return windows.HWND(h)
}
