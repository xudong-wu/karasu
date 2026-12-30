package ai

import (
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"karasu/internal/config"
	"karasu/internal/private"
)

// Profile fields that may be returned to the browser. The stored credential is
// deliberately on a separate type so marshaling a Profile cannot expose it.
type Profile struct {
	ID       string `json:"id"`
	Version  string `json:"version"`
	Name     string `json:"name"`
	Provider string `json:"provider"`
	Model    string `json:"model"`
	Base     string `json:"base"`
	Effort   string `json:"effort"`
	KeyFile  bool   `json:"keyFile"`
}

type stored struct {
	Profile
	Key string `json:"key,omitempty"`
}
type database struct {
	Profiles []stored `json:"profiles"`
	Active   string   `json:"active"`
	Language string   `json:"language"`
	Nearby   bool     `json:"nearby"`
	Revision string   `json:"revision"`
	Second   string   `json:"second,omitempty"`
}
type visible struct {
	Profile
	HasKey bool `json:"hasKey"`
}
type Settings struct {
	Profiles  []visible         `json:"profiles"`
	Active    string            `json:"active"`
	Second    string            `json:"second"`
	Language  string            `json:"language"`
	Nearby    bool              `json:"nearby"`
	Revision  string            `json:"revision"`
	Providers Object            `json:"providers"`
	Languages map[string]string `json:"languages"`
}

const ErrConflict = private.Problem("其他窗口修改了配置。请查看最新设置后再编辑。")

type Change struct {
	Profile
	Action     string  `json:"action"`
	Key        string  `json:"key"`
	ClearKey   bool    `json:"clearKey"`
	Language   string  `json:"language"`
	Nearby     *bool   `json:"nearby"`
	Revision   string  `json:"revision"`
	Second     *bool   `json:"second"`
	Activate   *bool   `json:"activate"`
	Comparison *string `json:"comparison"`
}
type Selection struct {
	ID      string `json:"profile"`
	Version string `json:"version"`
}

type Store struct {
	mu          sync.Mutex
	dir         string
	file        string
	catalog     Catalog
	langs       map[string]string
	targets     map[string]config.Target
	cached      database
	cachedValid bool
	cachedMtime int64
	cachedSize  int64
	cachedMode  os.FileMode
}

func NewStore(dir string, langs map[string]string, targets map[string]config.Target) (*Store, error) {
	c, err := LoadCatalog(dir)
	if err != nil {
		return nil, err
	}
	s := &Store{dir: dir, file: filepath.Join(dir, "tutor.json"), catalog: c, langs: langs, targets: targets}
	_, err = s.read()
	return s, err
}

func (s *Store) read() (database, error) {
	st, statErr := os.Lstat(s.file)
	if statErr == nil && s.cachedValid && st.Mode().IsRegular() &&
		st.Mode() == s.cachedMode && st.ModTime().UnixNano() == s.cachedMtime && st.Size() == s.cachedSize {
		db := s.cached
		db.Profiles = append([]stored(nil), s.cached.Profiles...)
		return db, nil
	}
	db := database{Language: "zh-CN"}
	b, err := private.ReadRegular(s.file, 1<<20, true)
	if errors.Is(err, os.ErrNotExist) {
		s.cachedValid = false
		return db, nil
	}
	if err != nil {
		s.cachedValid = false
		return db, err
	}
	bad := private.Problem("本机模型配置无效。请检查 tutor.json 和 providers.json。")
	if json.Unmarshal(b, &db) != nil || s.langs[db.Language] == "" || len(db.Profiles) > 24 {
		s.cachedValid = false
		return db, bad
	}
	seen := map[string]bool{}
	for i := range db.Profiles {
		item := &db.Profiles[i]
		if item.Effort == "" {
			item.Effort = "none"
		}
		if item.ID == "" || item.Version == "" || seen[item.ID] {
			s.cachedValid = false
			return db, bad
		}
		seen[item.ID] = true
	}
	if db.Active != "" && !seen[db.Active] {
		db.Active = ""
	}
	if db.Second != "" && !seen[db.Second] {
		db.Second = ""
	}
	if db.Active == "" || db.Active == db.Second {
		db.Second = ""
	}
	if st, err := os.Lstat(s.file); err == nil && st.Mode().IsRegular() {
		s.cached = db
		s.cached.Profiles = append([]stored(nil), db.Profiles...)
		s.cachedMtime = st.ModTime().UnixNano()
		s.cachedSize = st.Size()
		s.cachedMode = st.Mode()
		s.cachedValid = true
	}
	return db, nil
}

