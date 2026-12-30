// Package transport owns outbound policy. Only the operator's runtime file
// can grant access to an SSH alias or enable a single-request model process.
package transport

import (
	"bufio"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"karasu/internal/config"
	"karasu/internal/private"
)

// Doer is shared by all model protocols, including local fixtures.
type Doer interface {
	Do(*http.Request) (*http.Response, error)
}

type Client struct {
	http         *http.Client
	loopbackHTTP *http.Client
	targets      map[string]config.Target
	remote       bool
}

func New(targets map[string]config.Target) *Client {
	return NewClient(targets, false)
}

func NewClient(targets map[string]config.Target, remote bool) *Client {
	makeClient := func(dial func(context.Context, string, string) (net.Conn, error)) *http.Client {
		return &http.Client{
			Transport: &http.Transport{
				Proxy:                  nil,
				DialContext:            dial,
				TLSHandshakeTimeout:    10 * time.Second,
				ResponseHeaderTimeout:  90 * time.Second,
				MaxIdleConns:           6,
				IdleConnTimeout:        30 * time.Second,
				MaxResponseHeaderBytes: 64 << 10,
				ForceAttemptHTTP2:      true,
			},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}
	}
	return &Client{
		http:         makeClient(modelDial(remote)),
		loopbackHTTP: makeClient(loopbackDial),
		targets:      targets,
		remote:       remote,
	}
}

func Loopback(host string) bool {
	trimmed := strings.TrimSuffix(host, ".")
	if strings.EqualFold(trimmed, "localhost") {
		return true
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.Zone() == "" && ip.Unmap().IsLoopback()
}

var (
	localBlocked = []netip.Prefix{
		netip.MustParsePrefix("0.0.0.0/8"),
		netip.MustParsePrefix("64:ff9b::/96"),
	}
)

func modelDial(remote bool) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, private.Problem("模型地址无效。")
		}
		ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		if err != nil {
			return nil, err
		}
		if len(ips) == 0 {
			return nil, private.Problem("模型地址无效。")
		}
		for _, ip := range ips {
			if remote {
				if !PublicIP(ip) {
					return nil, private.Problem("模型地址未在此设备启用。")
				}
				continue
			}
			u := ip.Unmap()
			if u.IsLinkLocalUnicast() || u.IsLinkLocalMulticast() || u.IsMulticast() || u.IsUnspecified() || u.Zone() != "" {
				return nil, private.Problem("模型地址未在此设备启用。")
			}
			for _, block := range localBlocked {
				if block.Contains(u) {
					return nil, private.Problem("模型地址未在此设备启用。")
				}
			}
		}
		return dialIPs(ctx, network, port, ips, 10*time.Second)
	}
}

func loopbackDial(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, private.Problem("模型地址无效。")
	}
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	var allowed []netip.Addr
	for _, ip := range ips {
		if ip.Zone() == "" && ip.Unmap().IsLoopback() {
			allowed = append(allowed, ip)
		}
	}
	if len(allowed) == 0 {
		return nil, private.Problem("模型地址未在此设备启用。")
	}
	return dialIPs(ctx, network, port, allowed, 10*time.Second)
}

func dialIPs(ctx context.Context, network, port string, ips []netip.Addr, budget time.Duration) (net.Conn, error) {
	dialCtx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	dial := net.Dialer{Timeout: budget, KeepAlive: 30 * time.Second}
	var lastErr error
	for _, ip := range ips {
		c, err := dial.DialContext(dialCtx, network, net.JoinHostPort(ip.String(), port))
		if err == nil {
			return c, nil
		}
		lastErr = err
		if dialCtx.Err() != nil {
			break
		}
	}
	return nil, lastErr
}

// Direct video URLs must resolve to public addresses, including on redirects.
// Use the checked IP for the actual dial so DNS cannot change between steps.
func PublicDial(ctx context.Context, network, addr string) (net.Conn, error) {
	deny := private.Problem("内网视频请使用文件导入。")
	host, port, err := net.SplitHostPort(addr)
	if err != nil || (port != "80" && port != "443") {
		return nil, deny
	}
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	if len(ips) == 0 {
		return nil, deny
	}
	for _, ip := range ips {
		if !PublicIP(ip) {
			return nil, deny
		}
	}
	return dialIPs(ctx, network, port, ips, 12*time.Second)
}

var reserved = []netip.Prefix{
	netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"), netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"), netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("2001:db8::/32"), netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("2001::/32"), netip.MustParsePrefix("64:ff9b::/96"),
}

var ipv6Global = netip.MustParsePrefix("2000::/3")

func PublicIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.Zone() != "" {
		return false
	}
	if ip.Is6() && !ipv6Global.Contains(ip) {
		return false
	}
	for _, block := range reserved {
		if block.Contains(ip) {
			return false
		}
	}
	return true
}

