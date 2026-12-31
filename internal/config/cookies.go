package config

import (
	"bufio"
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"karasu/internal/private"
)

const (
	MaxYouTubeCookieBytes = 512 << 10
	youtubeCookieFileName = "youtube-cookies.txt"
)

type CookieStatus struct {
	Configured bool   `json:"configured"`
	Source     string `json:"source"`
	Count      int    `json:"count,omitempty"`
	UpdatedAt  int64  `json:"updatedAt,omitempty"`
}

// YouTubeCookies manages optional private Netscape cookies for yt-dlp.
// Cookies stay inside the private data directory (mode 0600) or an operator
// file mount and are never returned to the browser or written into logs.
type YouTubeCookies struct {
	mu      sync.Mutex
	path    string
	envFile string
}

func NewYouTubeCookies(dataDir, envFile string) (*YouTubeCookies, error) {
	if envFile != "" {
		if !filepath.IsAbs(envFile) {
			return nil, private.Problem("KARASU_YOUTUBE_COOKIES_FILE 需要使用绝对路径。")
		}
		raw, err := private.ReadRegular(envFile, MaxYouTubeCookieBytes, false)
		if err != nil {
			return nil, private.Problem("无法读取 KARASU_YOUTUBE_COOKIES_FILE 指定的 Cookies 文件。")
		}
		if _, _, err := FilterYouTubeCookies(raw); err != nil {
			return nil, err
		}
	}
	return &YouTubeCookies{
		path:    filepath.Join(dataDir, youtubeCookieFileName),
		envFile: envFile,
	}, nil
}

func allowedCookieDomain(raw string) (string, bool) {
	d := strings.TrimPrefix(raw, "#HttpOnly_")
	d = strings.ToLower(strings.TrimPrefix(d, "."))
	if d == "" || strings.ContainsAny(d, " \t\r\n/\\:@") {
		return "", false
	}
	for _, base := range []string{"youtube.com", "youtu.be", "googlevideo.com", "google.com", "googleusercontent.com"} {
		if d == base || strings.HasSuffix(d, "."+base) {
			return d, true
		}
	}
	return "", false
}

// FilterYouTubeCookies validates a Netscape cookies.txt payload and strips any
// entries outside YouTube/Google domains so unrelated browser cookies are never
// stored even if a full browser export is uploaded.
func FilterYouTubeCookies(raw []byte) ([]byte, int, error) {
	bad := private.Problem("未在文件中找到有效的 YouTube Netscape Cookies。请确认导出了 youtube.com 的 cookies.txt。")
	if len(raw) == 0 || len(raw) > MaxYouTubeCookieBytes || bytes.IndexByte(raw, 0) >= 0 || !utf8.Valid(raw) {
		return nil, 0, bad
	}
	var out bytes.Buffer
	out.WriteString("# Netscape HTTP Cookie File\n")
	scanner := bufio.NewScanner(bytes.NewReader(raw))
	scanner.Buffer(make([]byte, 4096), 64<<10)
	count := 0
	hasPrimary := false
	for scanner.Scan() {
		line := strings.TrimRight(scanner.Text(), "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		if strings.HasPrefix(line, "#") && !strings.HasPrefix(line, "#HttpOnly_") {
			continue
		}
		if strings.IndexFunc(line, func(r rune) bool { return r != '\t' && unicode.IsControl(r) }) >= 0 {
			continue
		}
		fields := strings.Split(line, "\t")
		if len(fields) != 7 {
			continue
		}
		domain, ok := allowedCookieDomain(fields[0])
		if !ok {
			continue
		}
		if (fields[1] != "TRUE" && fields[1] != "FALSE") ||
			!strings.HasPrefix(fields[2], "/") ||
			(fields[3] != "TRUE" && fields[3] != "FALSE") ||
			strings.TrimSpace(fields[5]) == "" {
			continue
		}
		if _, err := strconv.ParseInt(fields[4], 10, 64); err != nil {
			continue
		}
		if domain == "youtube.com" || strings.HasSuffix(domain, ".youtube.com") || domain == "google.com" || strings.HasSuffix(domain, ".google.com") {
			hasPrimary = true
		}
		out.WriteString(line)
		out.WriteByte('\n')
		count++
	}
	if scanner.Err() != nil || count == 0 || !hasPrimary {
		return nil, 0, bad
	}
	return out.Bytes(), count, nil
}

func (c *YouTubeCookies) statusLocked() CookieStatus {
	if c == nil {
		return CookieStatus{Source: "none"}
	}
	target, source, privateOnly := c.path, "file", true
	if c.envFile != "" {
		target, source, privateOnly = c.envFile, "env", false
	}
	st, err := os.Lstat(target)
	if err != nil || !st.Mode().IsRegular() {
		return CookieStatus{Source: "none"}
	}
	raw, err := private.ReadRegular(target, MaxYouTubeCookieBytes, privateOnly)
	if err != nil {
		return CookieStatus{Source: "none"}
	}
	_, count, err := FilterYouTubeCookies(raw)
	if err != nil {
		return CookieStatus{Source: "none"}
	}
	return CookieStatus{
		Configured: true,
		Source:     source,
		Count:      count,
		UpdatedAt:  st.ModTime().Unix(),
	}
}

func (c *YouTubeCookies) Status() CookieStatus {
	if c == nil {
		return CookieStatus{Source: "none"}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.statusLocked()
}

func (c *YouTubeCookies) Save(raw []byte) (CookieStatus, error) {
	if c == nil {
		return CookieStatus{Source: "none"}, private.Problem("未启用 YouTube Cookies 存储。")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.envFile != "" {
		return CookieStatus{}, private.Problem("当前由服务端环境变量提供 YouTube Cookies，请在部署配置中修改。")
	}
	sanitized, _, err := FilterYouTubeCookies(raw)
	if err != nil {
		return CookieStatus{}, err
	}
	if err := private.Write(c.path, sanitized); err != nil {
		return CookieStatus{}, err
	}
	return c.statusLocked(), nil
}

func (c *YouTubeCookies) Clear() (CookieStatus, error) {
	if c == nil {
		return CookieStatus{Source: "none"}, private.Problem("未启用 YouTube Cookies 存储。")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.envFile != "" {
		return CookieStatus{}, private.Problem("当前由服务端环境变量提供 YouTube Cookies，请在部署配置中修改。")
	}
	if err := os.Remove(c.path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return CookieStatus{}, err
	}
	return CookieStatus{Source: "none"}, nil
}

// Materialize writes a sanitized per-job copy of the configured YouTube cookies
// into dir so concurrent yt-dlp invocations cannot race or mutate the stored file.
func (c *YouTubeCookies) Materialize(dir string) (string, error) {
	if c == nil {
		return "", nil
	}
	c.mu.Lock()
	target, privateOnly := c.path, true
	if c.envFile != "" {
		target, privateOnly = c.envFile, false
	}
	raw, err := private.ReadRegular(target, MaxYouTubeCookieBytes, privateOnly)
	c.mu.Unlock()
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", nil
	}
	sanitized, _, err := FilterYouTubeCookies(raw)
	if err != nil {
		return "", nil
	}
	dest := filepath.Join(dir, ".yt-cookies.txt")
	if err := private.Write(dest, sanitized); err != nil {
		return "", err
	}
	return dest, nil
}
