package ncm

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"strings"
)

// AIFF/AIFC 标签：把 ID3v2.4 作为独立的 ID3 块嵌入 FORM 中（常见于 AIFF-C 的策略），
// 并重排 FORM 内各块顺序保持 ID3 块在前；同时把 NAME/AUTH/(c) 等 ANNO 块补齐：
//  - NAME = 标题，AUTH = 歌手，(c) 单独一条版权样式块存专辑（无标准专辑块，用 ANNO 存 "专辑: xxx"）。
// 简化说明：AIFF 本身无“专辑”原生字段，本实现按行业惯例把专辑挂在 ANNO；
// 播放器能读到标题/歌手/封面（ID3 APIC），专辑为附加信息。
// 若编解码为 AIFC 且含 FVER/COMT，同样保留原样仅插入新块。

func writeAIFFTags(path string, mata *Mata, image []byte) error {
	data, err := readWholeFile(path)
	if err != nil {
		return err
	}
	if len(data) < 12 || string(data[:4]) != "FORM" {
		return fmt.Errorf("不是有效的 AIFF 文件")
	}
	formType := string(data[8:12])
	if formType != "AIFF" && formType != "AIFC" {
		return fmt.Errorf("FORM 类型不是 AIFF/AIFC（%s）", formType)
	}
	rest := data[12:]
	var chunks []aiffChunk
	for len(rest) >= 8 {
		id := string(rest[0:4])
		size := int(binary.BigEndian.Uint32(rest[4:8]))
		if size < 0 {
			return fmt.Errorf("AIFF 块大小异常: %d", size)
		}
		padded := size
		if padded%2 == 1 {
			padded++
		}
		if len(rest) < 8+padded {
			if len(rest) < 8+size {
				return fmt.Errorf("AIFF 块不完整: %s", id)
			}
			padded = size
		}
		payload := append([]byte{}, rest[8:8+size]...)
		chunks = append(chunks, aiffChunk{id: id, data: payload})
		rest = rest[8+padded:]
	}

	// 剔除旧 ID3/NAME/AUTH/(c)/ANNO（只剔我们要重写的，其余保留）。
	var kept []aiffChunk
	for _, c := range chunks {
		switch c.id {
		case "ID3 ", "NAME", "AUTH", "(c)":
			continue
		}
		kept = append(kept, c)
	}

	// 先收集要插入的新块，再统一插到 COMM 之后（保持顺序：NAME/AUTH/ID3/ANNO）。
	var news []aiffChunk
	addText := func(id, val string) {
		if strings.TrimSpace(val) == "" {
			return
		}
		news = append(news, aiffChunk{id: id, data: append([]byte(val), 0)})
	}
	addText("NAME", mata.MusicName)
	if a := allArtists(mata); a != "" {
		addText("AUTH", a)
	}
	if payload := buildID3v24Payload(mata, image); len(payload) > 0 {
		news = append(news, aiffChunk{id: "ID3 ", data: payload})
	}
	if mata.Album != "" {
		addText("ANNO", "专辑: "+mata.Album)
	}
	kept = insertAfterCOMM(kept, news...)

	var body bytes.Buffer
	body.WriteString(formType)
	for _, c := range kept {
		body.WriteString(c.id)
		var sz [4]byte
		binary.BigEndian.PutUint32(sz[:], uint32(len(c.data)))
		body.Write(sz[:])
		body.Write(c.data)
		if len(c.data)%2 == 1 {
			body.WriteByte(0)
		}
	}
	var out bytes.Buffer
	out.WriteString("FORM")
	var total [4]byte
	binary.BigEndian.PutUint32(total[:], uint32(body.Len()))
	out.Write(total[:])
	out.Write(body.Bytes())
	return writeWholeFile(path, out.Bytes())
}

// aiffChunk 是 AIFF 块的类型别名（与 writeAIFFTags 内的局部类型等价，通过此函数统一处理）。
type aiffChunk struct {
	id   string
	data []byte
}

// insertAfterCOMM 把新块批量插入到 COMM 之后（找不到则置于尾）。
func insertAfterCOMM(chunks []aiffChunk, news ...aiffChunk) []aiffChunk {
	if len(news) == 0 {
		return chunks
	}
	idx := -1
	for i, c := range chunks {
		if c.id == "COMM" {
			idx = i
			break
		}
	}
	if idx < 0 {
		return append(chunks, news...)
	}
	out := make([]aiffChunk, 0, len(chunks)+len(news))
	out = append(out, chunks[:idx+1]...)
	out = append(out, news...)
	out = append(out, chunks[idx+1:]...)
	return out
}
