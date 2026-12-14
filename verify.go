//go:build ignore

// verify 验收小工具：单步执行“解密 + 标签转写”并打印封面信息（供 verify.ps1 调用）。
package main

import (
	"fmt"
	"os"

	"github.com/1deaaa/ncm-decoder/internal/ncm"
)

func main() {
	if len(os.Args) != 3 {
		fmt.Println("用法: go run verify.go <input.ncm> <output>")
		os.Exit(2)
	}
	in, out := os.Args[1], os.Args[2]
	meta, err := ncm.PreviewMeta(in)
	if err != nil {
		fmt.Println("ERROR:", err)
		os.Exit(1)
	}
	fmt.Printf("musicName=%q album=%q format=%q artist=%v\n", meta.MusicName, meta.Album, meta.Format, meta.Artist)
	mime, w, h, sz, cerr := ncm.CoverInfo(in)
	fmt.Printf("cover: mime=%s %dx%d size=%d err=%v\n", mime, w, h, sz, cerr)
	p, m, err := ncm.Convert(in, out)
	fmt.Println("convert:", p, m, err)
	if err != nil {
		os.Exit(1)
	}
}
