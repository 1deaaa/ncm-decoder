// 持久化配置：保存界面输出设置与原文件关联记录。
package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

type appConfig struct {
	OutputDir         string `json:"output_dir"`
	SubFolder         bool   `json:"sub_folder"`
	PreviousNCMProgID string `json:"previous_ncm_prog_id,omitempty"`
}

func configDirPath() string {
	if base, err := os.UserConfigDir(); err == nil && strings.TrimSpace(base) != "" {
		return filepath.Join(base, "ncm-decoder")
	}
	if exe, err := os.Executable(); err == nil {
		return filepath.Dir(exe)
	}
	return filepath.Join(os.TempDir(), "ncm-decoder")
}

func configFilePath() string {
	return filepath.Join(configDirPath(), "config.json")
}

func loadAppConfig() appConfig {
	data, err := os.ReadFile(configFilePath())
	if err != nil {
		return appConfig{}
	}
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
	var cfg appConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return appConfig{}
	}
	return cfg
}

func saveAppConfig(cfg appConfig) error {
	path := configFilePath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

func updateOutputConfig(outputDir string, subFolder bool) error {
	cfg := loadAppConfig()
	cfg.OutputDir = strings.TrimSpace(outputDir)
	cfg.SubFolder = subFolder
	return saveAppConfig(cfg)
}
