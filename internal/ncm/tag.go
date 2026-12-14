package ncm

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"strings"
)

// 本文件实现 FLAC 与 MP3 的标签转写（对应 Java Converter.combineFile）：
// 把 NCM 元数据（标题/歌手/专辑）与专辑封面写回解密后的音频文件。
// WAV / M4A(AAC) / Ogg(Opus) / AIFF 的转写见 tag_wav.go、tag_m4a.go、tag_ogg.go；
// 分派入口见 tag_dispatch.go（按文件头嗅探 + meta format 双通道）。

// primaryArtist 取第一个歌手名（Java 版 artist[0][0]）。
func primaryArtist(mata *Mata) string {
	if mata == nil || len(mata.Artist) == 0 || len(mata.Artist[0]) == 0 {
		return ""
	}
	return mata.Artist[0][0]
}

// allArtists 以分隔符拼接全部歌手名（FLAC/MP3 通用）。
func allArtists(mata *Mata) string {
	if mata == nil {
		return ""
	}
	var names []string
	for _, a := range mata.Artist {
		if len(a) > 0 && a[0] != "" {
			names = append(names, a[0])
		}
	}
	return strings.Join(names, "; ")
}

// imageInfo 解码封面尺寸与 MIME（对应 Java 的 ImageIO.read + albumImageMimeType）。
// 与 Java 一致：能被 ImageIO 解码才写封面；解码失败则不写（但不阻断转换）。
func imageInfo(data []byte) (mime string, width, height, depth int, ok bool) {
	if len(data) == 0 {
		return "", 0, 0, 0, false
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return "", 0, 0, 0, false
	}
	switch format {
	case "png":
		mime = "image/png"
	case "jpeg":
		mime = "image/jpeg"
	case "gif":
		mime = "image/gif"
	default:
		mime = "image/jpeg"
	}
	depth = 24
	return mime, cfg.Width, cfg.Height, depth, true
}

// isDecodableImage 仅判断字节能否被标准库解码（测试用）。
func isDecodableImage(data []byte) bool {
	_, _, _, _, ok := imageInfo(data)
	return ok
}

// ---------------- FLAC ----------------

// flacBlock 表示一个 FLAC 元数据块。
type flacBlock struct {
	typ  byte
	data []byte
}

func parseFLACBlocks(data []byte) ([]flacBlock, []byte, error) {
	if len(data) < 4 || string(data[:4]) != "fLaC" {
		return nil, nil, fmt.Errorf("不是有效的 FLAC 文件（缺少 fLaC 头）")
	}
	rest := data[4:]
	var blocks []flacBlock
	for {
		if len(rest) < 4 {
			return nil, nil, fmt.Errorf("FLAC 元数据块不完整")
		}
		last := rest[0]&0x80 != 0
		typ := rest[0] & 0x7F
		length := int(rest[1])<<16 | int(rest[2])<<8 | int(rest[3])
		rest = rest[4:]
		if len(rest) < length {
			return nil, nil, fmt.Errorf("FLAC 元数据块数据不完整（type=%d len=%d）", typ, length)
		}
		payload := append([]byte{}, rest[:length]...)
		blocks = append(blocks, flacBlock{typ: typ, data: payload})
		rest = rest[length:]
		if last {
			break
		}
	}
	return blocks, rest, nil
}

func buildFLACBlocks(blocks []flacBlock) []byte {
	var buf bytes.Buffer
	buf.WriteString("fLaC")
	for i, b := range blocks {
		last := byte(0)
		if i == len(blocks)-1 {
			last = 0x80
		}
		buf.WriteByte(last | (b.typ & 0x7F))
		buf.Write([]byte{byte(len(b.data) >> 16), byte(len(b.data) >> 8), byte(len(b.data))})
		buf.Write(b.data)
	}
	return buf.Bytes()
}

