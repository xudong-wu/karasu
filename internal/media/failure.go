package media

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"syscall"

	d "karasu/internal/diagnostics"
	"karasu/internal/private"
)

func httpFailure(status int) d.Failure {
	f := d.Failure{Kind: d.HTTPError, HTTP: status}
	switch status {
	case 401, 403, 410, 451:
		f.Kind = d.Denied
	case 407:
		f.Kind = d.Proxy
	case 429:
		f.Kind = d.Limited
	}
	return f
}

func directFailure(err error) d.Failure {
	k := d.Network
	var dns *net.DNSError
	var cert *tls.CertificateVerificationError
	var path *os.PathError
	var blocked private.Problem
	var conn net.Error
	switch {
	case errors.As(err, &blocked):
		k = d.Invalid
	case errors.As(err, &path):
		k = d.Storage
	case errors.As(err, &dns):
		k = d.DNS
	case errors.As(err, &cert):
		k = d.TLS
	case errors.Is(err, syscall.ECONNRESET):
		k = d.Reset
	case errors.Is(err, syscall.ECONNREFUSED):
		k = d.Refused
	case errors.As(err, &conn) && conn.Timeout():
		k = d.Timeout
	}
	return d.Failure{Kind: k}
}

// Extract only known categories from bounded stderr output. The raw excerpt
// itself may include URLs and private data and is never exposed.
func youtubeFailure(ctx context.Context, err error, stderr string) error {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return d.Failure{Kind: d.Timeout}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		return d.Failure{Kind: d.NoTool}
	}
	if stderr == "" {
		stderr = string(exit.Stderr)
	}
	f := classifyYouTube(stderr)
	f.Exit = exit.ExitCode()
	return f
}

var httpStatus = regexp.MustCompile(`\bhttp (?:error |status )?([45][0-9]{2})\b`)
var tunnelStatus = regexp.MustCompile(`\btunnel connection failed: ([45][0-9]{2})\b`)

func classifyYouTube(stderr string) d.Failure {
	msg := strings.ToLower(stderr)
	// Earlier retry warnings can describe a different transient failure.
	if i := strings.LastIndex(msg, "\nerror: "); i >= 0 {
		msg = msg[i:]
	}
	if status := tunnelStatus.FindStringSubmatch(msg); status != nil {
		n, _ := strconv.Atoi(status[1])
		return d.Failure{Kind: d.Proxy, HTTP: n}
	}
	has := func(options ...string) bool {
		for _, option := range options {
			if strings.Contains(msg, option) {
				return true
			}
		}
		return false
	}
	var k d.Kind
	switch {
	case has("sign in", "login required", "confirm you’re not a bot", "confirm you're not a bot", "age-restricted"):
		k = d.Challenge
	case has("private video", "video unavailable", "this video is not available", "has been removed"):
		k = d.Unavailable
	case has("connection reset", "econnreset", "errno 104"):
		k = d.Reset
	case has("proxyerror", "cannot connect to proxy", "unable to connect to proxy", "tunnel connection failed"):
		k = d.Proxy
	case has("connection refused", "econnrefused"):
		k = d.Refused
	case has("name resolution", "getaddrinfo", "failed to resolve", "name or service not known", "nodename nor servname"):
		k = d.DNS
	case has("timed out", "timeout error"):
		k = d.Timeout
	case has("certificate verify failed", "ssl:", "sslerror", "tls handshake"):
		k = d.TLS
	case has("network is unreachable", "no route to host", "connection aborted"):
		k = d.Network
	case has("no space left", "permission denied", "read-only file system", "disk quota"):
		k = d.Storage
	case has("larger than max", "max-filesize"):
		k = d.TooLarge
	default:
		if match := httpStatus.FindStringSubmatch(msg); match != nil {
			n, _ := strconv.Atoi(match[1])
			return httpFailure(n)
		}
		switch {
		case has("requested format", "only images", "no video formats"):
			k = d.Format
		case has("unable to extract", "javascript runtime", "challenge solving", "signature extraction"):
			k = d.Extract
		default:
			k = d.DownloadFailed
		}
	}
	return d.Failure{Kind: k}
}
