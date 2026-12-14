package ncm

import (
	"fmt"
	"os"
)

// readWholeFile 读取整个文件（音频文件通常 tens MB，内存可承受；
// 转写阶段一次性处理，避免逐块改写头部的复杂性）。
func readWholeFile(path string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读取音频文件失败: %w", err)
	}
	return data, nil
}

func writeWholeFile(path string, data []byte) error {
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return fmt.Errorf("写回标签失败: %w", err)
	}
	return nil
}
