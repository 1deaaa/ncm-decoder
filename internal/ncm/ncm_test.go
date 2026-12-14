package ncm

import (
	"bytes"
	"crypto/aes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"math/rand"
	"os"
	"path/filepath"
	"testing"
)

// padPKCS7 按 PKCS7 填充（AES 块大小 16）。
func padPKCS7(data []byte) []byte {
	pad := aes.BlockSize - len(data)%aes.BlockSize
	out := append([]byte{}, data...)
	for i := 0; i < pad; i++ {
		out = append(out, byte(pad))
	}
	return out
}

func encryptAES128ECB(data, key []byte) []byte {
	block, err := aes.NewCipher(key)
	if err != nil {
		panic(err)
	}
	padded := padPKCS7(data)
	out := make([]byte, len(padded))
	// 标准库无 ECB 封装，按 16 字节块手动加密（目标与源不重叠）。
	for i := 0; i < len(padded); i += aes.BlockSize {
		block.Encrypt(out[i:i+aes.BlockSize], padded[i:i+aes.BlockSize])
	}
	return out
}

// makeTestPNG 生成一张可被标准库解码的测试封面 PNG（8x8 纯色）。
func makeTestPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			img.Set(x, y, color.RGBA{R: 0xD4, G: 0x35, B: 0x2B, A: 0xFF})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("编码测试 PNG 失败: %v", err)
	}
	return buf.Bytes()
}

// buildNCM 按 Java 版 Converter 的顺序与常量构造一个最小合法 NCM 文件。
// plainAudio 为未加密的原始音频明文；fixture 元数据与封面一并写入。
func buildNCM(t *testing.T, plainAudio []byte) []byte {
	t.Helper()

	rc4Key := []byte("test-rc4-key-0123456789abcdef")
	corePlain := append([]byte("neteasecloudmusic"), rc4Key...)
	encKey := encryptAES128ECB(corePlain, CORE_KEY)
	for i := range encKey {
		encKey[i] ^= 0x64
	}

	mata := Mata{
		MusicName: "测试歌曲",
		Artist:    [][]string{{"测试歌手", "123"}},
		Album:     "测试专辑",
		Format:    ".mp3",
	}
	mataJSON, err := json.Marshal(mata)
	if err != nil {
		t.Fatalf("序列化元数据失败: %v", err)
	}
	metaWithPrefix := append([]byte("music:"), mataJSON...)
	encMetaPlain := encryptAES128ECB(metaWithPrefix, MATA_KEY)
	b64 := base64.StdEncoding.EncodeToString(encMetaPlain)
	encMeta := append([]byte("163 key(Don't modify):"), []byte(b64)...)
	for i := range encMeta {
		encMeta[i] ^= 0x63
	}

	// 图片：生成一张真实可解码的 8x8 PNG（否则标签写入会按 Java 行为跳过封面，
	// 测试中我们希望 APIC/PICTURE 确实写入，故用真实 PNG 编码）。
	image := makeTestPNG(t)

	// 音频：用魔改 RC4 加密明文（cryptAt 从 0 开始即等价于 PRGA）。
	box := newRC4Box(rc4Key)
	encAudio := append([]byte{}, plainAudio...)
	box.cryptAt(encAudio, 0)

	var buf bytes.Buffer
	buf.Write([]byte("CTLENCM...")) // Magic Header 10 字节（内容不校验）
	_ = binary.Write(&buf, binary.LittleEndian, uint32(len(encKey)))
	buf.Write(encKey)
	_ = binary.Write(&buf, binary.LittleEndian, uint32(len(encMeta)))
	buf.Write(encMeta)
	buf.Write([]byte{0, 0, 0, 0}) // CRC32
	buf.Write([]byte{0, 0, 0, 0, 0})
	_ = binary.Write(&buf, binary.LittleEndian, uint32(len(image)))
	buf.Write(image)
	buf.Write(encAudio)
	return buf.Bytes()
}

