//go:build windows

// Windows 原生文件选择器（现代 Common Item Dialog）：
// 直接调用系统 COM 接口 IFileOpenDialog（CLSID_FileOpenDialog），
// 呈现与资源管理器一致的大窗口（导航栏 + 列表 + 文件名框 + 打开/取消按钮）。
// - 选文件：多选 + .ncm 过滤（FOS_ALLOWMULTISELECT）
// - 选文件夹：同一对话框 + FOS_PICKFOLDERS（选择文件夹样式）
// - 错误提示：MessageBoxW
// owner 为 0 时对话框无父窗口；传入主窗口句柄时模态居中于其上方。
// COM 初始化：Fyne 已初始化 COM 时 CoInitializeEx 返回 RPC_E_CHANGED_MODE，
// 本文件忽略该错误继续调用（与 Fyne 共用同一 Apartment）。
package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"unsafe"

	"github.com/go-ole/go-ole"
	"golang.org/x/sys/windows"
)

var (
	user32  = windows.NewLazySystemDLL("user32.dll")
	ole32   = windows.NewLazySystemDLL("ole32.dll")
	shell32 = windows.NewLazySystemDLL("shell32.dll")

	procMessageBoxW                 = user32.NewProc("MessageBoxW")
	procGetForegroundWindow         = user32.NewProc("GetForegroundWindow")
	procCoCreateInstance            = ole32.NewProc("CoCreateInstance")
	procSHCreateItemFromParsingName = shell32.NewProc("SHCreateItemFromParsingName")
	procCoInitializeEx              = ole32.NewProc("CoInitializeEx")
)

const (
	mbOK          = 0x00000000
	mbIconError   = 0x00000010
	mbIconWarning = 0x00000030
	mbIconInfo    = 0x00000040
	mbSystemModal = 0x00001000

	// HRESULT_CANCELLED (0x800704C7) —— 用户在现代对话框点取消时 Show 返回此码。
	hrCancelled = 0x800704C7

	// FILEOPENDIALOGOPTIONS
	fosPickFolders      = 0x20
	fosForceFileSystem  = 0x40
	fosAllowMultiSelect = 0x200
	fosNoChangeDir      = 0x8
	fosPathMustExist    = 0x800
	fosFileMustExist    = 0x1000

	sigdnFileSysPath = 0x80058000 // SIGDN_FILESYSPATH

	coinitApartmentThreaded = 0x2
	clsctxInProcServer      = 0x1
)

var (
	clsidFileOpenDialog = windows.GUID{
		Data1: 0xDC1C5A9C, Data2: 0xE88A, Data3: 0x4DDE,
		Data4: [8]byte{0xA5, 0xA1, 0x60, 0xF8, 0x2A, 0x20, 0xAE, 0xF7},
	}
	iidIFileOpenDialog = windows.GUID{
		Data1: 0xD57C7288, Data2: 0xD4AD, Data3: 0x4768,
		Data4: [8]byte{0xBE, 0x02, 0x9D, 0x96, 0x95, 0x32, 0xD9, 0x60},
	}
	iidIShellItem = windows.GUID{
		Data1: 0x43826D1E, Data2: 0xE718, Data3: 0x42EE,
		Data4: [8]byte{0xBC, 0x55, 0xA1, 0x26, 0x1C, 0x37, 0xB8, 0xFE},
	}
)

var errDialogCancelled = errors.New("cancelled by user")

// ---- COM 接口虚表（按官方头文件顺序；IUnknown 三槽 + IModalWindow.Show 在最前） ----

type unknownVtbl struct {
	QueryInterface uintptr
	AddRef         uintptr
	Release        uintptr
}

