package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFilterYouTubeCookiesStripsUnrelatedDomains(t *testing.T) {
	raw := strings.Join([]string{
		"# Netscape HTTP Cookie File",
		".bank.example\tTRUE\t/\tTRUE\t2147483647\tsession\tbank-secret",
		".youtube.com\tTRUE\t/\tTRUE\t2147483647\tLOGIN_INFO\tyt-secret-1",
		"#HttpOnly_.youtube.com\tTRUE\t/\tTRUE\t2147483647\tHSID\tyt-secret-2",
		".google.com\tTRUE\t/\tTRUE\t2147483647\tSID\tgoogle-secret",
		"not-a-valid-line",
		".github.com\tTRUE\t/\tTRUE\t2147483647\tuser_session\tgh-secret",
	}, "\n") + "\n"

	out, count, err := FilterYouTubeCookies([]byte(raw))
	if err != nil {
		t.Fatalf("FilterYouTubeCookies failed: %v", err)
	}
	if count != 3 {
		t.Fatalf("expected 3 kept cookies, got %d:\n%s", count, out)
	}
	text := string(out)
	if strings.Contains(text, "bank.example") || strings.Contains(text, "github.com") {
		t.Fatalf("unrelated domains were not stripped:\n%s", text)
	}
	if !strings.Contains(text, "#HttpOnly_.youtube.com\tTRUE\t/\tTRUE\t2147483647\tHSID\tyt-secret-2") {
		t.Fatalf("HttpOnly prefix lost:\n%s", text)
	}
}

func TestFilterYouTubeCookiesRejectsInvalidInputs(t *testing.T) {
	cases := []string{
		"",
		"# Netscape HTTP Cookie File\n",
		".example.com\tTRUE\t/\tTRUE\t2147483647\ta\tb\n",
		".youtube.com\tTRUE\t/\tTRUE\tnotanumber\ta\tb\n",
		".youtube.com\tTRUE\t/\tTRUE\t2147483647\ta\tbad\x00val\n",
	}
	for _, tc := range cases {
		if _, _, err := FilterYouTubeCookies([]byte(tc)); err == nil {
			t.Fatalf("expected error for invalid cookie input %q", tc)
		}
	}
}

func TestYouTubeCookiesStoreLifecycleAndMaterialize(t *testing.T) {
	dir := t.TempDir()
	store, err := NewYouTubeCookies(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	if st := store.Status(); st.Configured || st.Source != "none" {
		t.Fatalf("expected empty status, got %+v", st)
	}

	sample := []byte("# Netscape HTTP Cookie File\n.youtube.com\tTRUE\t/\tTRUE\t2147483647\tLOGIN_INFO\tok\n")
	st, err := store.Save(sample)
	if err != nil || !st.Configured || st.Source != "file" || st.Count != 1 {
		t.Fatalf("Save failed: %+v %v", st, err)
	}
	info, err := os.Stat(filepath.Join(dir, youtubeCookieFileName))
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("cookie file permissions not 0600: %v %v", info, err)
	}

	jobDir := t.TempDir()
	copyPath, err := store.Materialize(jobDir)
	if err != nil || copyPath == "" {
		t.Fatalf("Materialize failed: %q %v", copyPath, err)
	}
	b, err := os.ReadFile(copyPath)
	if err != nil || !strings.Contains(string(b), "LOGIN_INFO") {
		t.Fatalf("materialized cookie missing content: %q %v", b, err)
	}

	st, err = store.Clear()
	if err != nil || st.Configured || st.Source != "none" {
		t.Fatalf("Clear failed: %+v %v", st, err)
	}
	if p, err := store.Materialize(jobDir); err != nil || p != "" {
		t.Fatalf("expected empty materialize after clear: %q %v", p, err)
	}
}

func TestYouTubeCookiesEnvMountIsReadOnly(t *testing.T) {
	dir := t.TempDir()
	envPath := filepath.Join(dir, "mounted.txt")
	sample := []byte(".youtube.com\tTRUE\t/\tTRUE\t2147483647\tLOGIN_INFO\tok\n")
	if err := os.WriteFile(envPath, sample, 0444); err != nil {
		t.Fatal(err)
	}
	store, err := NewYouTubeCookies(dir, envPath)
	if err != nil {
		t.Fatal(err)
	}
	if st := store.Status(); !st.Configured || st.Source != "env" || st.Count != 1 {
		t.Fatalf("expected env status, got %+v", st)
	}
	if _, err := store.Save(sample); err == nil {
		t.Fatal("expected Save to fail on env-mounted cookies")
	}
	if _, err := store.Clear(); err == nil {
		t.Fatal("expected Clear to fail on env-mounted cookies")
	}
}
