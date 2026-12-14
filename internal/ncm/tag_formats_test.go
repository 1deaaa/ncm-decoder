package ncm

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// ---------- 造样例 ----------

func sampleMata(format string) *Mata {
	return &Mata{
		MusicName: "测试歌曲",
		Artist:    [][]string{{"测试歌手", "123"}},
		Album:     "测试专辑",
		Format:    format,
	}
}

func buildSampleWAV(t *testing.T) []byte {
	t.Helper()
	// fmt 块（PCM 44100/stereo/16bit）+ data
	var pcm bytes.Buffer
	for i := 0; i < 100; i++ {
		pcm.WriteByte(byte(i))
	}
	var b bytes.Buffer
	bodyStart := b.Len()
	b.WriteString("RIFF")
	b.Write([]byte{0, 0, 0, 0}) // 占位
	b.WriteString("WAVE")
	writeChunk := func(id string, payload []byte) {
		b.WriteString(id)
		var sz [4]byte
		binary.LittleEndian.PutUint32(sz[:], uint32(len(payload)))
		b.Write(sz[:])
		b.Write(payload)
		if len(payload)%2 == 1 {
			b.WriteByte(0)
		}
	}
	fmtPayload := make([]byte, 16)
	binary.LittleEndian.PutUint16(fmtPayload[0:], 1)
	binary.LittleEndian.PutUint16(fmtPayload[2:], 2)
	binary.LittleEndian.PutUint32(fmtPayload[4:], 44100)
	binary.LittleEndian.PutUint32(fmtPayload[8:], 44100*2*2)
	binary.LittleEndian.PutUint16(fmtPayload[12:], 4)
	binary.LittleEndian.PutUint16(fmtPayload[14:], 16)
	writeChunk("fmt ", fmtPayload)
	writeChunk("data", pcm.Bytes())
	bb := b.Bytes()
	binary.LittleEndian.PutUint32(bb[4:], uint32(len(bb)-8))
	_ = bodyStart
	return bb
}

func buildSampleM4A(t *testing.T) []byte {
	t.Helper()
	// ftyp + mdat(占位) + moov(mvhd 最小)；无 udta/meta，测试新建路径。
	var b bytes.Buffer
	putBox := func(typ string, payload []byte) {
		var sz [4]byte
		binary.BigEndian.PutUint32(sz[:], uint32(8+len(payload)))
		b.Write(sz[:])
		b.WriteString(typ)
		b.Write(payload)
	}
	putBox("ftyp", append([]byte("isom"), 0, 0, 0, 0, 'i', 's', 'o', 'm', 'i', 's', 'o', '2'))
	putBox("mdat", []byte{1, 2, 3, 4})
	var moov bytes.Buffer
	moid := func(inner []byte) []byte {
		var s [4]byte
		binary.BigEndian.PutUint32(s[:], uint32(8+len(inner)))
		var o bytes.Buffer
		o.Write(s[:])
		o.WriteString("mvhd")
		o.Write(inner)
		return o.Bytes()
	}
	moov.Write(moid(make([]byte, 100)))
	putBox("moov", moov.Bytes())
	return b.Bytes()
}

func buildSampleOggVorbis(t *testing.T) []byte {
	t.Helper()
	// 三包：id header / comment header / 第一个音频包
	idPkt := append([]byte{0x01}, []byte("vorbis")...)
	idPkt = append(idPkt, make([]byte, 23)...) // 补到 30 字节典型长度
	comment := buildVorbisComment("test-vendor", [][2]string{{"OLD", "x"}})
	comPkt := append(append([]byte{0x03}, []byte("vorbis")...), comment...)
	audioPkt := append([]byte{0x00}, bytes.Repeat([]byte{0x55}, 50)...)

	pages := []*oggPage{
		{seq: 0, granule: 0, segments: segmentBody(idPkt), body: idPkt},
		{seq: 1, granule: 0, segments: segmentBody(comPkt), body: comPkt},
		{seq: 2, granule: 44100, segments: segmentBody(audioPkt), body: audioPkt},
	}
	var out bytes.Buffer
	for i, p := range pages {
		out.Write(buildOggPage(p, i < len(pages)-1))
	}
	return out.Bytes()
}

func buildSampleOggOpus(t *testing.T) []byte {
	t.Helper()
	head := append([]byte("OpusHead"), 1, 2, 0, 0, 0, 0, 0, 0, 0, 0, 0) // 19 字节
	tagsBody := buildVorbisComment("opus-vendor", [][2]string{{"OLD", "y"}})
	tags := append([]byte("OpusTags"), tagsBody...)
	audioPkt := append([]byte{0xAA}, bytes.Repeat([]byte{0x66}, 40)...)
	pages := []*oggPage{
		{seq: 0, granule: 0, segments: segmentBody(head), body: head},
		{seq: 1, granule: 0, segments: segmentBody(tags), body: tags},
		{seq: 2, granule: 960, segments: segmentBody(audioPkt), body: audioPkt},
	}
	var out bytes.Buffer
	for i, p := range pages {
		out.Write(buildOggPage(p, i < len(pages)-1))
	}
	return out.Bytes()
}

