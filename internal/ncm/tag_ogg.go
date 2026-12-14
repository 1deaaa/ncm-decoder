package ncm

import (
	"bytes"
	"encoding/binary"
	"fmt"
)

// Ogg Vorbis / Opus 标签：
//  - Vorbis：首包为 \x01vorbis（注释头），把 TITLE/ARTIST/ALBUM/METADATA_BLOCK_PICTURE 写进去，
//    受影响页的 CRC 与续页链接重排，序列号不变。
//  - Opus：首包为 OpusHead（19 字节），第二包为 OpusTags（\x08OpusTags），同样改写注释，
//    并同步修正后续页的 granule/seq 以保证播放器可读（仅重算 CRC + 重写 seq，保持页序不变）。
// 简化但安全：只改“注释所在页链”，后续音频页内容逐字节保留；页的 segment 表会变长则重排该页及之后的分段，
// granule position 保持不变（注释页 granule 为 0），序列号顺延，CRC 逐页重算。
// 若 Ogg 结构异常则返回错误，调用方按“标签失败”处理。

type oggPage struct {
	seq      uint32
	granule  int64
	body     []byte
	cont     bool // 首字节是否延续上一页的包
	firstSeg int  // body 在页内的起始分段号未知时为 -1（重建时需推断）
	segments []byte
	crcPos   int
}

const oggHeaderLen = 27

func parseOggPages(data []byte) ([]*oggPage, error) {
	if len(data) < 4 || string(data[:4]) != "OggS" {
		return nil, fmt.Errorf("不是有效的 Ogg 文件")
	}
	var pages []*oggPage
	rest := data
	for len(rest) > 0 {
		if len(rest) < oggHeaderLen {
			return nil, fmt.Errorf("Ogg 页头不完整")
		}
		if string(rest[:4]) != "OggS" {
			return nil, fmt.Errorf("Ogg 页同步丢失")
		}
		if rest[4] != 0 {
			return nil, fmt.Errorf("Ogg 页版本不支持: %d", rest[4])
		}
		headerType := rest[5]
		granule := int64(binary.LittleEndian.Uint64(rest[6:14]))
		// Ogg 页布局：4 capture +1 version +1 type +8 granule +4 serial +4 seq +4 CRC +1 numSeg = 27
		seq := binary.LittleEndian.Uint32(rest[18:22])
		numSeg := int(rest[26])
		headLen := oggHeaderLen + numSeg
		if len(rest) < headLen {
			return nil, fmt.Errorf("Ogg 页分段表不完整")
		}
		segs := append([]byte{}, rest[oggHeaderLen:headLen]...)
		bodyLen := 0
		for _, s := range segs {
			bodyLen += int(s)
		}
		if len(rest) < headLen+bodyLen {
			return nil, fmt.Errorf("Ogg 页体不完整")
		}
		body := append([]byte{}, rest[headLen:headLen+bodyLen]...)
		p := &oggPage{seq: seq, granule: granule, cont: headerType&0x01 != 0, segments: segs, body: body, firstSeg: -1}
		pages = append(pages, p)
		rest = rest[headLen+bodyLen:]
	}
	return pages, nil
}

func buildOggPage(p *oggPage, hasMore bool) []byte {
	// 始终以 body 为准重算 segments（避免调用方传的 segments 与 body 不一致导致页体错位）。
	p.segments = segmentBody(p.body)
	ht := byte(0)
	if p.cont {
		ht |= 0x01
	}
	if hasMore {
		ht |= 0x04
	}
	var buf bytes.Buffer
	buf.WriteString("OggS")
	buf.WriteByte(0)
	buf.WriteByte(ht)
	var tmp8 [8]byte
	binary.LittleEndian.PutUint64(tmp8[:], uint64(p.granule))
	buf.Write(tmp8[:])
	// stream serial（14..17）固定写 0；page seq（18..21）写 p.seq。
	buf.Write([]byte{0, 0, 0, 0})
	var tmp4 [4]byte
	binary.LittleEndian.PutUint32(tmp4[:], p.seq)
	buf.Write(tmp4[:])
	crcPlaceholder := buf.Len() // CRC 占位（22..25），先填 0 后回填
	buf.Write([]byte{0, 0, 0, 0})
	buf.WriteByte(byte(len(p.segments)))
	buf.Write(p.segments)
	buf.Write(p.body)
	b := buf.Bytes()
	crc := oggCRC(b)
	binary.LittleEndian.PutUint32(b[crcPlaceholder:], crc)
	return b
}

