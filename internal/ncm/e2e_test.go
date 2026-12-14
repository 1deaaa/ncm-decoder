package ncm

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// TestEndToEndViaExePaths 模拟“拖到 exe 上”与 GUI 共用的完整链路：
// 收集文件 → 预读元数据 → 解析输出目录 → 转换 → 校验明文。
func TestEndToEndViaExePaths(t *testing.T) {
	dir := t.TempDir()
	audio := append([]byte("ID3\x03\x00"), bytes.Repeat([]byte{0xAB, 0xCD}, 5000)...)
	raw := buildNCM(t, audio)
	src := filepath.Join(dir, "我的歌曲.ncm")
	if err := os.WriteFile(src, raw, 0o644); err != nil {
		t.Fatal(err)
	}

	files, skipped, err := CollectNCMFiles([]string{src})
	if err != nil || len(files) != 1 || len(skipped) != 0 {
		t.Fatalf("收集错误 files=%v skipped=%v err=%v", files, skipped, err)
	}
	meta, err := PreviewMeta(files[0])
	if err != nil {
		t.Fatalf("PreviewMeta 失败: %v", err)
	}
	if OutputName(files[0], meta) != "我的歌曲.mp3" {
		t.Fatalf("输出名错误: %s", OutputName(files[0], meta))
	}
	// converted 子文件夹模式
	subDir := ResolveOutputDir(files[0], "", true)
	if subDir != filepath.Join(dir, "converted") {
		t.Fatalf("subDir 错误: %s", subDir)
	}
	outPath := filepath.Join(subDir, OutputName(files[0], meta))
	if _, _, err := Convert(files[0], outPath); err != nil {
		t.Fatalf("Convert 失败: %v", err)
	}
	got, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("读取输出失败: %v", err)
	}
	// e2e 的 fixture 明文以 "ID3\x03\x00" 开头（仅 5 字节，并非完整 10 字节头），
	// Convert 的剥离逻辑只认完整头，故该 5 字节会留在载荷里；
	// 这里按真实行为比较：剥离输出的 ID3v2.4 头后应等于完整原始明文。
	if len(got) < 10 || string(got[:3]) != "ID3" {
		t.Fatalf("端到端输出应含 ID3 头，实际前10字节=%x", got[:min(10, len(got))])
	}
	payload := got[10+synchsafeInt(got[6:10]):]
	if !bytes.Equal(payload, audio) {
		t.Fatalf("端到端载荷不一致: got %d want %d", len(payload), len(audio))
	}
	if !bytes.Contains(got, []byte("APIC")) {
		t.Fatal("端到端输出应含封面 APIC 帧")
	}
}
