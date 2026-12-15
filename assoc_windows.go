//go:build windows

// Windows 系统 .ncm 文件默认打开方式管理：
// 1. 通过 HKCU\Software\Classes 与 RegisteredApplications 注册当前可执行文件（无需管理员权限）。
// 2. 通过 shlwapi!AssocQueryStringW 校验系统当前生效的 .ncm 默认程序。
// 3. 当系统已被其他默认程序锁定（UserChoice）时，引导用户前往系统「默认应用」页面确认。
package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	ncmExt      = ".ncm"
	ncmProgID   = "ncm-decoder.ncm"
	ncmAppID    = "ncm-decoder"
	ncmTypeDesc = "双击解密到当前目录"

	assocStrExecutable = 2
	shcneAssocChanged  = 0x08000000
	shcnfIDList        = 0x0000
	swShowNormal       = 1
)

var (
	shlwapi = windows.NewLazySystemDLL("shlwapi.dll")

	procAssocQueryStringW = shlwapi.NewProc("AssocQueryStringW")
	procSHChangeNotify    = shell32.NewProc("SHChangeNotify")
	procShellExecuteW     = shell32.NewProc("ShellExecuteW")
)

func currentExePath() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.Clean(exe), nil
}

func notifyAssocChanged() {
	_, _, _ = procSHChangeNotify.Call(uintptr(shcneAssocChanged), uintptr(shcnfIDList), 0, 0)
}

func queryNCMHandlerExe() string {
	extPtr, err := syscall.UTF16PtrFromString(ncmExt)
	if err != nil {
		return ""
	}
	verbPtr, err := syscall.UTF16PtrFromString("open")
	if err != nil {
		return ""
	}
	buf := make([]uint16, 1024)
	cch := uint32(len(buf))
	hr, _, _ := procAssocQueryStringW.Call(
		0,
		uintptr(assocStrExecutable),
		uintptr(unsafe.Pointer(extPtr)),
		uintptr(unsafe.Pointer(verbPtr)),
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(unsafe.Pointer(&cch)),
	)
	if int32(hr) < 0 {
		return ""
	}
	return strings.TrimSpace(syscall.UTF16ToString(buf))
}

func sameWindowsPath(a, b string) bool {
	if strings.TrimSpace(a) == "" || strings.TrimSpace(b) == "" {
		return false
	}
	return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
}

// isDefaultNCMAssociation 查询系统当前 .ncm 默认打开程序是否为本程序。
func isDefaultNCMAssociation() bool {
	exe, err := currentExePath()
	if err != nil {
		return false
	}
	handler := queryNCMHandlerExe()
	return sameWindowsPath(handler, exe)
}