// parseVorbisComment 解析 Vorbis 注释块，返回 vendor 与键值列表（键大写归一比较用小写存储）。
func parseVorbisComment(data []byte) (vendor string, comments [][2]string, err error) {
	r := &byteReader{b: data}
	vlen, err := r.u32le()
	if err != nil {
		return "", nil, err
	}
	vb, err := r.bytes(int(vlen))
	if err != nil {
		return "", nil, err
	}
	vendor = string(vb)
	count, err := r.u32le()
	if err != nil {
		return "", nil, err
	}
	for i := uint32(0); i < count; i++ {
		clen, err := r.u32le()
		if err != nil {
			return "", nil, err
		}
		cb, err := r.bytes(int(clen))
		if err != nil {
			return "", nil, err
		}
		s := string(cb)
		if eq := strings.IndexByte(s, '='); eq >= 0 {
			comments = append(comments, [2]string{s[:eq], s[eq+1:]})
		} else {
			comments = append(comments, [2]string{s, ""})
		}
	}
	return vendor, comments, nil
}

func buildVorbisComment(vendor string, comments [][2]string) []byte {
	var buf bytes.Buffer
	tmp := make([]byte, 4)
	binary.LittleEndian.PutUint32(tmp, uint32(len(vendor)))
	buf.Write(tmp)
	buf.WriteString(vendor)
	binary.LittleEndian.PutUint32(tmp, uint32(len(comments)))
	buf.Write(tmp)
	for _, c := range comments {
		s := c[0] + "=" + c[1]
		binary.LittleEndian.PutUint32(tmp, uint32(len(s)))
		buf.Write(tmp)
		buf.WriteString(s)
	}
	return buf.Bytes()
}

// setVorbisComment 设置/替换评论项（大小写不敏感，保留原始键写法时统一改用传入键名）。
func setVorbisComment(comments [][2]string, key, value string) [][2]string {
	out := comments[:0]
	for _, c := range comments {
		if strings.EqualFold(c[0], key) {
			continue
		}
		out = append(out, c)
	}
	return append(out, [2]string{key, value})
}

// buildFLACPicture 构建 FLAC PICTURE 块数据（对应 Java MetadataBlockDataPicture 参数：type=3 前封面）。
func buildFLACPicture(mime string, width, height, depth int, image []byte) []byte {
	var buf bytes.Buffer
	putU32 := func(n uint32) {
		b := make([]byte, 4)
		binary.BigEndian.PutUint32(b, n)
		buf.Write(b)
	}
	putU32(3) // picture type: 前封面
	putU32(uint32(len(mime)))
	buf.WriteString(mime)
	putU32(0) // description 为空
	putU32(uint32(width))
	putU32(uint32(height))
	putU32(uint32(depth))
	putU32(0) // colors (0=不适用)
	putU32(uint32(len(image)))
	buf.Write(image)
	return buf.Bytes()
}

func writeFLACTags(path string, mata *Mata, image []byte) error {
	data, err := readWholeFile(path)
	if err != nil {
		return err
	}
	blocks, audioRest, err := parseFLACBlocks(data)
	if err != nil {
		return err
	}
	// 找到块索引：STREAMINFO 必须在第一位（保留原样），其余块顺序保持（替换评论块，去掉旧 PICTURE）。
	var streamInfo *flacBlock
	var others []flacBlock
	vendor := ""
	var comments [][2]string
	seenComment := false
	for i := range blocks {
		b := blocks[i]
		switch b.typ {
		case 0: // STREAMINFO
			cp := b
			streamInfo = &cp
		case 4: // VORBIS_COMMENT
			v, cs, err := parseVorbisComment(b.data)
			if err != nil {
				return fmt.Errorf("解析 FLAC 评论块失败: %w", err)
			}
			vendor, comments, seenComment = v, cs, true
		case 6: // PICTURE：丢弃旧封面，后统一插入新封面
			continue
		default:
			others = append(others, b)
		}
	}
	if streamInfo == nil {
		return fmt.Errorf("FLAC 缺少 STREAMINFO 块")
	}
	if !seenComment {
		vendor = "ncm-decoder"
	}
	comments = setVorbisComment(comments, "TITLE", mata.MusicName)
	if a := allArtists(mata); a != "" {
		comments = setVorbisComment(comments, "ARTIST", a)
	}
	comments = setVorbisComment(comments, "ALBUM", mata.Album)

	newBlocks := []flacBlock{*streamInfo}
	newBlocks = append(newBlocks, flacBlock{typ: 4, data: buildVorbisComment(vendor, comments)})
	// 封面：解码成功才写入（与 Java 一致：image!=null 才写）。
	if mime, w, h, d, ok := imageInfo(image); ok {
		newBlocks = append(newBlocks, flacBlock{typ: 6, data: buildFLACPicture(mime, w, h, d, image)})
	}
	newBlocks = append(newBlocks, others...)

	out := append(buildFLACBlocks(newBlocks), audioRest...)
	return writeWholeFile(path, out)
}

