package ncm

import (
	"bufio"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Mata 是 NCM 头部元数据 JSON 的核心字段（对应 Java mime/Mata + 扩展）。
type Mata struct {
	MusicName string     `json:"musicName"`
	Artist    [][]string `json:"artist"`
	Album     string     `json:"album"`
	Format    string     `json:"format"`

	// TagNote 非 JSON 字段：标签转写不支持该原始格式时的提示（不影响转换成功）。
	TagNote string `json:"-"`
}

// reader 封装带缓冲的顺序读取与跳过。
type reader struct {
	*bufio.Reader
}

func (r *reader) read(n int) ([]byte, error) {
	b := make([]byte, n)
	if _, err := io.ReadFull(r, b); err != nil {
		return nil, err
	}
	return b, nil
}

func (r *reader) skip(n int64) error {
	_, err := r.Discard(int(n))
	if err != nil {
		return fmt.Errorf("跳过 %d 字节失败: %w", n, err)
	}
	return nil
}

// openFile 打开 NCM 文件并完成全部头部解析，返回元数据、RC4 密钥、封面图
// 以及位于音频数据起始位置的读取器（剩余内容即加密音频）。
func openFile(path string) (*Mata, []byte, []byte, *reader, *os.File, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, nil, nil, nil, fmt.Errorf("打开文件失败: %w", err)
	}
	r := &reader{bufio.NewReaderSize(f, 1<<20)}

	// Magic Header（10 字节，直接跳过，不校验以便容忍版本差异）。
	if err := r.skip(10); err != nil {
		f.Close()
		return nil, nil, nil, nil, nil, fmt.Errorf("读取 Magic Header 失败: %w", err)
	}

	// RC4 密钥：长度 + 数据（异或 0x64 → AES 解密 → 去前 17 字节）。
	keyLen, err := readLength(r)
	if err != nil {
		f.Close()
		return nil, nil, nil, nil, nil, fmt.Errorf("读取 RC4 密钥长度失败: %w", err)
	}
	encKey, err := r.read(keyLen)
	if err != nil {
		f.Close()
		return nil, nil, nil, nil, nil, fmt.Errorf("读取 RC4 密钥失败: %w", err)
	}
	for i := range encKey {
		encKey[i] ^= 0x64
	}
	plainKey, err := decryptAES128ECB(encKey, CORE_KEY)
	if err != nil {
		f.Close()
		return nil, nil, nil, nil, nil, fmt.Errorf("AES 解密 RC4 密钥失败: %w", err)
	}
	if len(plainKey) < 17 {
		f.Close()
		return nil, nil, nil, nil, nil, fmt.Errorf("RC4 密钥长度异常: %d", len(plainKey))
	}
	// 校验固定前缀，损坏文件的密文会在此失败而非静默产出乱码音频。
	if string(plainKey[:17]) != "neteasecloudmusic" {
		f.Close()
		return nil, nil, nil, nil, nil, fmt.Errorf("RC4 密钥前缀校验失败，文件可能已损坏")
	}
	rc4Key := plainKey[17:]

	// 元数据：长度 + 数据（异或 0x63 → 去前 22 字节 → Base64 → AES → 去前 6 字节 "music:"），随后紧跟 CRC(4)+Gap(5)。
	metaLen, err := readLength(r)
	if err != nil {
		f.Close()
		return nil, nil, nil, nil, nil, fmt.Errorf("读取元数据长度失败: %w", err)
	}
	encMeta, err := r.read(metaLen)
	if err != nil {
		f.Close()
		return nil, nil, nil, nil, nil, fmt.Errorf("读取元数据失败: %w", err)
	}
	if err := r.skip(9); err != nil { // CRC32(4) + Gap(5)
		f.Close()
		return nil, nil, nil, nil, nil, fmt.Errorf("跳过 CRC/Gap 失败: %w", err)
	}
	if len(encMeta) < 22 {
		f.Close()
		return nil, nil, nil, nil, nil, fmt.Errorf("元数据长度不足: %d", len(encMeta))
	}
	for i := range encMeta {
		encMeta[i] ^= 0x63
	}
	b64 := encMeta[22:]
	decoded, err := base64.StdEncoding.DecodeString(string(b64))
	if err != nil {
		f.Close()
		return nil, nil, nil, nil, nil, fmt.Errorf("元数据 Base64 解码失败: %w", err)
	}
	plainMeta, err := decryptAES128ECB(decoded, MATA_KEY)
	if err != nil {
		f.Close()
		return nil, nil, nil, nil, nil, fmt.Errorf("AES 解密元数据失败: %w", err)
	}
	if len(plainMeta) < 6 {
		f.Close()
		return nil, nil, nil, nil, nil, fmt.Errorf("元数据长度不足: %d", len(plainMeta))
	}
	if string(plainMeta[:6]) != "music:" {
		f.Close()
		return nil, nil, nil, nil, nil, fmt.Errorf("元数据前缀校验失败，文件可能已损坏")
	}
	// 用 RawMessage 中转 artist，做宽容解析（兼容 ID 为数字等个别文件形态）。
	var rawExtras struct {
		MusicName string          `json:"musicName"`
		Artist    json.RawMessage `json:"artist"`
		Album     string          `json:"album"`
		Format    string          `json:"format"`
	}
	if err := json.Unmarshal(plainMeta[6:], &rawExtras); err != nil {
		f.Close()
		return nil, nil, nil, nil, nil, fmt.Errorf("解析元数据 JSON 失败: %w", err)
	}
	artists, err := normalizeArtists(rawExtras.Artist)
	if err != nil {
		f.Close()
		return nil, nil, nil, nil, nil, fmt.Errorf("解析元数据 artist 字段失败: %w", err)
	}
	mata := Mata{
		MusicName: rawExtras.MusicName,
		Artist:    artists,
		Album:     rawExtras.Album,
		Format:    rawExtras.Format,
	}
	if mata.Format == "" {
		mata.Format = ".mp3"
	}

	// 专辑图片：长度 + 数据。
	imgLen, err := readLength(r)
	if err != nil {
		f.Close()
		return nil, nil, nil, nil, nil, fmt.Errorf("读取图片长度失败: %w", err)
	}
	image, err := r.read(imgLen)
	if err != nil {
		f.Close()
		return nil, nil, nil, nil, nil, fmt.Errorf("读取专辑图片失败: %w", err)
	}

	return &mata, rc4Key, image, r, f, nil
}