// setDefaultNCMAssociation 注册本程序为 .ncm 默认打开方式。
// 若系统已锁定其他应用的 UserChoice，返回 needsUserSettings=true，由调用方引导到系统设置页。
func setDefaultNCMAssociation() (needsUserSettings bool, err error) {
	exe, err := currentExePath()
	if err != nil {
		return false, fmt.Errorf("获取程序路径失败: %w", err)
	}
	exeName := filepath.Base(exe)
	openCmd := fmt.Sprintf(`"%s" --open "%%1"`, exe)
	iconLoc := fmt.Sprintf(`"%s",0`, exe)

	// 记录原 HKCU\Software\Classes\.ncm 默认 ProgID，便于取消勾选时恢复。
	cfg := loadAppConfig()
	if prev := readRegDefaultString(registry.CURRENT_USER, `Software\Classes\.ncm`); prev != "" && prev != ncmProgID {
		cfg.PreviousNCMProgID = prev
		_ = saveAppConfig(cfg)
	}

	if err := setRegString(registry.CURRENT_USER, `Software\Classes\.ncm`, "", ncmProgID); err != nil {
		return false, fmt.Errorf("写入 .ncm 文件关联失败: %w", err)
	}
	if err := setRegString(registry.CURRENT_USER, `Software\Classes\.ncm\OpenWithProgids`, ncmProgID, ""); err != nil {
		return false, fmt.Errorf("写入 OpenWithProgids 失败: %w", err)
	}
	if err := setRegString(registry.CURRENT_USER, `Software\Classes\`+ncmProgID, "", ncmTypeDesc); err != nil {
		return false, fmt.Errorf("写入 ProgID 描述失败: %w", err)
	}
	if err := setRegString(registry.CURRENT_USER, `Software\Classes\`+ncmProgID+`\DefaultIcon`, "", iconLoc); err != nil {
		return false, fmt.Errorf("写入默认图标失败: %w", err)
	}
	if err := setRegString(registry.CURRENT_USER, `Software\Classes\`+ncmProgID+`\shell\open\command`, "", openCmd); err != nil {
		return false, fmt.Errorf("写入打开命令失败: %w", err)
	}

	appKey := `Software\Classes\Applications\` + exeName
	_ = setRegString(registry.CURRENT_USER, appKey, "FriendlyAppName", "NCM 转原始格式")
	_ = setRegString(registry.CURRENT_USER, appKey+`\SupportedTypes`, ncmExt, "")
	_ = setRegString(registry.CURRENT_USER, appKey+`\shell\open\command`, "", openCmd)

	capPath := `Software\` + ncmAppID + `\Capabilities`
	_ = setRegString(registry.CURRENT_USER, `Software\RegisteredApplications`, ncmAppID, capPath)
	_ = setRegString(registry.CURRENT_USER, capPath, "ApplicationName", "NCM 转原始格式")
	_ = setRegString(registry.CURRENT_USER, capPath, "ApplicationDescription", "静默解密网易云音乐 .ncm 文件为原始音频格式")
	_ = setRegString(registry.CURRENT_USER, capPath+`\FileAssociations`, ncmExt, ncmProgID)

	// 若 Explorer 仅留有空的 UserChoice 占位键（Progid 为空且无 Hash），清理之以使 Classes\.ncm 立即生效。
	cleanupEmptyUserChoice()
	notifyAssocChanged()

	return !isDefaultNCMAssociation(), nil
}

// syncDefaultNCMAssociationMetadata 在本程序已是默认打开方式时，同步更新文件类型提示与图标路径并刷新资源管理器缓存。
func syncDefaultNCMAssociationMetadata() {
	if !isDefaultNCMAssociation() {
		return
	}
	exe, err := currentExePath()
	if err != nil {
		return
	}
	iconLoc := fmt.Sprintf(`"%s",0`, exe)
	changed := false
	if readRegDefaultString(registry.CURRENT_USER, `Software\Classes\`+ncmProgID) != ncmTypeDesc {
		if setRegString(registry.CURRENT_USER, `Software\Classes\`+ncmProgID, "", ncmTypeDesc) == nil {
			changed = true
		}
	}
	if readRegDefaultString(registry.CURRENT_USER, `Software\Classes\`+ncmProgID+`\DefaultIcon`) != iconLoc {
		if setRegString(registry.CURRENT_USER, `Software\Classes\`+ncmProgID+`\DefaultIcon`, "", iconLoc) == nil {
			changed = true
		}
	}
	if changed {
		notifyAssocChanged()
	}
}

// unsetDefaultNCMAssociation 移除本程序的 .ncm 注册并尽可能恢复原关联。
// 若仍受系统 UserChoice 锁定指向本程序，返回 stillDefault=true。
func unsetDefaultNCMAssociation() (stillDefault bool, err error) {
	exe, err := currentExePath()
	if err != nil {
		return false, fmt.Errorf("获取程序路径失败: %w", err)
	}
	exeName := filepath.Base(exe)

	cfg := loadAppConfig()
	if cur := readRegDefaultString(registry.CURRENT_USER, `Software\Classes\.ncm`); cur == ncmProgID {
		if cfg.PreviousNCMProgID != "" {
			if err := setRegString(registry.CURRENT_USER, `Software\Classes\.ncm`, "", cfg.PreviousNCMProgID); err != nil {
				return false, fmt.Errorf("恢复原 .ncm 关联失败: %w", err)
			}
			cfg.PreviousNCMProgID = ""
			_ = saveAppConfig(cfg)
		} else {
			_ = deleteRegValue(registry.CURRENT_USER, `Software\Classes\.ncm`, "")
		}
	}

	_ = deleteRegValue(registry.CURRENT_USER, `Software\Classes\.ncm\OpenWithProgids`, ncmProgID)
	_ = deleteRegTree(registry.CURRENT_USER, `Software\Classes\`+ncmProgID)
	_ = deleteRegTree(registry.CURRENT_USER, `Software\Classes\Applications\`+exeName)
	_ = deleteRegValue(registry.CURRENT_USER, `Software\RegisteredApplications`, ncmAppID)
	_ = deleteRegTree(registry.CURRENT_USER, `Software\`+ncmAppID)

	notifyAssocChanged()
	return isDefaultNCMAssociation(), nil
}

// openDefaultAppsSettings 打开 Windows「默认应用」设置页面，便于用户在系统锁定 UserChoice 时完成切换。
func openDefaultAppsSettings() {
	if err := shellOpenURI("ms-settings:defaultapps?registeredAppUser=" + ncmAppID); err != nil {
		_ = shellOpenURI("ms-settings:defaultapps")
	}
}

func shellOpenURI(uri string) error {
	verb, err := syscall.UTF16PtrFromString("open")
	if err != nil {
		return err
	}
	target, err := syscall.UTF16PtrFromString(uri)
	if err != nil {
		return err
	}
	r, _, _ := procShellExecuteW.Call(
		0,
		uintptr(unsafe.Pointer(verb)),
		uintptr(unsafe.Pointer(target)),
		0,
		0,
		uintptr(swShowNormal),
	)
	if r <= 32 {
		return fmt.Errorf("ShellExecuteW 失败 (code=%d)", r)
	}
	return nil
}

func cleanupEmptyUserChoice() {
	const ucPath = `Software\Microsoft\Windows\CurrentVersion\Explorer\FileExts\.ncm\UserChoice`
	k, err := registry.OpenKey(registry.CURRENT_USER, ucPath, registry.QUERY_VALUE)
	if err != nil {
		return
	}
	progid, _, errP := k.GetStringValue("Progid")
	_, _, errH := k.GetStringValue("Hash")
	k.Close()
	if (errP == nil && strings.TrimSpace(progid) == "") && errors.Is(errH, registry.ErrNotExist) {
		_ = registry.DeleteKey(registry.CURRENT_USER, ucPath)
	}
}

func readRegDefaultString(root registry.Key, path string) string {
	k, err := registry.OpenKey(root, path, registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer k.Close()
	v, _, err := k.GetStringValue("")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(v)
}

func setRegString(root registry.Key, path, name, val string) error {
	k, _, err := registry.CreateKey(root, path, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	return k.SetStringValue(name, val)
}

func deleteRegValue(root registry.Key, path, name string) error {
	k, err := registry.OpenKey(root, path, registry.SET_VALUE)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return nil
		}
		return err
	}
	defer k.Close()
	if err := k.DeleteValue(name); err != nil && !errors.Is(err, registry.ErrNotExist) {
		return err
	}
	return nil
}

func deleteRegTree(root registry.Key, path string) error {
	k, err := registry.OpenKey(root, path, registry.ENUMERATE_SUB_KEYS|registry.QUERY_VALUE)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return nil
		}
		return err
	}
	names, _ := k.ReadSubKeyNames(-1)
	k.Close()
	for _, sub := range names {
		if err := deleteRegTree(root, path+`\`+sub); err != nil {
			return err
		}
	}
	if err := registry.DeleteKey(root, path); err != nil && !errors.Is(err, registry.ErrNotExist) {
		return err
	}
	return nil
}