// ---------------- MP3 / ID3v2.4 ----------------

func writeMP3Tags(path string, mata *Mata, image []byte) error {
	data, err := readWholeFile(path)
	if err != nil {
		return err
	}
	// 剥离已有 ID3v2 标签（若有）与 ID3v1 尾标后，重新写入 ID3v2.4。
	audio := data
	if len(audio) >= 10 && string(audio[:3]) == "ID3" {
		size := synchsafeInt(audio[6:10])
		end := 10 + size
		if len(audio) >= 3 && len(audio) > 10 && audio[3] >= 3 {
			// 含 footer 标志
			if audio[5]&0x10 != 0 {
				end += 10
			}
		}
		if end <= len(audio) && end >= 10 {
			audio = audio[end:]
		}
	}
	if len(audio) >= 128 && string(audio[len(audio)-128:len(audio)-125]) == "TAG" {
		audio = audio[:len(audio)-128]
	}

	payload := buildID3v24Payload(mata, image)
	if len(payload) == 0 {
		return writeWholeFile(path, audio)
	}
	out := append(append([]byte{}, payload...), audio...)
	return writeWholeFile(path, out)
}

func writeTextFrame(buf *bytes.Buffer, id, text string) {
	if text == "" {
		return
	}
	// UTF-8 文本帧：编码标记 3 + 文本
	body := append([]byte{3}, []byte(text)...)
	writeFrame(buf, id, body)
}

func writeFrame(buf *bytes.Buffer, id string, body []byte) {
	buf.WriteString(id)
	sz := synchsafeBytes(len(body)) // ID3v2.4 帧大小为 synchsafe
	buf.Write(sz)
	buf.Write([]byte{0, 0}) // 标志
	buf.Write(body)
}

func synchsafeBytes(n int) []byte {
	return []byte{
		byte((n >> 21) & 0x7F),
		byte((n >> 14) & 0x7F),
		byte((n >> 7) & 0x7F),
		byte(n & 0x7F),
	}
}

func synchsafeInt(b []byte) int {
	if len(b) < 4 {
		return 0
	}
	return int(b[0]&0x7F)<<21 | int(b[1]&0x7F)<<14 | int(b[2]&0x7F)<<7 | int(b[3]&0x7F)
}

// ---------------- 小工具 ----------------

type byteReader struct {
	b   []byte
	pos int
}

func (r *byteReader) u32le() (uint32, error) {
	if r.pos+4 > len(r.b) {
		return 0, fmt.Errorf("数据不足")
	}
	v := binary.LittleEndian.Uint32(r.b[r.pos:])
	r.pos += 4
	return v, nil
}

func (r *byteReader) bytes(n int) ([]byte, error) {
	if n < 0 || r.pos+n > len(r.b) {
		return nil, fmt.Errorf("数据不足（需要 %d 字节）", n)
	}
	out := r.b[r.pos : r.pos+n]
	r.pos += n
	return out, nil
}