func (s *Store) validate(x stored) error {
	p, ok := s.catalog[x.Provider]
	if !ok || !validText(x.Name, 60) || !validModel(x.Model) || len(p.Models) > 0 && p.Models[x.Model] == "" ||
		strings.Contains(p.Suffix, "{model}") && strings.Contains(x.Model, "/") {
		return private.Problem("请检查接口类型、模型 ID 和名称。")
	}
	if !validBase(x.Base) || p.Fixed && x.Base != p.Base || strings.HasSuffix(x.Base, p.Suffix) {
		return private.Problem("请填写 API 基础地址。仅本机可以使用 HTTP。")
	}
	u, _ := url.Parse(x.Base)
	if u.Scheme == "ssh" {
		t, ok := s.targets[u.Host]
		if !ok {
			return private.Problem("此 SSH 目标未在本机 runtime.json 中启用。")
		}
		if len(t.Command) > 0 && (x.Key != "" || x.KeyFile) {
			return private.Problem("按需启动的本地模型无需密钥。")
		}
	}
	if x.Effort != "none" && p.Efforts[x.Effort].Name == "" {
		return private.Problem("思考强度无效。")
	}
	if x.KeyFile && (x.Key != "" || p.KeyFile == "" || !p.Fixed || x.Base != p.Base) {
		return private.Problem("密钥文件仅用于对应的固定接口。")
	}
	if x.Key != "" && (len(x.Key) > 2048 || !keyRE.MatchString(x.Key) || p.Auth == "none") {
		return private.Problem("密钥格式无效。")
	}
	if !x.KeyFile && x.Key == "" && p.KeyRequired {
		return private.Problem("请输入 API 密钥。")
	}
	return nil
}

func (s *Store) view(db database) Settings {
	profiles := make([]visible, 0, len(db.Profiles))
	for _, p := range db.Profiles {
		profiles = append(profiles, visible{Profile: p.Profile, HasKey: p.Key != ""})
	}
	return Settings{Profiles: profiles, Active: db.Active, Second: db.Second, Language: db.Language, Nearby: db.Nearby, Revision: db.Revision, Languages: s.langs, Providers: s.catalog.public(s.dir)}
}

func (s *Store) Public() (Settings, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.read()
	if err != nil {
		return Settings{}, err
	}
	return s.view(db), nil
}

func (s *Store) credential(x stored) (string, error) {
	if !x.KeyFile {
		return x.Key, nil
	}
	p := s.catalog[x.Provider]
	b, err := private.ReadRegular(filepath.Join(s.dir, p.KeyFile), 2050, true)
	key := strings.TrimSpace(string(b))
	if err != nil || len(key) > 2048 || !keyRE.MatchString(key) {
		return "", private.Problem("无法读取此接口的本机密钥，请检查内容和文件权限。")
	}
	return key, nil
}

func (s *Store) Resolve(sel Selection) (Endpoint, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.read()
	if err != nil {
		return Endpoint{}, err
	}
	for _, item := range db.Profiles {
		if item.ID == sel.ID && item.Version == sel.Version {
			if err := s.validate(item); err != nil {
				return Endpoint{}, err
			}
			key, err := s.credential(item)
			if err != nil {
				return Endpoint{}, err
			}
			return Endpoint{Profile: item.Profile, spec: s.catalog[item.Provider], key: key}, nil
		}
	}
	return Endpoint{}, private.Problem("模型配置已变化，请重新选择模型。")
}

