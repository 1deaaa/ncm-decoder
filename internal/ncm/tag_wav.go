package ncm

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"strings"
)

// WAV 标签策略：向 RIFF 文件追加 LIST/INFO 子块（INAM=标题, IART=歌手, IPRD=专辑）
// 与可选的 id3 子块（ID3v2.4，含 APIC 封面），并更新 RIFF 总大小。
// 若文件已有 LIST/INFO 或 id3 子块，先剔除再统一重写，避免重复。
// 关键：保持数据子块（data）字节不变，仅调整块头与新增块。

type riffChunk struct {
	id   string
	data []byte
	raw  []byte // 原始整块字节（含头与 pad）
}

func parseRIFF(data []byte) (riffType string, chunks []riffChunk, err error) {
	if len(data) < 12 || string(data[:4]) != "RIFF" {
		return "", nil, fmt.Errorf("不是有效的 RIFF 文件")
	}
	riffType = string(data[8:12])
	rest := data[12:]
	for len(rest) >= 8 {
		id := string(rest[0:4])
		// 块 ID 乱码必然是前块长度算错：尽早报错并带上偏移上下文（便于定位）。
		if !isPrintableASCII(id) {
			return "", nil, fmt.Errorf("RIFF 子块 ID 异常（错位）: %q hex=%x", id, rest[:min(8, len(rest))])
		}
		size := int(binary.LittleEndian.Uint32(rest[4:8]))
		if size < 0 {
			return "", nil, fmt.Errorf("RIFF 子块大小异常: %d", size)
		}
		padded := size
		if padded%2 == 1 {
			padded++
		}
		if len(rest) < 8+padded {
			// 容忍末尾被截断的 pad，直接按实际剩余处理。
			if len(rest) < 8+size {
				return "", nil, fmt.Errorf("RIFF 子块不完整: %s", id)
			}
			padded = size
		}
		raw := append([]byte{}, rest[:8+padded]...)
		payload := append([]byte{}, rest[8:8+size]...)
		chunks = append(chunks, riffChunk{id: id, data: payload, raw: raw})
		// 终止条件：rest 不足下一块头时停止；已读完精确到达文件尾也停止。
		if len(rest) == 8+padded {
			rest = nil
			break
		}
		// 若剩余不足 8 字节视为尾部填充，停止（避免把音频零误读成假块头）。
		if len(rest)-(8+padded) < 8 {
			break
		}
		rest = rest[8+padded:]
	}
	return riffType, chunks, nil
}

func buildRIFF(riffType string, chunks []riffChunk) []byte {
	var body bytes.Buffer
	body.WriteString(riffType)
	for _, c := range chunks {
		// 若已有 raw 且 id 未变，直接用原始整块（避免重算时 pad/长度不一致）。
		// 新建块的 raw 为空，走标准拼接。
		if len(c.raw) > 0 {
			body.Write(c.raw)
			continue
		}
		body.WriteString(c.id)
		var sz [4]byte
		binary.LittleEndian.PutUint32(sz[:], uint32(len(c.data)))
		body.Write(sz[:])
		body.Write(c.data)
		if len(c.data)%2 == 1 {
			body.WriteByte(0)
		}
	}
	var out bytes.Buffer
	out.WriteString("RIFF")
	var total [4]byte
	binary.LittleEndian.PutUint32(total[:], uint32(body.Len()))
	out.Write(total[:])
	out.Write(body.Bytes())
	return out.Bytes()
}

func isPrintableASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] > 0x7e {
			return false
		}
	}
	return true
}

func isInfoChunk(c riffChunk) bool {
	if c.id != "LIST" || len(c.data) < 4 {
		return false
	}
	return string(c.data[:4]) == "INFO"
}

func writeWAVTags(path string, mata *Mata, image []byte) error {
	data, err := readWholeFile(path)
	if err != nil {
		return err
	}
	riffType, chunks, err := parseRIFF(data)
	if err != nil {
		return err
	}
	if riffType != "WAVE" {
		return fmt.Errorf("RIFF 类型不是 WAVE（%s），已跳过标签写入", riffType)
	}
	// 剔除已有 LIST/INFO 与旧 ID3 子块（含 "id3"/"ID3 " 两种写法）。
	var kept []riffChunk
	for _, c := range chunks {
		if isInfoChunk(c) || c.id == "id3" || c.id == "ID3 " {
			continue
		}
		kept = append(kept, c)
	}

	// 构建 LIST/INFO。
	var info bytes.Buffer
	info.WriteString("INFO")
	putField := func(id, val string) {
		if val == "" {
			return
		}
		info.WriteString(id)
		payload := []byte(val)
		// 以 NUL 结尾（INFO 惯例），长度含结尾零。
		payload = append(payload, 0)
		var sz [4]byte
		binary.LittleEndian.PutUint32(sz[:], uint32(len(payload)))
		info.Write(sz[:])
		info.Write(payload)
		if len(payload)%2 == 1 {
			info.WriteByte(0)
		}
	}
	putField("INAM", mata.MusicName)
	if a := allArtists(mata); a != "" {
		putField("IART", a)
	}
	putField("IPRD", mata.Album)
	infoChunk := riffChunk{id: "LIST", data: info.Bytes()}

	// 定位 fmt 之后插入（惯例：fmt/fact/bext 之后、data 之前）；找不到 data 则置于末尾。
	insertAt := len(kept)
	for i, c := range kept {
		if c.id == "data" {
			insertAt = i
			break
		}
	}
	out := make([]riffChunk, 0, len(kept)+2)
	out = append(out, kept[:insertAt]...)
	out = append(out, infoChunk)

	// 可选的 ID3 块（含封面 APIC）：RIFF 里惯例用 "ID3 "（尾随空格对齐 4 字节），
	// 避免与 ID3v2 标签头 "ID3" 混淆。内容仍是完整 ID3v2.4 标签（含 10 字节头）。
	if id3Payload := buildID3v24Payload(mata, image); len(id3Payload) > 0 {
		out = append(out, riffChunk{id: "ID3 ", data: id3Payload})
	}
	out = append(out, kept[insertAt:]...)

	return writeWholeFile(path, buildRIFF(riffType, out))
}

// buildID3v24Payload 构建 ID3v2.4 标签体（不含 10 字节文件头），
// 供 MP3 直接拼接、WAV 的 id3 子块复用。
func buildID3v24Payload(mata *Mata, image []byte) []byte {
	frames := new(bytes.Buffer)
	writeTextFrame(frames, "TIT2", mata.MusicName)
	if a := allArtists(mata); a != "" {
		writeTextFrame(frames, "TPE1", a)
	}
	writeTextFrame(frames, "TALB", mata.Album)
	if mime, _, _, _, ok := imageInfo(image); ok {
		var apic bytes.Buffer
		apic.WriteByte(3)
		apic.WriteString(mime)
		apic.WriteByte(0)
		apic.WriteByte(3)
		apic.WriteByte(0)
		apic.Write(image)
		writeFrame(frames, "APIC", apic.Bytes())
	}
	if frames.Len() == 0 {
		return nil
	}
	payload := frames.Bytes()
	size := synchsafeBytes(len(payload))
	hdr := []byte{'I', 'D', '3', 4, 0, 0, size[0], size[1], size[2], size[3]}
	return append(hdr, payload...)
}

var _ = strings.Join
