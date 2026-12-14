package ncm

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// artistList 兼容元数据中 artist 字段的两种形态：
// 标准 [["歌手名","id"], ...] 以及个别文件出现的数字 ID（如 [["歌手",123]]）。
type artistList [][]string

func (a *artistList) UnmarshalJSON(data []byte) error {
	var raw [][]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	out := make([][]string, len(raw))
	for i, row := range raw {
		out[i] = make([]string, len(row))
		for j, cell := range row {
			var s string
			if err := json.Unmarshal(cell, &s); err == nil {
				out[i][j] = s
				continue
			}
			var n json.Number
			if err := json.Unmarshal(cell, &n); err == nil {
				out[i][j] = n.String()
				continue
			}
			out[i][j] = strings.TrimSpace(string(cell))
		}
	}
	*a = out
	return nil
}

func (a artistList) MarshalJSON() ([]byte, error) {
	return json.Marshal([][]string(a))
}

// normalizeArtists 把任意 JSON 形态的 artist 字段归一成 [][]string。
func normalizeArtists(raw json.RawMessage) ([][]string, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	// 形态 1：[["名","id"], ...]
	var rows [][]json.RawMessage
	if err := json.Unmarshal(raw, &rows); err == nil {
		out := make([][]string, len(rows))
		for i, row := range rows {
			out[i] = make([]string, len(row))
			for j, cell := range row {
				out[i][j] = rawToString(cell)
			}
		}
		return out, nil
	}
	// 形态 2：["名1","名2"] 或单个字符串
	var strs []string
	if err := json.Unmarshal(raw, &strs); err == nil {
		out := make([][]string, len(strs))
		for i, s := range strs {
			out[i] = []string{s}
		}
		return out, nil
	}
	var single string
	if err := json.Unmarshal(raw, &single); err == nil {
		if single == "" {
			return nil, nil
		}
		return [][]string{{single}}, nil
	}
	return nil, fmt.Errorf("无法解析 artist 字段: %s", string(raw))
}

func rawToString(cell json.RawMessage) string {
	var s string
	if err := json.Unmarshal(cell, &s); err == nil {
		return s
	}
	var n json.Number
	if err := json.Unmarshal(cell, &n); err == nil {
		return n.String()
	}
	if string(cell) == "true" {
		return "true"
	}
	if string(cell) == "false" {
		return "false"
	}
	if string(cell) == "null" {
		return ""
	}
	// 兜底：按数字/布尔文本保留
	return strings.TrimSpace(strconv.Quote(string(cell)))
}
