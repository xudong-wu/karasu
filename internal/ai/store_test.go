package ai

import (
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"karasu/internal/config"
	"karasu/internal/private"
)

func testStore(t *testing.T, dir string) *Store {
	t.Helper()
	s, err := NewStore(dir, map[string]string{"zh-CN": "简体中文", "en": "English"}, map[string]config.Target{"llm:9000": {Command: []string{"bin/server"}}})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestSettingsPersistenceAndSecrecy(t *testing.T) {
	dir := t.TempDir()
	s := testStore(t, dir)
	empty, err := s.Public()
	if err != nil || len(empty.Profiles) != 0 || empty.Language != "zh-CN" || empty.Active != "" || empty.Nearby {
		t.Fatal("unexpected defaults", err)
	}
	key := private.Token(32)
	yes := true
	arg := Change{Action: "save", Profile: Profile{Name: "First", Provider: "chat", Base: "https://models.invalid/v1/", Model: "lesson"}, Key: key, Second: &yes}
	a, err := s.Change(arg)
	if err != nil {
		t.Fatal(err)
	}
	if a.Active == "" || a.Second != "" || len(a.Profiles) != 1 || !a.Profiles[0].HasKey {
		t.Fatal("profile not available")
	}
	b, _ := json.Marshal(a)
	if strings.Contains(string(b), key) || strings.Contains(string(b), `"key":`) {
		t.Error("exposed a credential")
	}
	if stat, err := os.Stat(filepath.Join(dir, "tutor.json")); err != nil || stat.Mode().Perm() != 0600 {
		t.Error("insecure storage")
	}
	if _, err := s.Change(arg); err == nil {
		t.Error("stale settings accepted")
	}
	item := a.Profiles[0].Profile
	sel := Selection{ID: item.ID, Version: item.Version}
	saved, err := testStore(t, dir).Resolve(sel)
	if err != nil || saved.key != key || saved.Base != "https://models.invalid/v1" {
		t.Error("persistence failed")
	}
	arg.Key = ""
	arg.ID = item.ID
	arg.Revision = a.Revision
	arg.Base = "https://other.invalid"
	if _, err := s.Change(arg); err == nil {
		t.Fatal("reused credential at a new origin")
	}
	arg.Base = item.Base
	arg.Provider = "ollama"
	if _, err := s.Change(arg); err == nil {
		t.Fatal("reused credential in another protocol")
	}
	arg.Provider = item.Provider
	arg.Name = "New label"
	renamed, err := s.Change(arg)
	if err != nil || renamed.Profiles[0].Version != item.Version || !renamed.Profiles[0].HasKey {
		t.Fatal("label broke history", err)
	}
	arg.Revision = renamed.Revision
	arg.Model = "other"
	arg.ClearKey = true
	arg.Language = "en"
	arg.Nearby = &yes
	changed, err := s.Change(arg)
	if err != nil || changed.Profiles[0].HasKey || changed.Language != "en" || !changed.Nearby {
		t.Fatal("configuration change failed", err)
	}
	if _, err := s.Resolve(sel); err == nil {
		t.Error("stale conversation target accepted")
	}
	gone, err := s.Change(Change{Action: "delete", Revision: changed.Revision, Profile: Profile{ID: item.ID}})
	if err != nil || gone.Second != "" || gone.Active != "" || len(gone.Profiles) != 0 {
		t.Fatal("profile retained after delete", err)
	}
}

func TestIndependentModelPreferences(t *testing.T) {
	dir := t.TempDir()
	s := testStore(t, dir)
	no, yes := false, true
	input := Change{Action: "save", Profile: Profile{Provider: "chat", Model: "first", Name: "Primary", Base: "https://models.invalid/v1"}}
	a, err := s.Change(input)
	if err != nil {
		t.Fatal(err)
	}
	input.Revision, input.Model, input.Name, input.Activate = a.Revision, "second", "Alternate", &no
	b, err := s.Change(input)
	if err != nil || len(b.Profiles) != 2 || a.Active != b.Active || b.Second != "" {
		t.Fatal("new profile replaced default", err)
	}
	alternate := b.Profiles[1].ID
	pref := Change{Action: "prefer", Revision: b.Revision, Profile: Profile{ID: a.Active}, Language: "en", Nearby: &yes}
	for _, invalid := range []string{a.Active, "unknown"} {
		pref.Comparison = &invalid
		if _, err = s.Change(pref); err == nil {
			t.Fatal("accepted invalid comparison")
		}
	}
	pref.Comparison = &alternate
	c, err := s.Change(pref)
	if err != nil || c.Second != alternate || c.Active != a.Active || !c.Nearby || c.Language != "en" {
		t.Fatal("preferences lost", err)
	}
	if _, err = s.Change(pref); err != ErrConflict {
		t.Fatal("stale preferences accepted", err)
	}
	input.Revision, input.ID, input.Model = c.Revision, alternate, "updated"
	d, err := s.Change(input)
	if err != nil || d.Active != a.Active || d.Second != alternate {
		t.Fatal("editing alternate changed default", err)
	}
	pref.ID, pref.Revision, pref.Comparison = alternate, d.Revision, nil
	e, err := testStore(t, dir).Change(pref)
	if err != nil || e.Active != alternate || e.Second != "" {
		t.Fatal("self-comparison", err)
	}
	f, err := s.Change(Change{Action: "delete", Profile: Profile{ID: alternate}, Revision: e.Revision})
	if err != nil || f.Active != "" {
		t.Fatal("deletion silently switched providers", err)
	}
}

func TestPresetsAndScopedKeyFiles(t *testing.T) {
	dir := t.TempDir()
	spec := Provider{Name: "School gateway", Format: "chat", Base: "https://school.invalid", Suffix: "/api/completion", Auth: "bearer", Fixed: true, KeyRequired: true, KeyFile: "school.key"}
	if err := private.Save(filepath.Join(dir, "providers.json"), Catalog{"school": spec}); err != nil {
		t.Fatal(err)
	}
	s := testStore(t, dir)
	input := Change{Action: "save", Profile: Profile{Provider: "school", Base: spec.Base, Name: "Lesson", Model: "japanese", KeyFile: true}}
	reject := func(msg string) {
		t.Helper()
		if _, err := s.Change(input); err == nil {
			t.Fatal(msg)
		}
	}
	reject("missing key")
	path := filepath.Join(dir, spec.KeyFile)
	key := private.Token(16)
	if err := os.Symlink(filepath.Join(dir, "providers.json"), path); err != nil {
		t.Fatal(err)
	}
	reject("symlink key")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := private.Write(path, []byte(key+"\n")); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	reject("world-readable key")
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	input.Base = "https://different.invalid"
	reject("redirected fixed endpoint")
	input.Base = spec.Base
	prefs, err := s.Change(input)
	if err != nil {
		t.Fatal(err)
	}
	ep, err := s.Resolve(Selection{ID: prefs.Active, Version: prefs.Profiles[0].Version})
	if err != nil || ep.key != key {
		t.Error("key unavailable")
	}
	for _, id := range []string{"chat", "anki", "constructor", "other"} {
		p := spec
		if id != "other" {
			p.KeyFile = id + ".key"
		}
		if err := private.Save(filepath.Join(dir, "providers.json"), Catalog{id: p}); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadCatalog(dir); err == nil {
			t.Error("unsafe catalog extension", id)
		}
	}
}

func TestConnectionRules(t *testing.T) {
	s := testStore(t, t.TempDir())
	for _, b := range []string{"http://127.0.0.1:1234/v1", "http://localhost:7777", "http://[::1]:8080", "https://tutor.invalid/v1", "ssh://llm:9000/v1"} {
		if err := s.validate(stored{Profile: Profile{Model: "foo:1", Base: b, Provider: "chat", Name: "Model", Effort: "none"}}); err != nil {
			t.Error(b, err)
		}
	}
	withCredentials := url.URL{Scheme: "https", Host: "host.invalid", User: url.UserPassword("test", private.Token(16))}
	for _, b := range []string{"ssh://other:9000/v1", "http://host.invalid/v1", withCredentials.String(), "https://host.invalid?k=abc", "https://host.invalid:70000", "https://host.invalid/../v1", "file:///dev/null", "https://host.invalid/chat/completions"} {
		if err := s.validate(stored{Profile: Profile{Model: "foo", Base: b, Provider: "chat", Name: "Model", Effort: "none"}}); err == nil {
			t.Error("accepted", b)
		}
	}
	if err := s.validate(stored{Profile: Profile{Model: "foo", Base: "ssh://llm:9000/v1", Provider: "chat", Name: "Model", Effort: "none"}, Key: "must-stay-here"}); err == nil {
		t.Error("sent key to a managed process")
	}
}

func TestStaleProfileDoesNotBlockStartup(t *testing.T) {
	dir := t.TempDir()
	s := testStore(t, dir)
	saved, err := s.Change(Change{Action: "save", Profile: Profile{Name: "SSH", Provider: "chat", Base: "ssh://llm:9000/v1", Model: "local"}})
	if err != nil {
		t.Fatal(err)
	}
	// Reload without the SSH target configured in runtime.json.
	reloaded, err := NewStore(dir, map[string]string{"zh-CN": "简体中文"}, nil)
	if err != nil {
		t.Fatalf("stale profile broke startup: %v", err)
	}
	if _, err := reloaded.Resolve(Selection{ID: saved.Profiles[0].ID, Version: saved.Profiles[0].Version}); err == nil {
		t.Fatal("stale profile resolved without SSH target")
	}
	if gone, err := reloaded.Change(Change{Action: "delete", Revision: saved.Revision, Profile: Profile{ID: saved.Profiles[0].ID}}); err != nil || len(gone.Profiles) != 0 {
		t.Fatalf("could not delete stale profile: %v", err)
	}
}