// SSHArgs never interprets browser input as a program, argument or host.
func SSHArgs() []string {
	args := []string{"-T", "-o", "BatchMode=yes", "-o", "ConnectTimeout=5",
		"-o", "StrictHostKeyChecking=yes", "-o", "ForwardAgent=no", "-o", "ForwardX11=no",
		"-o", "ServerAliveInterval=15", "-o", "ServerAliveCountMax=2", "-o", "ClearAllForwardings=yes"}
	// Optional operator-owned OpenSSH configuration for isolated desktop
	// services. Command-line safety options have precedence over the file.
	if file := os.Getenv("KARASU_SSH_CONFIG"); file != "" {
		args = append(args, "-F", file)
	}
	return args
}

func Quote(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'" }

//go:embed oneshot.py
var oneShot string

func (c *Client) Do(r *http.Request) (*http.Response, error) {
	if r.URL.User != nil || r.URL.Hostname() == "" {
		return nil, private.Problem("模型地址无效。")
	}
	switch r.URL.Scheme {
	case "https":
		return c.http.Do(r)
	case "http":
		if !c.remote && Loopback(r.URL.Hostname()) {
			return c.loopbackHTTP.Do(r)
		}
	case "ssh":
		if target, ok := c.targets[r.URL.Host]; ok {
			return sshRequest(r, target)
		}
	}
	return nil, private.Problem("模型地址未在此设备启用。")
}

// SSHEnv builds a minimal environment for child ssh processes so secrets,
// proxy variables and unrelated ambient settings are never inherited.
func SSHEnv() []string {
	var env []string
	for _, key := range []string{"HOME", "PATH", "USER", "LOGNAME", "LANG", "LC_ALL", "SSH_AUTH_SOCK"} {
		if v, ok := os.LookupEnv(key); ok {
			env = append(env, key+"="+v)
		}
	}
	return env
}

type sshBody struct {
	io.ReadCloser
	stop func()
}

func (b sshBody) Close() error {
	err := b.ReadCloser.Close()
	b.stop()
	return err
}

type headerLimitedReader struct {
	r         io.Reader
	remaining int64
	limited   bool
}

func (h *headerLimitedReader) Read(p []byte) (int, error) {
	if !h.limited {
		return h.r.Read(p)
	}
	if h.remaining <= 0 {
		return 0, errors.New("response header too large")
	}
	if int64(len(p)) > h.remaining {
		p = p[:h.remaining]
	}
	n, err := h.r.Read(p)
	h.remaining -= int64(n)
	return n, err
}

func sshRequest(r *http.Request, t config.Target) (*http.Response, error) {
	ctx, cancel := context.WithCancel(r.Context())
	args := SSHArgs()
	if len(t.Command) > 0 {
		args = append(args, "--", r.URL.Hostname(), "python3 -I -u -c "+Quote(oneShot))
	} else {
		args = append(args, "-W", "127.0.0.1:"+r.URL.Port(), "--", r.URL.Hostname())
	}
	proc := exec.CommandContext(ctx, "ssh", args...)
	proc.Env = SSHEnv()
	proc.WaitDelay = 2 * time.Second
	input, err := proc.StdinPipe()
	if err != nil {
		cancel()
		return nil, err
	}
	output, err := proc.StdoutPipe()
	if err != nil {
		cancel()
		return nil, err
	}
	if err = proc.Start(); err != nil {
		cancel()
		return nil, err
	}
	alive := false
	var once sync.Once
	stop := func() {
		once.Do(func() {
			_ = input.Close()
			// Drain stdout before Wait so os/exec never races Wait's pipe close
			// against an active reader, while still unblocking a full pipe.
			drained := make(chan struct{})
			go func() {
				_, _ = io.Copy(io.Discard, output)
				close(drained)
			}()
			kill := time.AfterFunc(3*time.Second, cancel)
			<-drained
			if proc.Process != nil {
				_ = proc.Wait()
			}
			kill.Stop()
			cancel()
		})
	}
	defer func() {
		if !alive {
			stop()
		}
	}()
	if len(t.Command) > 0 {
		if err = json.NewEncoder(input).Encode(t); err != nil {
			return nil, err
		}
	}
	req := r.Clone(ctx)
	req.Host = net.JoinHostPort("127.0.0.1", r.URL.Port())
	req.URL.Host = req.Host
	req.URL.Scheme = "http"
	req.Close = true
	if err = req.Write(input); err != nil {
		return nil, err
	}
	hl := &headerLimitedReader{r: output, remaining: 64 << 10, limited: true}
	res, err := http.ReadResponse(bufio.NewReader(hl), req)
	if err != nil {
		if r.Context().Err() != nil {
			return nil, r.Context().Err()
		}
		return nil, fmt.Errorf("SSH model unavailable")
	}
	hl.limited = false
	alive = true
	res.Body = sshBody{res.Body, stop}
	return res, nil
}
