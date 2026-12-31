// Package media fetches sources locally, then delegates video processing to a
// short-lived worker. Cloud inference and video processing never share input.
package media

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"karasu/internal/diagnostics"
	"karasu/internal/library"
	"karasu/internal/private"
	"karasu/internal/transport"
)

const badURL = private.Problem("仅支持单个 YouTube 视频和公开的 HTTP(S) 视频直链。")

var videoID = regexp.MustCompile(`^[a-zA-Z0-9_-]{11}$`)

func Validate(raw string) (string, error) {
	if len(raw) > 4000 || strings.Contains(raw, `\`) {
		return "", badURL
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil || u.Hostname() == "" || u.Opaque != "" || u.Port() != "" && u.Port() != "80" && u.Port() != "443" || transport.Loopback(u.Hostname()) {
		return "", badURL
	}
	if ip, err := netip.ParseAddr(u.Hostname()); err == nil && !transport.PublicIP(ip) {
		return "", badURL
	}
	host := strings.ToLower(u.Hostname())
	var id string
	switch host {
	case "youtu.be":
		id = strings.Trim(u.Path, "/")
	case "youtube.com", "www.youtube.com", "m.youtube.com", "music.youtube.com":
		if u.Path == "/watch" {
			id = u.Query().Get("v")
		} else {
			parts := strings.Split(strings.Trim(u.Path, "/"), "/")
			if len(parts) == 2 && (parts[0] == "shorts" || parts[0] == "embed" || parts[0] == "live") {
				id = parts[1]
			}
		}
	default:
		return "", nil
	}
	if !videoID.MatchString(id) {
		return "", badURL
	}
	return "https://www.youtube.com/watch?v=" + id, nil
}

func (p Processor) download(ctx context.Context, j library.Job, report func(string)) (string, error) {
	dir, raw := j.Dir, j.URL
	start := time.Now()
	yt, err := Validate(raw)
	if err != nil {
		return "", diagnostics.Failure{Kind: diagnostics.Invalid}
	}
	report("正在下载视频")
	if yt != "" {
		p.Logs.Record(diagnostics.YouTube, j.ID, time.Time{})
		return p.youtube(ctx, j, yt, report)
	}
	p.Logs.Record(diagnostics.Direct, j.ID, time.Time{})
	client := http.Client{Transport: &http.Transport{DialContext: transport.PublicDial, DisableKeepAlives: true, ResponseHeaderTimeout: 30 * time.Second, TLSHandshakeTimeout: 12 * time.Second},
		Timeout: j.Limits.TransferTimeout(),
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 || via[len(via)-1].URL.Scheme == "https" && req.URL.Scheme != "https" {
				return badURL
			}
			if _, err := Validate(req.URL.String()); err != nil {
				return err
			}
			req.Header.Del("Referer")
			return nil
		}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return "", badURL
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", directFailure(err)
	}
	defer resp.Body.Close()
	typ := strings.TrimSpace(strings.Split(resp.Header.Get("Content-Type"), ";")[0])
	if resp.StatusCode != http.StatusOK {
		return "", httpFailure(resp.StatusCode)
	}
	if !strings.HasPrefix(typ, "video/") && typ != "application/octet-stream" {
		return "", diagnostics.Failure{Kind: diagnostics.Invalid, HTTP: resp.StatusCode}
	}
	if resp.ContentLength > j.Limits.Bytes() {
		return "", diagnostics.Failure{Kind: diagnostics.TooLarge}
	}
	finalPath := req.URL.Path
	if resp.Request != nil && resp.Request.URL != nil {
		finalPath = resp.Request.URL.Path
	}
	name := "source" + strings.ToLower(filepath.Ext(finalPath))
	if !library.VideoName(name) {
		name = "source.mp4"
	}
	tmp, err := os.CreateTemp(dir, ".download-")
	if err != nil {
		return "", diagnostics.Failure{Kind: diagnostics.Storage}
	}
	defer os.Remove(tmp.Name())
	buf := make([]byte, 256<<10)
	n, err := io.CopyBuffer(tmp, io.LimitReader(resp.Body, j.Limits.Bytes()+1), buf)
	syncErr := tmp.Sync()
	closeErr := tmp.Close()
	if err != nil {
		return "", directFailure(err)
	}
	if syncErr != nil || closeErr != nil {
		return "", diagnostics.Failure{Kind: diagnostics.Storage}
	}
	if n <= 0 {
		return "", diagnostics.Failure{Kind: diagnostics.DownloadFailed}
	}
	if n > j.Limits.Bytes() {
		return "", diagnostics.Failure{Kind: diagnostics.TooLarge}
	}
	if err = os.Rename(tmp.Name(), filepath.Join(dir, name)); err != nil {
		return "", diagnostics.Failure{Kind: diagnostics.Storage}
	}
	p.Logs.Record(diagnostics.Downloaded, j.ID, start)
	// Signed URLs may encode private credentials in their paths as well as query strings.
	return "直链视频", nil
}

type boundedBuffer struct {
	buf bytes.Buffer
	max int
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	if remain := b.max - b.buf.Len(); remain > 0 {
		if len(p) > remain {
			_, _ = b.buf.Write(p[:remain])
		} else {
			_, _ = b.buf.Write(p)
		}
	}
	return len(p), nil
}

func (p Processor) youtube(ctx context.Context, j library.Job, canonical string, report func(string)) (string, error) {
	dir := j.Dir
	start := time.Now()
	cookieFile, _ := p.YouTubeCookies.Materialize(dir)
	if cookieFile != "" {
		defer os.Remove(cookieFile)
	}
	run := func(timeout time.Duration, args ...string) ([]byte, string, error) {
		ctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		base := []string{"--ignore-config", "--no-plugin-dirs", "--no-playlist", "--no-progress", "--socket-timeout", "20", "--retries", "2",
			"--extractor-retries", "1", "--max-filesize", strconv.FormatInt(j.Limits.Bytes(), 10), "--no-cache-dir"}
		if cookieFile != "" {
			base = append(base, "--cookies", cookieFile)
		}
		cmd := exec.CommandContext(ctx, "yt-dlp", append(append(base, args...), "--", canonical)...)
		ownGroup(cmd)
		cmd.Dir = dir
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "LANG=C.UTF-8", "TMPDIR=" + dir}
		if p.YouTubeProxy != "" {
			cmd.Env = append(cmd.Env, "https_proxy="+p.YouTubeProxy, "http_proxy="+p.YouTubeProxy)
		}
		cmd.WaitDelay = 3 * time.Second
		stdout := &boundedBuffer{max: 1 << 20}
		stderr := &boundedBuffer{max: 128 << 10}
		cmd.Stdout = stdout
		cmd.Stderr = stderr
		if err := cmd.Run(); err != nil {
			return nil, stderr.buf.String(), youtubeFailure(ctx, err, stderr.buf.String())
		}
		return stdout.buf.Bytes(), stderr.buf.String(), nil
	}
	formats := "bv[height<=1080][vcodec^=avc1]+ba[ext=m4a]/b[ext=mp4]/bv[height<=1080]+ba/b"
	b, stderrOut, err := run(j.Limits.TransferTimeout(), "--no-simulate", "-f", formats, "--merge-output-format", "mp4", "-o", "source.%(ext)s", "--print", "after_move:%(title)j")
	if err != nil {
		return "", err
	}
	if source(dir) == "" {
		msg := strings.ToLower(string(b) + "\n" + stderrOut)
		if strings.Contains(msg, "larger than max") || strings.Contains(msg, "max-filesize") {
			return "", diagnostics.Failure{Kind: diagnostics.TooLarge}
		}
		return "", diagnostics.Failure{Kind: diagnostics.DownloadFailed}
	}
	p.Logs.Record(diagnostics.Downloaded, j.ID, start)
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	title := "链接导入"
	_ = json.Unmarshal([]byte(lines[len(lines)-1]), &title)
	lang := j.Settings.Language
	if lang == "auto" {
		// Do not force a particular translation when detecting the spoken language.
		return title, nil
	}
	manual := lang + ".*"
	if lang == "ja" {
		manual += ",jp"
	}
	report("正在查找字幕")
	start = time.Now()
	_, _, manualErr := run(100*time.Second, "--skip-download", "--write-subs", "--sub-langs", manual, "--sub-format", "vtt/srt/best", "-o", "manual.%(ext)s")
	if subtitle(dir) == "" {
		_, _, autoErr := run(100*time.Second, "--skip-download", "--write-auto-subs", "--sub-langs", lang+"-orig,"+lang, "--sub-format", "json3", "-o", "auto.%(ext)s")
		if (manualErr != nil || autoErr != nil) && firstFile(dir, "*.json3") == "" && ctx.Err() == nil {
			p.Logs.Record(diagnostics.Captions, j.ID, start)
		}
	}
	return title, nil
}

func firstFile(dir string, patterns ...string) string {
	entries, _ := os.ReadDir(dir)
	for _, pattern := range patterns {
		for _, e := range entries {
			if ok, _ := filepath.Match(pattern, e.Name()); ok && e.Type().IsRegular() {
				return filepath.Join(dir, e.Name())
			}
		}
	}
	return ""
}
func subtitle(dir string) string {
	return firstFile(dir, "sidecar.srt", "sidecar.vtt", "manual.*.srt", "manual.*.vtt")
}
func source(dir string) string {
	files, _ := os.ReadDir(dir)
	for _, f := range files {
		if f.Type().IsRegular() && library.VideoName(f.Name()) {
			return filepath.Join(dir, f.Name())
		}
	}
	return ""
}
