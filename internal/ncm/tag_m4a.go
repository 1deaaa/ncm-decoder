package ncm

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"strings"
)

// M4A/AAC（MP4 容器）标签：定位 moov > udta > meta(ilst) 并写入
// ©nam（标题）/©ART（歌手）/©alb（专辑）/covr（封面，data 子盒含 JPEG/PNG 标记）。
// 若 meta/ilst 不存在则新建：meta 须满足 QuickTime 规范（前面 4 字节为 0）。

type mp4Box struct {
	typ      string
	data     []byte // 叶子盒负载（不含头）
	children []*mp4Box
	rawHead  [8]byte // 原始 8 字节头（size+type），大盒（size=1）走扩展头时不可靠，统一重建
	large    bool
}

func readU32BE(b []byte) uint32 {
	if len(b) < 4 {
		return 0
	}
	return binary.BigEndian.Uint32(b)
}

// parseMP4Boxes 解析一层盒（data 为父盒负载）。顶层从文件开头解析。
func parseMP4Boxes(data []byte) ([]*mp4Box, error) {
	var boxes []*mp4Box
	rest := data
	for len(rest) >= 8 {
		size := int(readU32BE(rest[0:4]))
		typ := string(rest[4:8])
		header := 8
		if size == 1 {
			// 64 位 largesize
			if len(rest) < 16 {
				return nil, fmt.Errorf("MP4 大盒头不完整: %s", typ)
			}
			size64 := readU64BE(rest[8:16])
			if size64 > uint64(len(rest)) {
				return nil, fmt.Errorf("MP4 盒 %s 长度异常", typ)
			}
			size = int(size64)
			header = 16
		} else if size == 0 {
			// 盒延伸至文件尾（仅顶层 mdat 常见）
			size = len(rest)
		}
		if size < header || size > len(rest) {
			return nil, fmt.Errorf("MP4 盒 %s 长度异常 size=%d rest=%d", typ, size, len(rest))
		}
		payload := append([]byte{}, rest[header:size]...)
		b := &mp4Box{typ: typ, data: payload}
		copy(b.rawHead[:], rest[:8])
		boxes = append(boxes, b)
		rest = rest[size:]
	}
	if len(rest) > 0 {
		// 残余不足一个盒头：视为损坏（但不阻断非 moov 文件的标签写入时由调用方决定）
		return nil, fmt.Errorf("MP4 盒解析残余 %d 字节", len(rest))
	}
	return boxes, nil
}

func readU64BE(b []byte) uint64 {
	if len(b) < 8 {
		return 0
	}
	return binary.BigEndian.Uint64(b)
}

func (b *mp4Box) isContainer() bool {
	switch b.typ {
	case "moov", "trak", "mdia", "minf", "stbl", "udta", "meta", "ilst":
		return true
	}
	return false
}

// childrenBoxes 返回子盒列表（容器盒解析负载，叶子盒返回 nil）。
func (b *mp4Box) childrenBoxes() ([]*mp4Box, error) {
	if !b.isContainer() {
		return nil, nil
	}
	payload := b.data
	if b.typ == "meta" {
		// meta 前 4 字节为版本/标志（通常为 0），子盒从偏移 4 开始。
		if len(payload) < 4 {
			return nil, nil
		}
		payload = payload[4:]
	}
	return parseMP4Boxes(payload)
}

// rebuild 按新负载重建盒头（普通 32 位大小）。
func buildMP4Box(typ string, payload []byte) []byte {
	var buf bytes.Buffer
	size := 8 + len(payload)
	var sz [4]byte
	binary.BigEndian.PutUint32(sz[:], uint32(size))
	buf.Write(sz[:])
	buf.WriteString(typ)
	buf.Write(payload)
	return buf.Bytes()
}

// buildBoxTree 把盒子树序列化为字节（容器盒递归，其余用原始负载）。
func buildBoxTree(b *mp4Box) []byte {
	if b.isContainer() {
		kids, _ := b.childrenBoxes()
		var inner bytes.Buffer
		if b.typ == "meta" {
			inner.Write([]byte{0, 0, 0, 0})
		}
		for _, k := range kids {
			inner.Write(buildBoxTree(k))
		}
		return buildMP4Box(b.typ, inner.Bytes())
	}
	return buildMP4Box(b.typ, b.data)
}

func findBox(boxes []*mp4Box, typ string) *mp4Box {
	for _, b := range boxes {
		if b.typ == typ {
			return b
		}
	}
	return nil
}