type iFileDialogVtbl struct {
	unknownVtbl
	Show                uintptr // IModalWindow::Show
	SetFileTypes        uintptr
	SetFileTypeIndex    uintptr
	GetFileTypeIndex    uintptr
	Advise              uintptr
	Unadvise            uintptr
	SetOptions          uintptr
	GetOptions          uintptr
	SetDefaultFolder    uintptr
	SetFolder           uintptr
	GetFolder           uintptr
	GetCurrentSelection uintptr
	SetFileName         uintptr
	GetFileName         uintptr
	SetTitle            uintptr
	SetOkButtonLabel    uintptr
	SetFileNameLabel    uintptr
	GetResult           uintptr
	AddPlace            uintptr
	SetDefaultExtension uintptr
	Close               uintptr
	SetClientGuid       uintptr
	ClearClientData     uintptr
	SetFilter           uintptr
}

type iFileOpenDialogVtbl struct {
	iFileDialogVtbl
	GetResults       uintptr
	GetSelectedItems uintptr
}

type iFileDialog struct {
	vtbl *iFileOpenDialogVtbl
}

type iShellItemVtbl struct {
	unknownVtbl
	BindToHandler  uintptr
	GetParent      uintptr
	GetDisplayName uintptr
	GetAttributes  uintptr
	Compare        uintptr
}

type iShellItem struct {
	vtbl *iShellItemVtbl
}

type iShellItemArrayVtbl struct {
	unknownVtbl
	BindToHandler              uintptr
	GetPropertyStore           uintptr
	GetPropertyDescriptionList uintptr
	GetAttributes              uintptr
	GetCount                   uintptr
	GetItemAt                  uintptr
	EnumItems                  uintptr
}

type iShellItemArray struct {
	vtbl *iShellItemArrayVtbl
}

type comDlgFilterSpec struct {
	PszName *int16
	PszSpec *int16
}

// ---- HRESULT 辅助 ----

func hresultFailed(hr uintptr) bool { return int32(hr) < 0 }

func hresultError(hr uintptr) error {
	if !hresultFailed(hr) {
		return nil
	}
	if uint32(hr) == hrCancelled {
		return errDialogCancelled
	}
	return fmt.Errorf("COM 调用失败 (HRESULT=0x%08X)", uint32(hr))
}

func comRelease(ptr unsafe.Pointer) {
	if ptr == nil {
		return
	}
	vtbl := (**unknownVtbl)(ptr)
	_, _, _ = syscall.SyscallN((*vtbl).Release, uintptr(ptr))
}

// 初始化 COM（已初始化时忽略 RPC_E_CHANGED_MODE）。
func ensureCOM() {
	_, _, _ = procCoInitializeEx.Call(0, coinitApartmentThreaded)
}

func createFileOpenDialog() (*iFileDialog, error) {
	ensureCOM()
	var unknown *iFileDialog
	// CoCreateInstance(CLSID, NULL, CLSCTX_INPROC_SERVER, IID_IFileOpenDialog, &dlg)
	r, _, _ := syscall.Syscall6(procCoCreateInstance.Addr(), 5,
		uintptr(unsafe.Pointer(&clsidFileOpenDialog)),
		0,
		uintptr(clsctxInProcServer),
		uintptr(unsafe.Pointer(&iidIFileOpenDialog)),
		uintptr(unsafe.Pointer(&unknown)),
		0)
	if hresultFailed(r) {
		return nil, hresultError(r)
	}
	if unknown == nil {
		return nil, fmt.Errorf("创建文件对话框失败（返回空对象）")
	}
	return unknown, nil
}

func (d *iFileDialog) callShow(owner windows.HWND) error {
	ret, _, _ := syscall.SyscallN(d.vtbl.Show, uintptr(unsafe.Pointer(d)), uintptr(owner))
	return hresultError(ret)
}

func (d *iFileDialog) setTitle(title string) error {
	p := ole.SysAllocString(title)
	defer ole.SysFreeString(p)
	ret, _, _ := syscall.SyscallN(d.vtbl.SetTitle, uintptr(unsafe.Pointer(d)), uintptr(unsafe.Pointer(p)))
	return hresultError(ret)
}

