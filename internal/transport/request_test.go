package transport

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"sync/atomic"
	"testing"
)

func TestSSHConfigOnlyFromOperator(t *testing.T) {
	t.Setenv("KARASU_SSH_CONFIG", "")
	defaults := SSHArgs()
	if slices.Contains(defaults, "-F") {
		t.Fatal("overrides normal OpenSSH defaults")
	}
	for _, option := range []string{"StrictHostKeyChecking=yes", "ForwardAgent=no", "BatchMode=yes", "ClearAllForwardings=yes"} {
		if !slices.Contains(defaults, option) {
			t.Fatal(option)
		}
	}
	path := t.TempDir() + "/client settings"
	t.Setenv("KARASU_SSH_CONFIG", path)
	if !slices.Equal(SSHArgs(), append(defaults, "-F", path)) {
		t.Fatal("unexpected SSH options")
	}
}

func TestPublicIP(t *testing.T) {
	for _, ip := range []string{"127.0.0.1", "10.1.2.3", "192.168.2.3", "172.16.0.5", "100.96.1.2", "::1", "::ffff:127.0.0.1", "169.254.169.254", "ff02::1", "224.1.1.1", "fd00::1", "fe80::1", "2001:db8::1", "64:ff9b::7f00:1"} {
		if PublicIP(netip.MustParseAddr(ip)) {
			t.Error("non-public address accepted", ip)
		}
	}
	for _, ip := range []string{"1.1.1.1", "2606:4700:4700::1111"} {
		if !PublicIP(netip.MustParseAddr(ip)) {
			t.Error("public address rejected", ip)
		}
	}
	if _, err := PublicDial(t.Context(), "tcp", "127.0.0.1:80"); err == nil {
		t.Fatal("allowed private video source")
	}
}
func TestCredentialRequestNeverFollowsRedirect(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path == "/" {
			http.Redirect(w, r, "/other", http.StatusTemporaryRedirect)
		}
	}))
	defer server.Close()
	req, _ := http.NewRequestWithContext(t.Context(), "POST", server.URL, nil)
	req.Header.Set("Authorization", "Bearer test")
	c := New(nil)
	res, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 307 || calls.Load() != 1 {
		t.Error("followed redirect")
	}
	for _, addr := range []string{"ssh://disabled:7777", "http://example.invalid/", "http://user@localhost:7777"} {
		req, _ := http.NewRequestWithContext(t.Context(), "POST", addr, nil)
		if _, err := c.Do(req); err == nil {
			t.Error("allowed unregistered target")
		}
	}
}