func (s *Store) Change(c Change) (Settings, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.read()
	if err != nil {
		return Settings{}, err
	}
	if c.Revision != db.Revision {
		return Settings{}, ErrConflict
	}
	i := -1
	for j, p := range db.Profiles {
		if p.ID == c.ID {
			i = j
		}
	}
	if c.ID != "" && i < 0 {
		return Settings{}, private.Problem("配置已删除，请重新打开设置。")
	}
	if c.Language != "" {
		if s.langs[c.Language] == "" {
			return Settings{}, private.Problem("请选择讲解语言。")
		}
		db.Language = c.Language
	}
	if c.Nearby != nil {
		db.Nearby = *c.Nearby
	}
	switch c.Action {
	case "save":
		x := stored{Profile: c.Profile, Key: c.Key}
		x.Name = strings.TrimSpace(x.Name)
		x.Base = strings.TrimRight(strings.TrimSpace(x.Base), "/")
		x.Version = private.Token(10)
		if x.Effort == "" {
			x.Effort = "none"
		}
		if i < 0 {
			if len(db.Profiles) >= 24 {
				return Settings{}, private.Problem("最多保存 24 个配置。")
			}
			x.ID = private.Token(10)
		} else {
			old := db.Profiles[i]
			if !x.KeyFile && x.Key == "" && !c.ClearKey && old.Key != "" {
				if old.Provider != x.Provider || old.Base != x.Base {
					return Settings{}, private.Problem("接口已变更。请重新输入密钥，或勾选清除密钥。")
				}
				x.Key = old.Key
			}
			if old.Provider == x.Provider && old.Base == x.Base && old.Key == x.Key && old.KeyFile == x.KeyFile && old.Model == x.Model && old.Effort == x.Effort {
				x.Version = old.Version
			}
		}
		if err = s.validate(x); err != nil {
			return Settings{}, err
		}
		if _, err = s.credential(x); err != nil {
			return Settings{}, err
		}
		if i < 0 {
			db.Profiles = append(db.Profiles, x)
		} else {
			db.Profiles[i] = x
		}
		if c.Activate == nil || *c.Activate || (i < 0 && len(db.Profiles) == 1) {
			db.Active = x.ID
		}
		if c.Second != nil {
			if *c.Second && db.Active != x.ID {
				db.Second = x.ID
			} else if db.Second == x.ID {
				db.Second = ""
			}
		}
	case "delete":
		if i < 0 {
			return Settings{}, private.Problem("请选择要删除的模型。")
		}
		db.Profiles = append(db.Profiles[:i], db.Profiles[i+1:]...)
		if db.Active == c.ID {
			db.Active = ""
		}
		if db.Second == c.ID {
			db.Second = ""
		}
	case "prefer":
		if i >= 0 {
			db.Active = c.ID
		}
		if c.Comparison != nil {
			found := *c.Comparison == ""
			for _, p := range db.Profiles {
				if p.ID == *c.Comparison {
					found = true
					break
				}
			}
			if !found || *c.Comparison != "" && *c.Comparison == db.Active {
				return Settings{}, private.Problem("请另选一个对照模型。")
			}
			db.Second = *c.Comparison
		} else if db.Second == db.Active {
			db.Second = ""
		}
	default:
		return Settings{}, private.Problem("请选择有效的操作。")
	}
	if db.Active == "" || db.Active == db.Second {
		db.Second = ""
	}
	db.Revision = private.Token(12)
	if err = private.Save(s.file, db); err != nil {
		return Settings{}, err
	}
	if st, err := os.Lstat(s.file); err == nil && st.Mode().IsRegular() {
		s.cached = db
		s.cached.Profiles = append([]stored(nil), db.Profiles...)
		s.cachedMtime = st.ModTime().UnixNano()
		s.cachedSize = st.Size()
		s.cachedMode = st.Mode()
		s.cachedValid = true
	} else {
		s.cachedValid = false
	}
	return s.view(db), nil
}