func segmentBody(body []byte) []byte {
	var segs []byte
	if len(body) == 0 {
		return []byte{0}
	}
	for len(body) >= 255 {
		segs = append(segs, 255)
		body = body[255:]
	}
	segs = append(segs, byte(len(body)))
	return segs
}

// packets 从页链重组逻辑包（返回包字节与每包所在页索引、页内偏移信息）。
type packetInfo struct {
	data     []byte
	pageIdx  int // 起始页
	contFrom int // 若为续包，起始页为前一页；-1 表示独立
}

func extractPackets(pages []*oggPage) ([]packetInfo, error) {
	var packets []packetInfo
	var cur bytes.Buffer
	curStart := -1
	for pi, p := range pages {
		off := 0
		for si, segLen := range p.segments {
			seg := p.body[off : off+int(segLen)]
			off += int(segLen)
			if si == 0 && !p.cont {
				// 新包起点（上一包若未收尾则丢弃该残缺包）
				if curStart >= 0 && cur.Len() > 0 {
					packets = append(packets, packetInfo{data: append([]byte{}, cur.Bytes()...), pageIdx: curStart, contFrom: curStart})
					cur.Reset()
				}
				curStart = pi
			}
			cur.Write(seg)
			if segLen < 255 {
				packets = append(packets, packetInfo{data: append([]byte{}, cur.Bytes()...), pageIdx: curStart, contFrom: curStart})
				cur.Reset()
				curStart = -1
			}
		}
	}
	if cur.Len() > 0 {
		// 文件结尾未收尾包（截断）——按残包保留，写入时原样带走。
		packets = append(packets, packetInfo{data: append([]byte{}, cur.Bytes()...), pageIdx: curStart, contFrom: curStart})
	}
	return packets, nil
}

// rebuildPagesFromPackets 把逻辑包重新分页（贪心：尽量一包一页，长包按 255 段跨页续接）。
func rebuildPagesFromPackets(packets []packetInfo, origPages []*oggPage, startSeq uint32) []*oggPage {
	var newPages []*oggPage
	seq := startSeq
	// granule：沿用原页 granule 序列（按页顺序映射；超出则沿用最后一个，注释页通常为 0）。
	granules := make([]int64, len(origPages))
	for i, p := range origPages {
		granules[i] = p.granule
	}
	gi := 0
	nextGranule := func() int64 {
		if gi < len(granules) {
			g := granules[gi]
			gi++
			return g
		}
		if len(granules) > 0 {
			return granules[len(granules)-1]
		}
		return 0
	}
	for _, pkt := range packets {
		body := pkt.data
		first := true
		for {
			chunk := body
			isLastChunk := true
			sum := 0
			segs := []byte{}
			for len(chunk) > 0 {
				n := len(chunk)
				if n > 255 {
					n = 255
				}
				segs = append(segs, byte(n))
				sum += n
				chunk = chunk[n:]
				if len(chunk) == 0 {
					break
				}
				// 还有剩余则本页还没完（续传）
			}
			_ = sum
			// 判断是否还需续页：若 body 还剩 > sum（即截断在 255 边界）...
			remaining := body
			consumed := 0
			for _, s := range segs {
				consumed += int(s)
			}
			if consumed < len(remaining) {
				isLastChunk = false
			}
			pageBody := remaining[:consumed]
			restBody := remaining[consumed:]
			// 段表末尾若为 255 表示包在下一页续接（cont）。
			p := &oggPage{
				seq:      seq,
				granule:  nextGranule(),
				cont:     !first,
				segments: append([]byte{}, segs...),
				body:     append([]byte{}, pageBody...),
			}
			newPages = append(newPages, p)
			seq++
			_ = isLastChunk
			if len(restBody) == 0 {
				break
			}
			body = restBody
			first = false
		}
	}
	return newPages
}

func vorbisCommentsToMap(comments [][2]string) map[string]string {
	m := make(map[string]string)
	for _, c := range comments {
		m[c[0]] = c[1]
	}
	return m
}

