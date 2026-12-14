package ncm

import "encoding/base64"

// Ogg CRC-32 多项式 0x04c11db7，无反射；查表在 init 时生成。
var oggCRCTable [256]uint32

func init() {
	const poly = 0x04c11db7
	for i := 0; i < 256; i++ {
		r := uint32(i) << 24
		for j := 0; j < 8; j++ {
			if r&0x80000000 != 0 {
				r = (r << 1) ^ poly
			} else {
				r <<= 1
			}
		}
		oggCRCTable[i] = r
	}
}

func oggCRC(data []byte) uint32 {
	var crc uint32
	for _, b := range data {
		crc = (crc << 8) ^ oggCRCTable[((crc>>24)^uint32(b))&0xff]
	}
	return crc
}

func b64Encode(b []byte) string { return base64.StdEncoding.EncodeToString(b) }
