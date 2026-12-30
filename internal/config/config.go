// Package config reads operator-owned settings. No HTTP request can add a
// remote worker, select a program to run or supply an SSH command.
package config

import (
	"bytes"
	"errors"
	"net"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"karasu/internal/private"
)

type Worker struct {
	Host   string `json:"host,omitempty"`
	Python string `json:"python,omitempty"`
	OCR    bool   `json:"ocr"`
}

// Target is either an existing loopback endpoint or a process serving one
// request on a temporary Unix socket. Paths are relative to the SSH user's home.
type Target struct {
	Command     []string `json:"command,omitempty"`
	LibraryPath []string `json:"libraryPath,omitempty"`
}

type Runtime struct {
	Video      []Worker          `json:"video"`
	SSH        map[string]Target `json:"ssh"`
	Morphology string            `json:"morphology"`
}

var hostRE = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9.-]{0,127}$`)
var pathRE = regexp.MustCompile(`^[a-zA-Z0-9_.][a-zA-Z0-9_./+-]{0,300}$`)

// Only the operator can route yt-dlp through a proxy. Do not inherit ambient
// HTTP settings, credentials, bypass lists or container build arguments.
func YouTubeProxy() (string, error) {
	raw := os.Getenv("KARASU_YOUTUBE_PROXY")
	if raw == "" {
		return "", nil
	}
	bad := private.Problem("KARASU_YOUTUBE_PROXY 需要不含账号和密码的 HTTP 代理地址，例如 http://proxy:8080。")
	u, err := url.Parse(raw)
	if err != nil || len(raw) > 512 || u.Scheme != "http" || u.User != nil || (u.Path != "" && u.Path != "/") || strings.ContainsAny(raw, "?#\\%") {
		return "", bad
	}
	n, err := strconv.Atoi(u.Port())
	if err != nil || n < 1 || n > 65535 || (!hostRE.MatchString(u.Hostname()) && net.ParseIP(u.Hostname()) == nil) {
		return "", bad
	}
	return "http://" + u.Host, nil
}

// DataDir never moves private files into the project tree. A migrated
// installation can continue using its original queue without copying media.
func DataDir(home string) string {
	if root := os.Getenv("KARASU_DATA"); root != "" {
		return root
	}
	dir := filepath.Join(home, ".local", "share", "karasu")
	legacy := filepath.Join(home, ".local", "share", "kotoba")
	if _, err := os.Lstat(dir); errors.Is(err, os.ErrNotExist) {
		if info, err := os.Lstat(filepath.Join(legacy, "runtime.json")); err == nil && info.Mode().IsRegular() {
			if queue, e := os.Lstat(filepath.Join(legacy, "bridge.sqlite3")); e == nil && queue.Mode().IsRegular() {
				return legacy
			}
		}
	}
	return dir
}

func relative(s string) bool {
	return s != "." && pathRE.MatchString(s) && !strings.HasPrefix(s, "-") && !strings.Contains(s, "..") && path.Clean(s) == s
}
func (r Runtime) Validate() error {
	bad := private.Problem("请检查 runtime.json 中的处理方式和 SSH 配置。")
	for _, w := range r.Video {
		if w.Host != "" && (!hostRE.MatchString(w.Host) || !relative(w.Python)) {
			return bad
		}
		if w.Host == "" && (w.Python == "" || !filepath.IsAbs(w.Python)) {
			return bad
		}
	}
	for addr, t := range r.SSH {
		host, port, err := net.SplitHostPort(addr)
		n, e := strconv.Atoi(port)
		if err != nil || e != nil || !hostRE.MatchString(host) || n < 1 || n > 65535 {
			return bad
		}
		if len(t.Command) > 0 {
			if !relative(t.Command[0]) || len(t.Command) > 96 {
				return bad
			}
			for _, arg := range t.Command {
				if len(arg) > 512 || strings.ContainsAny(arg, "\x00\r\n") {
					return bad
				}
			}
		} else if len(t.LibraryPath) > 0 {
			return bad
		}
		for _, libPath := range t.LibraryPath {
			if !relative(libPath) {
				return bad
			}
		}
	}
	if r.Morphology != "" && !filepath.IsAbs(r.Morphology) {
		return bad
	}
	return nil
}

func Read(data string) (Runtime, error) {
	var r Runtime
	b, err := private.ReadRegular(filepath.Join(data, "runtime.json"), 1<<20, true)
	if errors.Is(err, os.ErrNotExist) {
		if os.Getenv("KARASU_INTEGRATED") == "1" {
			const python = "/usr/local/bin/python"
			r.Video = []Worker{{Python: python, OCR: true}}
			r.Morphology = python
		}
		return r, nil
	}
	if err != nil {
		return r, err
	}
	if err := private.DecodeStrict(bytes.NewReader(b), &r); err != nil {
		return r, private.Problem("无法读取 runtime.json。")
	}
	return r, r.Validate()
}
