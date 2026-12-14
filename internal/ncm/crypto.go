package ncm

import (
	"crypto/aes"
	"encoding/binary"
	"fmt"
)

// 与 Java 版 utils/AES.java、utils/CR4.java 一一对应的密钥与算法。
var (
	// CORE_KEY 解密 RC4 密钥的 AES-128 密钥（ECB）。
	CORE_KEY = []byte{0x68, 0x7A, 0x48, 0x52, 0x41, 0x6D, 0x73, 0x6F, 0x35, 0x6B, 0x49, 0x6E, 0x62, 0x61, 0x78, 0x57}
	// MATA_KEY 解密元数据 JSON 的 AES-128 密钥（ECB）。
	MATA_KEY = []byte{0x23, 0x31, 0x34, 0x6C, 0x6A, 0x6B, 0x5F, 0x21, 0x5C, 0x5D, 0x26, 0x30, 0x55, 0x3C, 0x27, 0x28}
)

// readLength 读取小端序 uint32 长度字段。
func readLength(r *reader) (int, error) {
	b, err := r.read(4)
	if err != nil {
		return 0, fmt.Errorf("读取长度字段失败: %w", err)
	}
	n := binary.LittleEndian.Uint32(b)
	if n > 1<<31-1 {
		return 0, fmt.Errorf("长度字段异常大: %d", n)
	}
	return int(n), nil
}

// decryptAES128ECB 解密 AES/ECB/PKCS5Padding（PKCS7）数据。
// Go 标准库 crypto/cipher 未提供 ECB 模式封装，这里按 16 字节块手动 ECB 解密。
func decryptAES128ECB(data, key []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("创建 AES 密码失败: %w", err)
	}
	if len(data)%aes.BlockSize != 0 {
		return nil, fmt.Errorf("AES 密文长度 %d 不是 %d 的倍数", len(data), aes.BlockSize)
	}
	out := make([]byte, len(data))
	for i := 0; i < len(data); i += aes.BlockSize {
		block.Decrypt(out[i:i+aes.BlockSize], data[i:i+aes.BlockSize])
	}
	// PKCS5/PKCS7 去填充：校验最后一个字节的填充长度。
	if len(out) == 0 {
		return out, nil
	}
	pad := int(out[len(out)-1])
	if pad < 1 || pad > aes.BlockSize || pad > len(out) {
		return nil, fmt.Errorf("AES 解密填充不合法: %d", pad)
	}
	for i := len(out) - pad; i < len(out); i++ {
		if int(out[i]) != pad {
			return nil, fmt.Errorf("AES 解密填充校验失败")
		}
	}
	return out[:len(out)-pad], nil
}

// rc4Box 是魔改 RC4 的 S 盒流状态（KSA 后）。
type rc4Box struct {
	box [256]byte
}

// newRC4Box 执行 KSA：用 key 打乱 0..255 初始盒。
func newRC4Box(key []byte) *rc4Box {
	if len(key) == 0 {
		panic("RC4 密钥为空")
	}
	b := &rc4Box{}
	for i := 0; i < 256; i++ {
		b.box[i] = byte(i)
	}
	j := 0
	for i := 0; i < 256; i++ {
		j = (j + int(b.box[i]) + int(key[i%len(key)])) & 0xff
		b.box[i], b.box[j] = b.box[j], b.box[i]
	}
	return b
}

// crypt 原地异或解密（PRGA，与加密互为逆操作）。
// 注意：NCM 不是标准 RC4——它不维护滚动 i/j 状态，
// 每字节位置 k 直接用 i=(k+1)&0xff、j=(box[i]+i)&0xff 推导，box 在此过程中不被修改。
func (b *rc4Box) crypt(data []byte) {
	for k := range data {
		i := (k + 1) & 0xff
		j := (int(b.box[i]) + i) & 0xff
		data[k] ^= b.box[(int(b.box[i])+int(b.box[j]))&0xff]
	}
}

// cryptAt 解密 data（输入流中从 0 开始的第 offset 字节起），
// 使分块读取时可按全局偏移正确衔接流密码位置。
func (b *rc4Box) cryptAt(data []byte, offset int64) {
	for idx := range data {
		k := int((offset + int64(idx)) & 0xff)
		i := (k + 1) & 0xff
		j := (int(b.box[i]) + i) & 0xff
		data[idx] ^= b.box[(int(b.box[i])+int(b.box[j]))&0xff]
	}
}
