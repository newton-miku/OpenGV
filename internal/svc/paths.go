package svc

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// ErrPathEscape 表示相对路径解析后跳出了主目录根。
var ErrPathEscape = errors.New("路径超出主目录范围")

// HomeDir 返回被控用户的主目录，也就是控制端看到的“远程主目录”根。
func HomeDir() string {
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return home
	}
	return "."
}

// ResolvePath 把控制端路径解析成主机本地路径，统一 list/get/put/mkdir/delete/
// rename/stat 的路径语义（对齐 UU：控制端看到的是用户自己的主目录）：
//
//   - 空串、"."、"~" → 主目录
//   - "~/x"、"~\\x" → 主目录下的 x
//   - 其他相对路径（如 Desktop\\a.txt）→ 以主目录为根
//   - 绝对路径 → 原样使用（仅做 Clean，显式绝对路径不受主目录限制）
//
// 相对路径解析后若跳出主目录根，返回 ErrPathEscape。
func ResolvePath(p string) (string, error) {
	home := HomeDir()
	if p == "" || p == "." || p == "~" {
		return home, nil
	}
	rel := p
	if strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		rel = strings.TrimLeft(p[1:], `/\`)
		if rel == "" {
			return home, nil
		}
	}
	if filepath.IsAbs(rel) {
		return filepath.Clean(rel), nil
	}
	full := filepath.Join(home, rel)
	if !withinRoot(home, full) {
		return "", ErrPathEscape
	}
	return full, nil
}

// withinRoot 判断 path 是否仍在 root 之内（含 root 本身）。
func withinRoot(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