// Convert 将一个 NCM 文件解密为原始音频并写入 outputPath（完整目标文件路径），
// 随后把标题/歌手/专辑与封面转写进输出文件标签（对应 Java Converter.combineFile）。
// 返回输出路径与元数据。解密采用流式复制，失败时自动清理目标文件。
func Convert(inputPath, outputPath string) (string, *Mata, error) {
	mata, rc4Key, image, r, f, err := openFile(inputPath)
	if err != nil {
		return "", nil, err
	}
	defer f.Close()

	if err := os.MkdirAll(filepath.Dir(outputPath), 0o755); err != nil {
		return "", nil, fmt.Errorf("创建输出目录失败: %w", err)
	}
	out, err := os.Create(outputPath)
	if err != nil {
		return "", nil, fmt.Errorf("创建输出文件失败: %w", err)
	}
	box := newRC4Box(rc4Key)
	buf := make([]byte, 0x8000)
	var offset int64
	writer := bufio.NewWriterSize(out, 1<<20)
	for {
		n, readErr := r.Read(buf)
		if n > 0 {
			box.cryptAt(buf[:n], offset)
			offset += int64(n)
			if _, err := writer.Write(buf[:n]); err != nil {
				writer.Flush()
				out.Close()
				os.Remove(outputPath)
				return "", nil, fmt.Errorf("写入音频数据失败: %w", err)
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			writer.Flush()
			out.Close()
			os.Remove(outputPath)
			return "", nil, fmt.Errorf("读取音频数据失败: %w", readErr)
		}
	}
	if err := writer.Flush(); err != nil {
		out.Close()
		os.Remove(outputPath)
		return "", nil, fmt.Errorf("写入音频数据失败: %w", err)
	}
	if err := out.Close(); err != nil {
		os.Remove(outputPath)
		return "", nil, fmt.Errorf("关闭输出文件失败: %w", err)
	}
	// 转写标签（标题/歌手/专辑 + 封面）。失败视为转换失败并清理，避免半成品误判成功。
	// 先嗅探文件头再结合 meta format 决定通道（FLAC/MP3/WAV/M4A/Ogg/AIFF）。
	sniffed, _ := sniffFilePrefix(outputPath)
	formatUsed, tagErr := applyTagsWithFormat(outputPath, mata.Format, mata, image, sniffed)
	if tagErr != nil {
		os.Remove(outputPath)
		return "", nil, fmt.Errorf("转写标签失败（%s）: %w", formatName(formatUsed), tagErr)
	}
	if note := tagSupportNote(formatUsed); note != "" {
		// 不阻断转换，但把说明挂到元数据上供 UI/日志提示（不改变文件内容）。
		mata.TagNote = note
	}
	return outputPath, mata, nil
}

// ExtractCover 返回 NCM 中的专辑封面原始字节（供测试/诊断）。
func ExtractCover(inputPath string) ([]byte, error) {
	_, _, image, _, f, err := openFile(inputPath)
	if f != nil {
		defer f.Close()
	}
	return image, err
}

// CoverInfo 返回封面图片格式与尺寸（供测试/诊断）。
func CoverInfo(inputPath string) (mime string, width, height int, size int, err error) {
	img, err := ExtractCover(inputPath)
	if err != nil {
		return "", 0, 0, 0, err
	}
	m, w, h, _, ok := imageInfo(img)
	if !ok {
		return "", 0, 0, len(img), fmt.Errorf("封面图片无法解码")
	}
	return m, w, h, len(img), nil
}

// OutputName 由源文件名（去 .ncm 后缀）与元数据格式拼出输出文件名。
func OutputName(srcPath string, mata *Mata) string {
	base := filepath.Base(srcPath)
	name := strings.TrimSuffix(base, filepath.Ext(base))
	format := strings.TrimSpace(mata.Format)
	if format == "" {
		format = ".mp3"
	}
	if !strings.HasPrefix(format, ".") {
		format = "." + format
	}
	return name + format
}

// ResolveOutputDir 按策略解析单个源文件的输出目录：
// manual 不为空 → 用 manual；否则若 subFolder → 源文件所在目录下新建 "converted" 子目录；
// 否则 → 源文件所在目录（同目录）。
func ResolveOutputDir(srcPath, manual string, subFolder bool) string {
	if strings.TrimSpace(manual) != "" {
		return manual
	}
	dir := filepath.Dir(srcPath)
	if subFolder {
		return filepath.Join(dir, "converted")
	}
	return dir
}

// IsNCMFileName 判断文件名是否为 .ncm（大小写不敏感）。
func IsNCMFileName(name string) bool {
	return strings.EqualFold(filepath.Ext(name), ".ncm")
}

// CollectNCMFiles 收集文件/目录参数中的全部 .ncm 文件（目录递归）。
func CollectNCMFiles(paths []string) ([]string, []string, error) {
	var files, skipped []string
	seen := make(map[string]bool)
	add := func(p string) {
		abs, err := filepath.Abs(p)
		if err == nil {
			p = abs
		}
		if seen[p] {
			return
		}
		seen[p] = true
		files = append(files, p)
	}
	var walk func(p string) error
	walk = func(p string) error {
		info, err := os.Stat(p)
		if err != nil {
			return fmt.Errorf("无法访问 %s: %w", p, err)
		}
		if !info.IsDir() {
			if IsNCMFileName(p) {
				add(p)
			} else {
				skipped = append(skipped, p)
			}
			return nil
		}
		entries, err := os.ReadDir(p)
		if err != nil {
			return fmt.Errorf("读取目录 %s 失败: %w", p, err)
		}
		for _, e := range entries {
			child := filepath.Join(p, e.Name())
			if e.IsDir() {
				// 递归进入子目录，但跳过符号链接目录避免环路。
				if err := walk(child); err != nil {
					return err
				}
			} else if IsNCMFileName(e.Name()) {
				add(child)
			}
		}
		return nil
	}
	for _, p := range paths {
		if strings.TrimSpace(p) == "" {
			continue
		}
		if err := walk(p); err != nil {
			return nil, nil, err
		}
	}
	return files, skipped, nil
}

// peekHeader 供测试/诊断：读取文件前若干字节的小端长度（不用于生产流程）。
func peekHeader(path string) (uint32, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	b := make([]byte, 4)
	if _, err := io.ReadFull(f, b); err != nil {
		return 0, err
	}
	return binary.LittleEndian.Uint32(b), nil
}
