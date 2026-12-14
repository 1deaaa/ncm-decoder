package ncm

import "os"

// PreviewMeta 仅解析头部并返回元数据（不解码音频），供命令行/GUI 预览输出文件名。
func PreviewMeta(path string) (*Mata, error) {
	mata, _, _, _, f, err := openFile(path)
	if f != nil {
		defer f.Close()
	}
	return mata, err
}

var _ = (*os.File)(nil)