func TestConvertRoundTrip(t *testing.T) {
	// 构造可辨识的音频明文：含 ID3/FLAC 头 + 随机数据，且长度跨越 0x8000 分块边界。
	audio := make([]byte, 0x8000*2+12345)
	copy(audio, []byte("ID3\x03\x00\x00\x00\x00\x00\x00"))
	rng := rand.New(rand.NewSource(42))
	for i := 10; i < len(audio); i++ {
		audio[i] = byte(rng.Intn(256))
	}

	raw := buildNCM(t, audio)
	dir := t.TempDir()
	srcPath := filepath.Join(dir, "song.ncm")
	if err := os.WriteFile(srcPath, raw, 0o644); err != nil {
		t.Fatalf("写入 fixture 失败: %v", err)
	}

	outDir := ResolveOutputDir(srcPath, "", false)
	if outDir != dir {
		t.Fatalf("同目录策略解析错误: %q != %q", outDir, dir)
	}
	outPath := filepath.Join(outDir, OutputName(srcPath, &Mata{Format: ".mp3"}))
	gotPath, mata, err := Convert(srcPath, outPath)
	if err != nil {
		t.Fatalf("Convert 失败: %v", err)
	}
	if gotPath != outPath {
		t.Fatalf("返回路径不符: %q", gotPath)
	}
	if mata.MusicName != "测试歌曲" || mata.Album != "测试专辑" || mata.Format != ".mp3" {
		t.Fatalf("元数据不符: %+v", mata)
	}
	if len(mata.Artist) != 1 || mata.Artist[0][0] != "测试歌手" {
		t.Fatalf("歌手信息不符: %+v", mata.Artist)
	}
	got, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("读取输出失败: %v", err)
	}
	// Convert 现在会写入 ID3 标签（剥离 fixture 的空 ID3 头后重写），
	// 因此用“剥离 ID3 后音频载荷一致 + 标签存在 + 封面 APIC 存在”共同验证行为。
	if len(got) < 10 || string(got[:3]) != "ID3" {
		t.Fatalf("输出应包含 ID3 标签头，实际前10字节=%x", got[:min(10, len(got))])
	}
	if !bytes.Contains(got, []byte("APIC")) {
		t.Fatal("输出 ID3 应包含 APIC 封面帧")
	}
	payload := got[10+synchsafeInt(got[6:10]):]
	// fixture 的“ID3 头”是空标签（size=0），剥离后应与原音频的纯载荷一致。
	wantPayload := audio[10:]
	if !bytes.Equal(payload, wantPayload) {
		t.Fatalf("音频载荷不一致: got %d bytes, want %d bytes", len(payload), len(wantPayload))
	}
}

func TestConvertCorruptFailsAndCleansUp(t *testing.T) {
	raw := buildNCM(t, []byte("hello audio"))
	// 破坏 RC4 密钥段：偏移 10(Magic)+4(长度)+17(前缀) = 31 起为加密密钥密文。
	// AES 解密后前缀 "neteasecloudmusic" 校验失败 → 必然报错。
	raw[31] ^= 0xff
	dir := t.TempDir()
	srcPath := filepath.Join(dir, "bad.ncm")
	if err := os.WriteFile(srcPath, raw, 0o644); err != nil {
		t.Fatalf("写入坏 fixture 失败: %v", err)
	}
	outPath := filepath.Join(dir, "bad.mp3")
	if _, _, err := Convert(srcPath, outPath); err == nil {
		t.Fatal("期望损坏文件转换失败，但成功了")
	}
	if _, err := os.Stat(outPath); !os.IsNotExist(err) {
		t.Fatalf("失败时应清理输出文件，stat err=%v", err)
	}
}

func TestResolveOutputDir(t *testing.T) {
	src := filepath.Join("music", "a.ncm")
	if got := ResolveOutputDir(src, "", false); got != filepath.Dir(src) {
		t.Fatalf("同目录: %q", got)
	}
	if got := ResolveOutputDir(src, "", true); got != filepath.Join(filepath.Dir(src), "converted") {
		t.Fatalf("子文件夹: %q", got)
	}
	if got := ResolveOutputDir(src, "D:\\out", true); got != "D:\\out" {
		t.Fatalf("手动目录应优先: %q", got)
	}
}

func TestCollectNCMFiles(t *testing.T) {
	dir := t.TempDir()
	sub := filepath.Join(dir, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{
		filepath.Join(dir, "a.ncm"),
		filepath.Join(dir, "b.txt"),
		filepath.Join(sub, "c.NCM"),
	} {
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	files, skipped, err := CollectNCMFiles([]string{dir})
	if err != nil {
		t.Fatalf("CollectNCMFiles 失败: %v", err)
	}
	if len(files) != 2 {
		t.Fatalf("应收集 2 个 ncm，得到 %v", files)
	}
	if len(skipped) != 0 {
		t.Fatalf("目录扫描不应把非 ncm 计入 skipped，得到 %v", skipped)
	}
	// 直接传入非 ncm 文件应进入 skipped。
	f2, s2, err := CollectNCMFiles([]string{filepath.Join(dir, "b.txt")})
	if err != nil || len(f2) != 0 || len(s2) != 1 {
		t.Fatalf("直接文件过滤错误: files=%v skipped=%v err=%v", f2, s2, err)
	}
}