func (d *iFileDialog) setOptions(options uint32) error {
	ret, _, _ := syscall.SyscallN(d.vtbl.SetOptions, uintptr(unsafe.Pointer(d)), uintptr(options))
	return hresultError(ret)
}

func (d *iFileDialog) getOptions() (uint32, error) {
	var opts uint32
	ret, _, _ := syscall.SyscallN(d.vtbl.GetOptions, uintptr(unsafe.Pointer(d)), uintptr(unsafe.Pointer(&opts)))
	return opts, hresultError(ret)
}

func (d *iFileDialog) addOptions(extra uint32) error {
	cur, err := d.getOptions()
	if err != nil {
		return err
	}
	return d.setOptions(cur | extra)
}

func (d *iFileDialog) setFileTypes(specs []comDlgFilterSpec) error {
	if len(specs) == 0 {
		return nil
	}
	ret, _, _ := syscall.SyscallN(d.vtbl.SetFileTypes,
		uintptr(unsafe.Pointer(d)),
		uintptr(len(specs)),
		uintptr(unsafe.Pointer(&specs[0])))
	return hresultError(ret)
}

func (d *iFileDialog) setFolderPath(path string, isDefault bool) error {
	item, err := createShellItemFromPath(path)
	if err != nil {
		return err
	}
	defer comRelease(unsafe.Pointer(item))
	fn := d.vtbl.SetFolder
	if isDefault {
		fn = d.vtbl.SetDefaultFolder
	}
	ret, _, _ := syscall.SyscallN(fn, uintptr(unsafe.Pointer(d)), uintptr(unsafe.Pointer(item)))
	return hresultError(ret)
}

func (d *iFileDialog) getResultPath() (string, error) {
	var item *iShellItem
	ret, _, _ := syscall.SyscallN(d.vtbl.GetResult, uintptr(unsafe.Pointer(d)), uintptr(unsafe.Pointer(&item)))
	if err := hresultError(ret); err != nil {
		return "", err
	}
	if item == nil {
		return "", errDialogCancelled
	}
	defer comRelease(unsafe.Pointer(item))
	return shellItemDisplayPath(item)
}

