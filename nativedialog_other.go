//go:build !windows

// 非 Windows 平台暂不支持原生对话框，回退为无操作（桌面发行版仅 Windows）。
package main

import "errors"

const (
	mbOK       = 0x00000000
	mbIconInfo = 0x00000040
)

// nativePickFiles 非 Windows 占位实现（发行目标为 Windows，该平台返回错误提示）。
func nativePickFiles(owner uintptr, title string, initialDir string) ([]string, error) {
	return nil, errors.New("当前平台仅支持 Windows 原生对话框，请使用拖放添加文件")
}

func nativePickFolder(owner uintptr, title string, initialDir string) (string, error) {
	return "", errors.New("当前平台仅支持 Windows 原生对话框，请使用拖放添加文件")
}

func nativeMessageBox(owner uintptr, text, title string, flags uint32) {}

func nativeErrorBox(owner uintptr, title string, err error) {}

func foregroundOwnerHWND() uintptr { return 0 }