// childOrNew 在父盒的负载字节中定位子盒并返回（不写回，调用方需通过重组装写回）。
// 本实现改用“整树重组装”：在 moov 子树上操作，再把新 moov 拼回顶层。
func writeM4ATags(path string, mata *Mata, image []byte) error {
	data, err := readWholeFile(path)
	if err != nil {
		return err
	}
	top, err := parseMP4Boxes(data)
	if err != nil {
		return err
	}
	moov := findBox(top, "moov")
	if moov == nil {
		return fmt.Errorf("M4A 缺少 moov 盒，无法写入标签")
	}

	// ---- 在 moov 子树中定位 udta > meta，并重建 ilst ----
	moovKids, err := moov.childrenBoxes()
	if err != nil {
		return fmt.Errorf("解析 moov 失败: %w", err)
	}
	udta := findBox(moovKids, "udta")
	if udta == nil {
		udta = &mp4Box{typ: "udta", data: buildMP4MetaBox(mata, image)}
		// 直接把新建的 udta 追加到 moov 负载（moov 为容器，走重排装）。
		moov.data = appendChildrenPayload(moov, moovKids, udta)
	} else {
		udtaKids, err := udta.childrenBoxes()
		if err != nil {
			return fmt.Errorf("解析 udta 失败: %w", err)
		}
		meta := findBox(udtaKids, "meta")
		if meta == nil {
			meta = &mp4Box{typ: "meta", data: buildMetaPayload(mata, image)}
			udta.data = appendChildrenPayload(udta, udtaKids, meta)
		} else {
			metaKids, err := meta.childrenBoxes()
			if err != nil {
				return fmt.Errorf("解析 meta 失败: %w", err)
			}
			ilst := findBox(metaKids, "ilst")
			if ilst == nil {
				ilst = &mp4Box{typ: "ilst", data: buildIlstPayload(mata, image)}
				meta.data = rebuildMetaPayload(meta, metaKids, ilst)
			} else {
				ilst.data = buildIlstPayload(mata, image)
				meta.data = rebuildMetaPayload(meta, metaKids, nil)
			}
			udta.data = rebuildContainerPayload(udta, udtaKids)
		}
		moov.data = rebuildContainerPayload(moov, moovKids)
	}

	// ---- 顶层重组装 ----
	var out bytes.Buffer
	for _, b := range top {
		out.Write(buildBoxTree(b))
	}
	return writeWholeFile(path, out.Bytes())
}

// appendChildrenPayload 在父盒现有子盒之后追加一个新子盒，返回新负载。
func appendChildrenPayload(parent *mp4Box, kids []*mp4Box, extra *mp4Box) []byte {
	var buf bytes.Buffer
	if parent.typ == "meta" {
		buf.Write([]byte{0, 0, 0, 0})
	}
	for _, k := range kids {
		buf.Write(buildBoxTree(k))
	}
	buf.Write(buildBoxTree(extra))
	return buf.Bytes()
}

func rebuildContainerPayload(parent *mp4Box, kids []*mp4Box) []byte {
	var buf bytes.Buffer
	if parent.typ == "meta" {
		buf.Write([]byte{0, 0, 0, 0})
	}
	for _, k := range kids {
		buf.Write(buildBoxTree(k))
	}
	return buf.Bytes()
}

func rebuildMetaPayload(meta *mp4Box, kids []*mp4Box, newIlst *mp4Box) []byte {
	var buf bytes.Buffer
	buf.Write([]byte{0, 0, 0, 0})
	for _, k := range kids {
		buf.Write(buildBoxTree(k))
	}
	if newIlst != nil {
		buf.Write(buildBoxTree(newIlst))
	}
	return buf.Bytes()
}

func buildMP4MetaBox(mata *Mata, image []byte) []byte {
	// 返回 udta 的负载：负载里放一个 meta 盒。
	meta := &mp4Box{typ: "meta", data: buildMetaPayload(mata, image)}
	return buildBoxTree(meta)
}

func buildMetaPayload(mata *Mata, image []byte) []byte {
	var buf bytes.Buffer
	buf.Write([]byte{0, 0, 0, 0})
	buf.Write(buildMP4Box("ilst", buildIlstPayload(mata, image)))
	return buf.Bytes()
}

// buildIlstPayload 构建 ilst 负载：©nam / ©ART / ©alb / covr。
func buildIlstPayload(mata *Mata, image []byte) []byte {
	var buf bytes.Buffer
	putText := func(atom, val string) {
		if strings.TrimSpace(val) == "" {
			return
		}
		var inner bytes.Buffer
		inner.Write(buildDataAtom([]byte(val), 1)) // type 1 = UTF-8
		buf.Write(buildMP4Box(atom, inner.Bytes()))
	}
	putText("\xa9nam", mata.MusicName)
	if a := allArtists(mata); a != "" {
		putText("\xa9ART", a)
	}
	putText("\xa9alb", mata.Album)
	if mime, _, _, _, ok := imageInfo(image); ok {
		flag := uint32(13) // JPEG
		if mime == "image/png" {
			flag = 14
		}
		var inner bytes.Buffer
		inner.Write(buildDataAtom(image, flag))
		buf.Write(buildMP4Box("covr", inner.Bytes()))
	}
	return buf.Bytes()
}

// buildDataAtom 构建完整 data 子盒：size+type + typeFlags(4B) + reserved(4B) + 数据。
func buildDataAtom(data []byte, typeFlag uint32) []byte {
	var inner bytes.Buffer
	var t [4]byte
	binary.BigEndian.PutUint32(t[:], typeFlag)
	inner.Write(t[:])
	inner.Write([]byte{0, 0, 0, 0})
	inner.Write(data)
	return buildMP4Box("data", inner.Bytes())
}