func (d *iFileDialog) getResultsPaths() ([]string, error) {
	var arr *iShellItemArray
	ret, _, _ := syscall.SyscallN(d.vtbl.GetResults, uintptr(unsafe.Pointer(d)), uintptr(unsafe.Pointer(&arr)))
	if err := hresultError(ret); err != nil {
		return nil, err
	}
	if arr == nil {
		return nil, errDialogCancelled
	}
	defer comRelease(unsafe.Pointer(arr))
	var count uint32
	ret, _, _ = syscall.SyscallN(arr.vtbl.GetCount, uintptr(unsafe.Pointer(arr)), uintptr(unsafe.Pointer(&count)))
	if err := hresultError(ret); err != nil {
		return nil, err
	}
	out := make([]string, 0, count)
	for i := uint32(0); i < count; i++ {
		var item *iShellItem
		ret, _, _ = syscall.SyscallN(arr.vtbl.GetItemAt, uintptr(unsafe.Pointer(arr)), uintptr(i), uintptr(unsafe.Pointer(&item)))
		if err := hresultError(ret); err != nil {
			return nil, err
		}
		if item == nil {
			continue
		}
		p, err := shellItemDisplayPath(item)
		comRelease(unsafe.Pointer(item))
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}

func createShellItemFromPath(path string) (*iShellItem, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	p := ole.SysAllocString(abs)
	defer ole.SysFreeString(p)
	var item *iShellItem
	r, _, _ := procSHCreateItemFromParsingName.Call(
		uintptr(unsafe.Pointer(p)), 0,
		uintptr(unsafe.Pointer(&iidIShellItem)),
		uintptr(unsafe.Pointer(&item)))
	if hresultFailed(r) {
		return nil, hresultError(r)
	}
	return item, nil
}

func shellItemDisplayPath(item *iShellItem) (string, error) {
	var namePtr *uint16
	ret, _, _ := syscall.SyscallN(item.vtbl.GetDisplayName, uintptr(unsafe.Pointer(item)), uintptr(sigdnFileSysPath), uintptr(unsafe.Pointer(&namePtr)))
	if err := hresultError(ret); err != nil {
		return "", err
	}
	defer ole.CoTaskMemFree(uintptr(unsafe.Pointer(namePtr)))
	return ole.LpOleStrToString(namePtr), nil
}

func pathExists(p string) bool {
	if p == "" {
		return false
	}
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}

// ---------------- 对外 API（与 gui.go 约定一致） ----------------

// nativePickFiles 弹出原生“打开文件”多选对话框（资源管理器样式），取消返回 nil。
func nativePickFiles(owner windows.HWND, title string, initialDir string) ([]string, error) {
	dlg, err := createFileOpenDialog()
	if err != nil {
		return nil, err
	}
	defer comRelease(unsafe.Pointer(dlg))

	if title != "" {
		if err := dlg.setTitle(title); err != nil {
			return nil, err
		}
	}
	// 过滤器：先设 .ncm，再设全部文件（对话框默认选中第一项）。
	name1 := ole.SysAllocString("NCM 文件 (*.ncm)")
	spec1 := ole.SysAllocString("*.ncm")
	name2 := ole.SysAllocString("所有文件 (*.*)")
	spec2 := ole.SysAllocString("*.*")
	defer ole.SysFreeString(name1)
	defer ole.SysFreeString(spec1)
	defer ole.SysFreeString(name2)
	defer ole.SysFreeString(spec2)
	specs := []comDlgFilterSpec{{PszName: name1, PszSpec: spec1}, {PszName: name2, PszSpec: spec2}}
	if err := dlg.setFileTypes(specs); err != nil {
		return nil, err
	}
	if err := dlg.addOptions(fosAllowMultiSelect | fosForceFileSystem | fosNoChangeDir | fosPathMustExist | fosFileMustExist); err != nil {
		return nil, err
	}
	if pathExists(initialDir) {
		// SetDefaultFolder 决定首次打开位置（SetFolder 会覆盖 MRU 且只在对话框未显示时
		// 偶尔被忽略）；两者都调，确保初始目录直达目标路径。
		_ = dlg.setFolderPath(initialDir, true)
		_ = dlg.setFolderPath(initialDir, false)
	}
	if err := dlg.callShow(owner); err != nil {
		if errors.Is(err, errDialogCancelled) {
			return nil, nil
		}
		return nil, err
	}
	paths, err := dlg.getResultsPaths()
	if err != nil {
		if errors.Is(err, errDialogCancelled) {
			return nil, nil
		}
		return nil, err
	}
	return paths, nil
}

// nativePickFolder 弹出原生“选择文件夹”对话框（与文件对话框同款大窗口样式），取消返回空串。
func nativePickFolder(owner windows.HWND, title string, initialDir string) (string, error) {
	dlg, err := createFileOpenDialog()
	if err != nil {
		return "", err
	}
	defer comRelease(unsafe.Pointer(dlg))

	if title != "" {
		if err := dlg.setTitle(title); err != nil {
			return "", err
		}
	}
	if err := dlg.addOptions(fosPickFolders | fosForceFileSystem | fosNoChangeDir | fosPathMustExist); err != nil {
		return "", err
	}
	if pathExists(initialDir) {
		_ = dlg.setFolderPath(initialDir, true)
		_ = dlg.setFolderPath(initialDir, false)
	}
	if err := dlg.callShow(owner); err != nil {
		if errors.Is(err, errDialogCancelled) {
			return "", nil
		}
		return "", err
	}
	p, err := dlg.getResultPath()
	if err != nil {
		if errors.Is(err, errDialogCancelled) {
			return "", nil
		}
		return "", err
	}
	return p, nil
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
