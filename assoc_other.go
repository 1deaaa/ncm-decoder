//go:build !windows

// 非 Windows 平台的文件关联占位实现（桌面发行目标为 Windows）。
package main

import "errors"

func isDefaultNCMAssociation() bool { return false }

func setDefaultNCMAssociation() (bool, error) {
	return false, errors.New("仅 Windows 平台支持设置系统 .ncm 默认打开方式")
}

func unsetDefaultNCMAssociation() (bool, error) {
	return false, errors.New("仅 Windows 平台支持取消系统 .ncm 默认打开方式")
}

func openDefaultAppsSettings() {}

func syncDefaultNCMAssociationMetadata() {}
