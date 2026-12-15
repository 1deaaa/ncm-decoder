package main

import (
	"bytes"
	"crypto/aes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/1deaaa/ncm-decoder/internal/ncm"
)

func TestAppConfigRoundTripAndPreservePrevProgID(t *testing.T) {
	cfgRoot := t.TempDir()
	t.Setenv("APPDATA", cfgRoot)
	t.Setenv("XDG_CONFIG_HOME", cfgRoot)

	initial := appConfig{
		OutputDir:         `D:\Music\Decoded`,
		SubFolder:         true,
		PreviousNCMProgID: "cloudmusic.ncm",
	}
	if err := saveAppConfig(initial); err != nil {
		t.Fatalf("saveAppConfig 失败: %v", err)
	}

	got := loadAppConfig()
	if got != initial {
		t.Fatalf("loadAppConfig 不匹配: got=%+v want=%+v", got, initial)
	}

	if err := updateOutputConfig(`  D:\Music\NewDir  `, false); err != nil {
		t.Fatalf("updateOutputConfig 失败: %v", err)
	}
	updated := loadAppConfig()
	if updated.OutputDir != `D:\Music\NewDir` || updated.SubFolder {
		t.Fatalf("更新输出配置失败: %+v", updated)
	}
	if updated.PreviousNCMProgID != "cloudmusic.ncm" {
		t.Fatalf("updateOutputConfig 不应覆盖 PreviousNCMProgID: %+v", updated)
	}
}

func TestRunOpenSilentToSourceDir(t *testing.T) {
	cfgRoot := t.TempDir()
	t.Setenv("APPDATA", cfgRoot)
	t.Setenv("XDG_CONFIG_HOME", cfgRoot)

	// 即使界面配置中保存了自定义输出目录或子目录选项，双击打开（--open）也应直接输出到音乐文件所在目录。
	otherDir := filepath.Join(t.TempDir(), "other-out")
	if err := updateOutputConfig(otherDir, true); err != nil {
		t.Fatalf("保存输出配置失败: %v", err)
	}

	srcDir1 := filepath.Join(t.TempDir(), "dir1")
	srcDir2 := filepath.Join(t.TempDir(), "dir2")
	if err := os.MkdirAll(srcDir1, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(srcDir2, 0o755); err != nil {
		t.Fatal(err)
	}
	src1 := filepath.Join(srcDir1, "track1.ncm")
	src2 := filepath.Join(srcDir2, "track2.ncm")
	if err := os.WriteFile(src1, buildTestNCM(t, "Track 1", ".mp3"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(src2, buildTestNCM(t, "Track 2", ".mp3"), 0o644); err != nil {
		t.Fatal(err)
	}

	runOpen([]string{src1, src2})

	for _, outFile := range []string{
		filepath.Join(srcDir1, "track1.mp3"),
		filepath.Join(srcDir2, "track2.mp3"),
	} {
		info, err := os.Stat(outFile)
		if err != nil {
			t.Fatalf("音乐文件所在目录缺少输出文件 %s: %v", outFile, err)
		}
		if info.Size() == 0 {
			t.Fatalf("输出文件为空: %s", outFile)
		}
	}

	if _, err := os.Stat(otherDir); !os.IsNotExist(err) {
		t.Fatalf("双击打开不应输出到其他目录 %s", otherDir)
	}
}

func TestSameWindowsPath(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("仅 Windows 测试路径规范化比较")
	}
	if !sameWindowsPath(`C:\Tools\NCM-Decoder.exe`, `c:\tools\.\ncm-decoder.exe`) {
		t.Fatal("大小写与冗余路径分隔符应判定为同一可执行文件")
	}
	if sameWindowsPath(`C:\Tools\a.exe`, `C:\Tools\b.exe`) {
		t.Fatal("不同文件名不应判定为同一路径")
	}
}

func buildTestNCM(t *testing.T, title, format string) []byte {
	t.Helper()
	rc4Key := []byte("0123456789abcdef0123456789abcdef")
	corePlain := append([]byte("neteasecloudmusic"), rc4Key...)
	encKey := encryptTestAESECB(corePlain, ncm.CORE_KEY)
	for i := range encKey {
		encKey[i] ^= 0x64
	}

	mata := ncm.Mata{
		MusicName: title,
		Artist:    [][]string{{"测试歌手", "1"}},
		Album:     "测试专辑",
		Format:    format,
	}
	mataJSON, err := json.Marshal(mata)
	if err != nil {
		t.Fatal(err)
	}
	encMetaPlain := encryptTestAESECB(append([]byte("music:"), mataJSON...), ncm.MATA_KEY)
	b64 := base64.StdEncoding.EncodeToString(encMetaPlain)
	encMeta := append([]byte("163 key(Don't modify):"), []byte(b64)...)
	for i := range encMeta {
		encMeta[i] ^= 0x63
	}

	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{R: 0xD4, G: 0x35, B: 0x2B, A: 0xFF})
	var imgBuf bytes.Buffer
	if err := png.Encode(&imgBuf, img); err != nil {
		t.Fatal(err)
	}

	audio := make([]byte, 256)
	copy(audio, []byte("ID3\x03\x00\x00\x00\x00\x00\x00"))
	encAudio := encryptTestRC4(rc4Key, audio)

	var buf bytes.Buffer
	buf.WriteString("CTENFDAM\x00\x00")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(len(encKey)))
	buf.Write(encKey)
	_ = binary.Write(&buf, binary.LittleEndian, uint32(len(encMeta)))
	buf.Write(encMeta)
	buf.Write(make([]byte, 9))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(imgBuf.Len()))
	buf.Write(imgBuf.Bytes())
	buf.Write(encAudio)
	return buf.Bytes()
}

func encryptTestAESECB(data, key []byte) []byte {
	block, err := aes.NewCipher(key)
	if err != nil {
		panic(err)
	}
	pad := aes.BlockSize - len(data)%aes.BlockSize
	padded := append([]byte{}, data...)
	for i := 0; i < pad; i++ {
		padded = append(padded, byte(pad))
	}
	out := make([]byte, len(padded))
	for i := 0; i < len(padded); i += aes.BlockSize {
		block.Encrypt(out[i:i+aes.BlockSize], padded[i:i+aes.BlockSize])
	}
	return out
}

func encryptTestRC4(key, plain []byte) []byte {
	var box [256]byte
	for i := 0; i < 256; i++ {
		box[i] = byte(i)
	}
	var j byte
	for i := 0; i < 256; i++ {
		j = j + box[i] + key[i%len(key)]
		box[i], box[j] = box[j], box[i]
	}
	out := append([]byte{}, plain...)
	for k := range out {
		i := byte((k + 1) & 0xff)
		jj := byte((int(box[i]) + int(i)) & 0xff)
		out[k] ^= box[(int(box[i])+int(box[jj]))&0xff]
	}
	return out
}
