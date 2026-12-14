package ncm

import (
	"bytes"
	"fmt"
	"strings"
)

// TagFormat 标识输出音频的标签容器类型。
type TagFormat int

const (
	TagNone TagFormat = iota
	TagFLAC
	TagMP3
	TagWAV
	TagM4A
	TagOgg
	TagAIFF
)

// tagFormatForMata 按元数据 format + 文件头嗅探结果解析要走的标签通道。
// metaFormat 优先（如 "flac"/".MP3"），嗅探仅在 metaFormat 为空或未知时兜底。
func tagFormatForMata(metaFormat string, sniffed TagFormat) TagFormat {
	f := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(metaFormat, ".")))
	switch f {
	case "flac", "fla":
		return TagFLAC
	case "mp3", "mp2", "mpa", "mpeg":
		return TagMP3
	case "wav", "wave", "bwf":
		return TagWAV
	case "m4a", "mp4", "aac", "alac", "m4p", "m4b":
		return TagM4A
	case "ogg", "oga", "opus", "spx":
		return TagOgg
	case "aiff", "aif", "aifc":
		return TagAIFF
	default:
		return sniffed
	}
}

// sniffTagFormat 按文件头识别标签容器（用于兜底与无法从 meta 推出时）。
func sniffTagFormat(data []byte) TagFormat {
	if len(data) >= 4 && string(data[:4]) == "fLaC" {
		return TagFLAC
	}
	if len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WAVE" {
		return TagWAV
	}
	if len(data) >= 12 && string(data[:4]) == "FORM" && (string(data[8:12]) == "AIFF" || string(data[8:12]) == "AIFC") {
		return TagAIFF
	}
	if len(data) >= 12 && string(data[4:8]) == "ftyp" {
		return TagM4A
	}
	if len(data) >= 4 && string(data[:4]) == "OggS" {
		return TagOgg
	}
	// MP3：ID3v2 头或裸 MPEG 帧同步兜底。
	if len(data) >= 3 && string(data[:3]) == "ID3" {
		return TagMP3
	}
	if len(data) >= 2 && data[0] == 0xFF && data[1]&0xE0 == 0xE0 {
		return TagMP3
	}
	return TagNone
}

// formatName 返回格式的中文短名（供日志/状态栏）。
func formatName(f TagFormat) string {
	switch f {
	case TagFLAC:
		return "FLAC"
	case TagMP3:
		return "MP3"
	case TagWAV:
		return "WAV"
	case TagM4A:
		return "M4A/AAC"
	case TagOgg:
		return "Ogg/Opus"
	case TagAIFF:
		return "AIFF"
	default:
		return "原始格式"
	}
}

// tagSupportNote 返回“不支持标签”时的说明（空串表示支持）。
func tagSupportNote(f TagFormat) string {
	if f == TagNone {
		return "该原始格式暂不支持标签写入，已保留解密音频"
	}
	return ""
}

var _ = bytes.MinRead
var _ = fmt.Sprintf