func buildSampleAIFF(t *testing.T) []byte {
	t.Helper()
	var body bytes.Buffer
	body.WriteString("AIFF")
	putChunk := func(id string, payload []byte) {
		body.WriteString(id)
		var sz [4]byte
		binary.BigEndian.PutUint32(sz[:], uint32(len(payload)))
		body.Write(sz[:])
		body.Write(payload)
		if len(payload)%2 == 1 {
			body.WriteByte(0)
		}
	}
	comm := make([]byte, 18)
	binary.BigEndian.PutUint16(comm[0:], 2)
	binary.BigEndian.PutUint32(comm[2:], 100)
	binary.BigEndian.PutUint16(comm[6:], 16)
	// 10 字节 80 位浮点采样率（44100 约等于）——占位即可，标签逻辑不校验。
	for i := 8; i < 18; i++ {
		comm[i] = 0x40
	}
	putChunk("COMM", comm)
	putChunk("SSND", []byte{0, 0, 0, 0, 0, 0, 0, 0, 1, 2, 3, 4})
	var out bytes.Buffer
	out.WriteString("FORM")
	var tot [4]byte
	binary.BigEndian.PutUint32(tot[:], uint32(body.Len()))
	out.Write(tot[:])
	out.Write(body.Bytes())
	return out.Bytes()
}

// ---------- 往返测试 ----------

func TestWAVTags(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "t.wav")
	if err := os.WriteFile(p, buildSampleWAV(t), 0o644); err != nil {
		t.Fatal(err)
	}
	mata := sampleMata(".wav")
	if err := writeWAVTags(p, mata, makeTestPNG(t)); err != nil {
		t.Fatalf("WAV 写标签失败: %v", err)
	}
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	s := string(data)
	for _, want := range []string{"INAM", "IART", "IPRD", "测试歌曲", "测试歌手", "测试专辑", "ID3 "} {
		if !strings.Contains(s, want) {
			t.Fatalf("WAV 输出缺少 %q\n文件头=%x", want, data[:min(64, len(data))])
		}
	}
	// data 子块负载与原始一致
	rt, chunks, err := parseRIFF(data)
	if err != nil || rt != "WAVE" {
		t.Fatalf("重解析 WAV 失败 rt=%q err=%v", rt, err)
	}
	foundData := false
	for _, c := range chunks {
		if c.id == "data" {
			foundData = true
			if len(c.data) != 100 {
				t.Fatalf("data 长度变了: %d", len(c.data))
			}
		}
	}
	if !foundData {
		t.Fatal("WAV 输出缺少 data 块")
	}
}

func TestM4ATags(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "t.m4a")
	if err := os.WriteFile(p, buildSampleM4A(t), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := writeM4ATags(p, sampleMata(".m4a"), makeTestPNG(t)); err != nil {
		t.Fatalf("M4A 写标签失败: %v", err)
	}
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	// 解析回来确认 atoms 齐全
	top, err := parseMP4Boxes(data)
	if err != nil {
		t.Fatalf("重解析 M4A 失败: %v", err)
	}
	moov := findBox(top, "moov")
	if moov == nil {
		t.Fatal("缺少 moov")
	}
	moovKids, _ := moov.childrenBoxes()
	udta := findBox(moovKids, "udta")
	if udta == nil {
		t.Fatalf("缺少 udta，moov 子盒=%v", boxTypes(moovKids))
	}
	udtaKids, _ := udta.childrenBoxes()
	meta := findBox(udtaKids, "meta")
	if meta == nil {
		t.Fatalf("缺少 meta，udta 子盒=%v", boxTypes(udtaKids))
	}
	metaKids, _ := meta.childrenBoxes()
	ilst := findBox(metaKids, "ilst")
	if ilst == nil {
		t.Fatalf("缺少 ilst，meta 子盒=%v", boxTypes(metaKids))
	}
	ilstKids, _ := ilst.childrenBoxes()
	for _, want := range []string{"\xa9nam", "\xa9ART", "\xa9alb", "covr"} {
		if findBox(ilstKids, want) == nil {
			t.Fatalf("ilst 缺少 %q，实际=%v", want, boxTypes(ilstKids))
		}
	}
	// data 子盒在 ©nam 等 atom 的负载里（ilst 直接子盒只有 ©nam/©ART/©alb/covr），逐个校验。
	for _, atom := range []string{"\xa9nam", "\xa9ART", "\xa9alb", "covr"} {
		payload := findBox(ilstKids, atom).data
		if !bytes.Contains(payload, []byte("data")) {
			t.Fatalf("%q 负载缺少 data 子盒", atom)
		}
	}
	// 文本内容检查
	txt := string(data)
	for _, want := range []string{"测试歌曲", "测试歌手", "测试专辑"} {
		if !strings.Contains(txt, want) {
			t.Fatalf("M4A 输出缺少文本 %q", want)
		}
	}
}

