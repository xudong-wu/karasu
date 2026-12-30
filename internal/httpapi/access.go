package httpapi

import (
	"crypto/subtle"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"unicode"

	"karasu/internal/private"
)

// Access defaults to a single user's loopback. A self-hosted HTTPS origin is
// an explicit deployment setting, never inferred from forwarded headers.
type Access struct {
	origin   string
	password string
}

func (a Access) Remote() bool { return a.origin != "" }

func NewAccess(origin, secretFile string) (Access, error) {
	var a Access
	if origin == "" && secretFile == "" {
		return a, nil
	}
	invalid := private.Problem("远程访问需要 HTTPS 站点地址和至少 24 字符的独立密码文件。")
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || origin != "https://"+u.Host || secretFile == "" {
		return a, invalid
	}
	if strings.HasSuffix(u.Host, ":") || strings.ToLower(u.Host) != u.Host {
		return a, invalid
	}
	if p := u.Port(); p != "" {
		n, err := strconv.Atoi(p)
		if err != nil || n < 1 || n > 65535 || n == 443 {
			return a, invalid
		}
	}
	// A read-only container secret may be mounted as 0444 inside the namespace.
	b, err := private.ReadRegular(secretFile, 514, false)
	secret := strings.TrimSpace(string(b))
	if err != nil || len(secret) < 24 || len(secret) > 512 || strings.IndexFunc(secret, func(r rune) bool { return r < 33 || r > 126 || unicode.IsSpace(r) }) >= 0 {
		return a, invalid
	}
	return Access{origin: origin, password: secret}, nil
}

func isLoopbackRemote(remoteAddr string) bool {
	if ap, err := netip.ParseAddrPort(remoteAddr); err == nil {
		return ap.Addr().Unmap().IsLoopback()
	}
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.Unmap().IsLoopback()
}

func (a Access) check(r *http.Request, port string) (int, string) {
	local := r.Host == "127.0.0.1:"+port || r.Host == "localhost:"+port
	if local && r.Method == http.MethodGet && r.URL.Path == "/healthz" {
		if !a.Remote() || isLoopbackRemote(r.RemoteAddr) {
			return 200, "http://" + r.Host
		}
		return 403, ""
	}
	if !a.Remote() {
		if local {
			return 200, "http://" + r.Host
		}
		return 403, ""
	}
	if a.origin != "https://"+r.Host {
		return 403, ""
	}
	user, password, ok := r.BasicAuth()
	if !ok || user != "karasu" || subtle.ConstantTimeCompare([]byte(password), []byte(a.password)) != 1 {
		return 401, ""
	}
	return 200, a.origin
}
