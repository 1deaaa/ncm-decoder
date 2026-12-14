// 命令行入口：无参或 -view 打开 GUI；-c/--convert 直接转换；拖放文件到 exe 时自动转换。
package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/1deaaa/ncm-decoder/internal/ncm"
)

func main() {
	args := os.Args[1:]

	// 解析命令行：-c/--convert 后跟路径；-h/--help 打印帮助；其余（或含文件路径）走 GUI。
	var (
		convert bool
		paths   []string
	)
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "-h" || a == "-help" || a == "--help":
			printHelp()
			return
		case a == "-c" || a == "--convert" || a == "-convert":
			convert = true
		case a == "-v" || a == "-view" || a == "--view":
			// 显式打开 GUI（默认行为）
		default:
			paths = append(paths, a)
		}
	}

	// 拖放到 exe 上：参数即被拖入的一个或多个文件/目录，直接转换后退出，不打开窗口打扰。
	if !convert && len(paths) > 0 {
		runConvert(paths)
		return
	}
	if convert {
		runConvert(paths)
		return
	}
	runGUI(paths)
}

func printHelp() {
	fmt.Println("NCM 转原始音频格式工具")
	fmt.Println()
	fmt.Println("用法:")
	fmt.Println("  直接双击 exe                 打开图形界面")
	fmt.Println("  将 .ncm 文件/文件夹拖到 exe 上  自动转换（输出到歌曲同目录）")
	fmt.Println("  ncm-decoder.exe -c <路径...>       命令行转换")
	fmt.Println("  ncm-decoder.exe -v                 打开图形界面")
	fmt.Println()
	fmt.Println("选项:")
	fmt.Println("  -c, --convert <path...>   转换 NCM 文件（输出到歌曲同目录）")
	fmt.Println("  -v, --view                打开图形界面")
	fmt.Println("  -h, --help                显示帮助")
}

// runConvert 命令行批量转换：输出到各自歌曲同目录。
func runConvert(paths []string) {
	if len(paths) == 0 {
		fmt.Println("未提供要转换的路径。用 -h 查看帮助；将 .ncm 文件拖到 exe 上也可直接转换。")
		os.Exit(1)
	}
	files, skipped, err := ncm.CollectNCMFiles(paths)
	if err != nil {
		fmt.Fprintln(os.Stderr, "错误:", err)
		os.Exit(1)
	}
	for _, s := range skipped {
		fmt.Fprintf(os.Stderr, "跳过（非 .ncm 文件）: %s\n", s)
	}
	if len(files) == 0 {
		fmt.Fprintln(os.Stderr, "未找到 .ncm 文件。")
		os.Exit(1)
	}
	ok, fail := 0, 0
	for _, src := range files {
		outDir := ncm.ResolveOutputDir(src, "", false)
		// 先预读头部拿到真实格式再拼输出文件名（Convert 内部会再次解析头部）。
		meta, herr := ncm.PreviewMeta(src)
		if herr != nil {
			fmt.Fprintf(os.Stderr, "失败: %s (%v)\n", src, herr)
			fail++
			continue
		}
		outPath := joinPath(outDir, ncm.OutputName(src, meta))
		done, _, err := ncm.Convert(src, outPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "失败: %s (%v)\n", src, err)
			fail++
			continue
		}
		fmt.Printf("成功: %s -> %s\n", src, done)
		ok++
	}
	fmt.Printf("\n完成：成功 %d，失败 %d，共 %d\n", ok, fail, len(files))
	if fail > 0 {
		os.Exit(1)
	}
}

func joinPath(dir, name string) string {
	if strings.HasSuffix(dir, `\`) || strings.HasSuffix(dir, "/") {
		return dir + name
	}
	return dir + string(os.PathSeparator) + name
}