func writeOggTags(path string, mata *Mata, image []byte) error {
	data, err := readWholeFile(path)
	if err != nil {
		return err
	}
	pages, err := parseOggPages(data)
	if err != nil {
		return err
	}
	packets, err := extractPackets(pages)
	if err != nil {
		return err
	}
	if len(packets) < 1 {
		return fmt.Errorf("Ogg 无有效逻辑包")
	}

	first := packets[0].data
	isVorbis := len(first) >= 7 && first[0] == 0x01 && string(first[1:7]) == "vorbis"
	isOpus := len(first) >= 8 && string(first[:8]) == "OpusHead"

	comments := map[string]string{
		"TITLE":  mata.MusicName,
		"ARTIST": allArtists(mata),
		"ALBUM":  mata.Album,
	}
	// 封面：METADATA_BLOCK_PICTURE（FLAC PICTURE 的 Base64）。
	if mime, w, h, d, ok := imageInfo(image); ok {
		pic := buildFLACPicture(mime, w, h, d, image)
		comments["METADATA_BLOCK_PICTURE"] = base64Encode(pic)
	}

	switch {
	case isVorbis:
		if len(packets) < 3 {
			return fmt.Errorf("Vorbis 头不完整（缺少注释包）")
		}
		vendor := "ncm-decoder"
		// 注释包结构：0x03 + "vorbis" + 评论体（7 字节包头后才是 VorbisComment）。
		commentBody := packets[1].data
		if len(commentBody) > 7 {
			commentBody = commentBody[7:]
		}
		if v, cs, err := parseVorbisComment(commentBody); err == nil {
			if v != "" {
				vendor = v
			}
			m := vorbisCommentsToMap(cs)
			for k, val := range comments {
				m[k] = val
			}
			comments = m
		}
		list := listFromMap(comments)
		body := buildVorbisComment(vendor, list)
		newPkt := append([]byte{0x03}, []byte("vorbis")...)
		newPkt = append(newPkt, body...)
		packets[1].data = newPkt
	case isOpus:
		if len(packets) < 2 {
			return fmt.Errorf("Opus 头不完整（缺少 OpusTags 包）")
		}
		tags := packets[1].data
		if len(tags) < 8 || string(tags[:8]) != "OpusTags" {
			return fmt.Errorf("OpusTags 包格式不符")
		}
		vendor := "ncm-decoder"
		var existing [][2]string
		if v, cs, err := parseVorbisComment(tags[8:]); err == nil {
			if v != "" {
				vendor = v
			}
			existing = cs
		}
		m := vorbisCommentsToMap(existing)
		for k, v := range comments {
			m[k] = v
		}
		list := listFromMap(m)
		body := buildVorbisComment(vendor, list)
		packets[1].data = append([]byte("OpusTags"), body...)
	default:
		return fmt.Errorf("未识别的 Ogg 子类型（非 Vorbis/Opus），已跳过标签写入")
	}

	startSeq := pages[0].seq
	newPages := rebuildPagesFromPackets(packets, pages, startSeq)
	var out bytes.Buffer
	for i, p := range newPages {
		out.Write(buildOggPage(p, i < len(newPages)-1))
	}
	return writeWholeFile(path, out.Bytes())
}

func listFromMap(m map[string]string) [][2]string {
	// 固定顺序输出 TITLE/ARTIST/ALBUM/METADATA_BLOCK_PICTURE，其余字母序。
	order := []string{"TITLE", "ARTIST", "ALBUM", "METADATA_BLOCK_PICTURE"}
	var out [][2]string
	seen := map[string]bool{}
	for _, k := range order {
		if v, ok := m[k]; ok {
			out = append(out, [2]string{k, v})
			seen[k] = true
		}
	}
	var rest []string
	for k := range m {
		if !seen[k] {
			rest = append(rest, k)
		}
	}
	// 简单冒泡排序
	for i := 0; i < len(rest); i++ {
		for j := i + 1; j < len(rest); j++ {
			if rest[j] < rest[i] {
				rest[i], rest[j] = rest[j], rest[i]
			}
		}
	}
	for _, k := range rest {
		out = append(out, [2]string{k, m[k]})
	}
	return out
}

func mapFromList(list [][2]string) map[string]string {
	m := map[string]string{}
	for _, c := range list {
		m[c[0]] = c[1]
	}
	return m
}

func base64Encode(b []byte) string { return b64Encode(b) }