func boxTypes(boxes []*mp4Box) []string {
	var out []string
	for _, b := range boxes {
		out = append(out, b.typ)
	}
	return out
}

func TestOggVorbisTags(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "t.ogg")
	if err := os.WriteFile(p, buildSampleOggVorbis(t), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := writeOggTags(p, sampleMata(".ogg"), makeTestPNG(t)); err != nil {
		t.Fatalf("Ogg Vorbis 写标签失败: %v", err)
	}
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	pages, err := parseOggPages(data)
	if err != nil {
		t.Fatalf("重解析 Ogg 失败: %v", err)
	}
	packets, _ := extractPackets(pages)
	if len(packets) < 3 {
		t.Fatalf("逻辑包数量异常: %d", len(packets))
	}
	_, comments, err := parseVorbisComment(packets[1].data[7:])
	if err != nil {
		t.Fatalf("解析注释包失败: %v", err)
	}
	m := vorbisCommentsToMap(comments)
	if m["TITLE"] != "测试歌曲" || m["ARTIST"] != "测试歌手" || m["ALBUM"] != "测试专辑" {
		t.Fatalf("注释不正确: %+v", m)
	}
	if _, ok := m["METADATA_BLOCK_PICTURE"]; !ok {
		t.Fatal("缺少封面 METADATA_BLOCK_PICTURE")
	}
	if m["OLD"] != "x" {
		t.Fatal("旧注释键应保留 OLD=x")
	}
}

func TestOggOpusTags(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "t.opus")
	if err := os.WriteFile(p, buildSampleOggOpus(t), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := writeOggTags(p, sampleMata(".opus"), makeTestPNG(t)); err != nil {
		t.Fatalf("Ogg Opus 写标签失败: %v", err)
	}
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	pages, err := parseOggPages(data)
	if err != nil {
		t.Fatalf("重解析 Opus 失败: %v", err)
	}
	packets, _ := extractPackets(pages)
	if len(packets) < 2 {
		t.Fatalf("Opus 包数量异常: %d", len(packets))
	}
	_, comments, err := parseVorbisComment(packets[1].data[8:])
	if err != nil {
		t.Fatalf("解析 OpusTags 失败: %v", err)
	}
	m := vorbisCommentsToMap(comments)
	if m["TITLE"] != "测试歌曲" || m["ARTIST"] != "测试歌手" || m["ALBUM"] != "测试专辑" {
		t.Fatalf("OpusTags 不正确: %+v", m)
	}
	if _, ok := m["METADATA_BLOCK_PICTURE"]; !ok {
		t.Fatal("Opus 缺少封面字段")
	}
}

func TestAIFFTags(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "t.aiff")
	if err := os.WriteFile(p, buildSampleAIFF(t), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := writeAIFFTags(p, sampleMata(".aiff"), makeTestPNG(t)); err != nil {
		t.Fatalf("AIFF 写标签失败: %v", err)
	}
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	s := string(data)
	for _, want := range []string{"NAME", "AUTH", "ID3 ", "测试歌曲", "测试歌手"} {
		if !strings.Contains(s, want) {
			t.Fatalf("AIFF 输出缺少 %q", want)
		}
	}
	if !strings.Contains(s, "COMM") || !strings.Contains(s, "SSND") {
		t.Fatal("AIFF 输出缺少 COMM/SSND 原块")
	}
}

func TestSniffAndDispatch(t *testing.T) {
	if sniffTagFormat([]byte("fLaC....")) != TagFLAC {
		t.Fatal("嗅探 FLAC 失败")
	}
	if sniffTagFormat([]byte("RIFFxxxxWAVE")) != TagWAV {
		t.Fatal("嗅探 WAV 失败")
	}
	if sniffTagFormat([]byte("FORMxxxxAIFF")) != TagAIFF {
		t.Fatal("嗅探 AIFF 失败")
	}
	if sniffTagFormat([]byte("\x00\x00\x00\x18ftypisom")) != TagM4A {
		t.Fatal("嗅探 M4A 失败")
	}
	if sniffTagFormat([]byte("OggS....")) != TagOgg {
		t.Fatal("嗅探 Ogg 失败")
	}
	if sniffTagFormat([]byte("ID3\x04\x00")) != TagMP3 {
		t.Fatal("嗅探 MP3 失败")
	}
	if tagFormatForMata("opus", TagNone) != TagOgg {
		t.Fatal("opus 应映射 Ogg")
	}
	if tagFormatForMata("unknown-xyz", TagFLAC) != TagFLAC {
		t.Fatal("未知 format 应走嗅探兜底")
	}
}
