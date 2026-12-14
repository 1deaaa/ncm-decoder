package ncm

import (
	"fmt"
	"os"
)

// applyTagsWithFormat 按 sniffed/meta 决定通道并写入标签。
// 返回实际使用的格式；不支持的格式仅保留音频不报错（但在结果中说明）。
// 参数 expected 为 meta 中的 format（可能为空），sniffed 为文件头嗅探结果。
func applyTagsWithFormat(outputPath string, expected string, mata *Mata, image []byte, sniffed TagFormat) (TagFormat, error) {
	format := tagFormatForMata(expected, sniffed)
	switch format {
	case TagFLAC:
		return format, writeFLACTags(outputPath, mata, image)
	case TagMP3:
		return format, writeMP3Tags(outputPath, mata, image)
	case TagWAV:
		return format, writeWAVTags(outputPath, mata, image)
	case TagM4A:
		return format, writeM4ATags(outputPath, mata, image)
	case TagOgg:
		return format, writeOggTags(outputPath, mata, image)
	case TagAIFF:
		return format, writeAIFFTags(outputPath, mata, image)
	default:
		return format, nil
	}
}

// sniffFilePrefix 读取文件头用于格式嗅探（最多 1 MiB 足以覆盖各类头）。
func sniffFilePrefix(path string) (TagFormat, error) {
	f, err := os.Open(path)
	if err != nil {
		return TagNone, fmt.Errorf("读取文件头失败: %w", err)
	}
	defer f.Close()
	buf := make([]byte, 1<<20)
	n, err := f.Read(buf)
	if err != nil && n == 0 {
		return TagNone, fmt.Errorf("读取文件头失败: %w", err)
	}
	return sniffTagFormat(buf[:n]), nil
}
