package media

import (
	"bytes"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"karasu/internal/config"
	"karasu/internal/diagnostics"
	"karasu/internal/library"
	"karasu/internal/private"
)

func TestDownloadClassification(t *testing.T) {
	for _, tt := range []struct {
		text, code string
		http       int
	}{
		{"WARNING: HTTP Error 403\nERROR: [youtube] Unable to download API page: [Errno 104] Connection reset by peer", "network.reset", 0},
		{"HTTP Error 403: Forbidden", "download.denied", 403},
		{"HTTP Error 429: Too Many Requests", "download.rate_limit", 429},
		{"HTTP Error 502: Bad Gateway", "download.http", 502},
		{"sign in to confirm your age", "youtube.challenge", 0},
		{"Temporary failure in name resolution", "network.dns", 0},
		{"Unable to connect to proxy", "network.proxy", 0},
		{"ProxyError: Tunnel connection failed: 407 Proxy Authentication Required", "network.proxy", 407},
		{"[SSL: CERTIFICATE_VERIFY_FAILED]", "network.tls", 0},
		{"Connection refused", "network.refused", 0},
		{"The read operation timed out", "network.timeout", 0},
		{"private video", "youtube.unavailable", 0},
		{"requested format is not available", "youtube.format", 0},
		{"unknown error https://test.invalid/private?key=secret", "download.failed", 0},
	} {
		l := diagnostics.New(nil)
		l.Failed(classifyYouTube(tt.text), diagnostics.VideoFailed, "", time.Time{})
		row := l.Snapshot()[0]
		if row.Code != tt.code || row.HTTP != tt.http {
			t.Errorf("%s: %#v", tt.text, row)
		}
	}
	if directFailure(&net.DNSError{Err: "sensitive"}).Kind != diagnostics.DNS || directFailure(syscall.ECONNRESET).Kind != diagnostics.Reset || directFailure(private.Problem("blocked")).Kind != diagnostics.Invalid {
		t.Fatal("direct classification")
	}
}

// A stand-in binary observes exactly the environment the real downloader
// receives, without contacting any site in an offline Docker build.
func TestYouTubeEnvironmentAndLogs(t *testing.T) {
	bin := t.TempDir()
	fake := `#!/bin/sh
test -z "$HTTPS_PROXY$HTTP_PROXY$NO_PROXY$no_proxy$KARASU_YOUTUBE_PROXY$MODEL_KEY" || exit 4
if [ -z "$https_proxy$http_proxy" ]; then
  echo "ERROR: [youtube] $* Connection reset by peer secret-marker" >&2
  exit 1
fi
test "$https_proxy" = "http://proxy.invalid:1234" && test "$http_proxy" = "$https_proxy" || exit 5
case "$*" in
 *"--max-filesize 7340032"*) ;;
 *) exit 7 ;;
esac
case "$*" in
 *"--sub-langs ko.*"*) echo manual > manual.ko.vtt ;;
 *--write-subs*) exit 8 ;;
 *--skip-download*) exit 6 ;;
 *) echo video > source.mp4; echo '"sample title"' ;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "yt-dlp"), []byte(fake), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	for _, name := range []string{"HTTPS_PROXY", "HTTP_PROXY", "https_proxy", "http_proxy", "NO_PROXY", "no_proxy", "KARASU_YOUTUBE_PROXY", "MODEL_KEY"} {
		t.Setenv(name, "secret-marker")
	}
	var output bytes.Buffer
	p := Processor{Logs: diagnostics.New(&output)}
	j := library.Job{ID: "aabbccddeeff", Dir: t.TempDir(), URL: "https://youtu.be/test1234567?token=secret-marker"}
	j.Settings, j.Limits = config.Standard(), config.Defaults()
	j.Settings.Language, j.Limits.MaxMiB = "ko", 7
	noop := func(string) {}
	_, err := p.download(t.Context(), j, noop)
	var f diagnostics.Failure
	if !errors.As(err, &f) || f.Kind != diagnostics.Reset || f.Exit != 1 {
		t.Fatal("unexpected classification", err)
	}
	p.Logs.Failed(err, diagnostics.VideoFailed, j.ID, time.Now())
	p.YouTubeProxy = "http://proxy.invalid:1234"
	name, err := p.download(t.Context(), j, noop)
	if err != nil || name != "sample title" || source(j.Dir) == "" || subtitle(j.Dir) == "" {
		t.Fatal(name, err)
	}
	j.Dir, j.Settings.Language = t.TempDir(), "auto"
	if _, err = p.download(t.Context(), j, noop); err != nil || source(j.Dir) == "" || subtitle(j.Dir) != "" {
		t.Fatal("unexpected translated subtitle", err)
	}
	b, _ := json.Marshal(p.Logs.Snapshot())
	for _, s := range []string{"secret-marker", "test1234567", "proxy.invalid", "sample title", "https://", j.Dir} {
		if strings.Contains(output.String()+string(b), s) {
			t.Fatal("sensitive details logged")
		}
	}
}
