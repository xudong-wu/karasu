// Package ai describes model profiles in data and translates a small, provider-
// neutral message interface to each supported wire protocol.
package ai

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"karasu/internal/private"
	"karasu/internal/transport"
)

//go:embed providers.json
var builtins []byte

type Object map[string]any

type Effort struct {
	Name   string `json:"name"`
	Params Object `json:"params,omitempty"`
}

type Provider struct {
	Name         string            `json:"name"`
	Format       string            `json:"format"`
	Base         string            `json:"base"`
	Suffix       string            `json:"suffix"`
	Auth         string            `json:"auth"`
	Fixed        bool              `json:"fixed,omitempty"`
	KeyRequired  bool              `json:"keyRequired,omitempty"`
	KeyFile      string            `json:"keyFile,omitempty"`
	Headers      map[string]string `json:"headers,omitempty"`
	Models       map[string]string `json:"models,omitempty"`
	DefaultModel string            `json:"defaultModel,omitempty"`
	Efforts      map[string]Effort `json:"efforts,omitempty"`
	Params       Object            `json:"params,omitempty"`
	Local        Object            `json:"local,omitempty"`
}

type Catalog map[string]Provider

var (
	idRE    = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,47}$`)
	modelRE = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_./:@+-]{0,159}$`)
	pathRE  = regexp.MustCompile(`^/[A-Za-z0-9._:/{}-]+(?:\?alt=sse)?$`)
	baseRE  = regexp.MustCompile(`^(https?|ssh)://[a-zA-Z0-9.:\[\]_-]+(?:/[a-zA-Z0-9_.~/-]*)?$`)
	fileRE  = regexp.MustCompile(`^[A-Za-z0-9_-]{1,60}\.key$`)
	keyRE   = regexp.MustCompile(`^[!-~]+$`)
)

func validText(value string, n int) bool {
	return strings.TrimSpace(value) != "" && utf8.RuneCountInString(value) <= n && strings.IndexFunc(value, func(r rune) bool { return !unicode.IsPrint(r) }) < 0
}

func validBase(base string) bool {
	if len(base) > 360 || !baseRE.MatchString(base) || strings.Contains(base, "..") || strings.HasSuffix(base, "/") {
		return false
	}
	u, err := url.Parse(base)
	if err != nil || u.Hostname() == "" || strings.HasSuffix(u.Host, ":") || u.User != nil {
		return false
	}
	if u.Port() != "" {
		port, e := strconv.Atoi(u.Port())
		if e != nil || port < 1 || port > 65535 {
			return false
		}
	}
	switch u.Scheme {
	case "http":
		return transport.Loopback(u.Hostname())
	case "ssh":
		return u.Port() != ""
	case "https":
		return true
	}
	return false
}

func validModel(s string) bool { return modelRE.MatchString(s) && !strings.Contains(s, "..") }

func (p Provider) valid() bool {
	if _, ok := formats[p.Format]; !ok || !validText(p.Name, 80) || !validBase(p.Base) || !pathRE.MatchString(p.Suffix) || strings.Contains(p.Suffix, "..") || strings.HasPrefix(p.Suffix, "//") {
		return false
	}
	if p.KeyFile != "" && (!p.Fixed || !fileRE.MatchString(p.KeyFile)) {
		return false
	}
	switch p.Auth {
	case "bearer", "x-api-key", "x-goog-api-key", "none":
	default:
		return false
	}
	if p.Auth == "none" && (p.KeyRequired || p.KeyFile != "") {
		return false
	}
	for k, v := range p.Headers {
		if !idRE.MatchString(strings.ToLower(k)) || !validText(v, 180) {
			return false
		}
		switch strings.ToLower(k) {
		case "authorization", "x-api-key", "x-goog-api-key", "cookie", "host", "content-length", "connection", "transfer-encoding", "proxy-authorization":
			return false
		}
	}
	for k, v := range p.Models {
		if !validModel(k) || !validText(v, 100) {
			return false
		}
	}
	if (len(p.Models) > 0 && p.Models[p.DefaultModel] == "") || (p.DefaultModel != "" && !validModel(p.DefaultModel)) {
		return false
	}
	for k, v := range p.Efforts {
		if !idRE.MatchString(k) || !validText(v.Name, 40) {
			return false
		}
	}
	if len(p.Efforts) > 0 && p.Efforts["none"].Name == "" {
		return false
	}
	return true
}

func LoadCatalog(dir string) (Catalog, error) {
	out := Catalog{}
	invalid := private.Problem("请检查 providers.json 的接口名称、路径和协议。")
	for i, name := range []string{"", filepath.Join(dir, "providers.json")} {
		data := builtins
		if name != "" {
			var err error
			data, err = private.ReadRegular(name, 1<<20, true)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return nil, err
			}
		}
		var specs Catalog
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.DisallowUnknownFields()
		if dec.Decode(&specs) != nil || dec.Decode(new(any)) != io.EOF {
			return nil, invalid
		}
		for id, p := range specs {
			// Operator additions cannot shadow an existing preset or redirect its key.
			if !idRE.MatchString(id) || !p.valid() || out[id].Name != "" || id == "constructor" {
				return nil, invalid
			}
			if i > 0 && p.KeyFile != "" && (p.KeyFile != id+".key" || id == "anki") {
				return nil, invalid
			}
			out[id] = p
		}
	}
	return out, nil
}

func (c Catalog) public(dir string) Object {
	result := Object{}
	for id, p := range c {
		efforts := map[string]string{}
		for k, e := range p.Efforts {
			efforts[k] = e.Name
		}
		file := false
		if p.KeyFile != "" {
			info, err := os.Lstat(filepath.Join(dir, p.KeyFile))
			file = err == nil && info.Mode().IsRegular()
		}
		result[id] = Object{"name": p.Name, "base": p.Base, "suffix": p.Suffix, "models": p.Models, "fixed": p.Fixed,
			"efforts": efforts, "defaultModel": p.DefaultModel, "hasFile": file, "keyRequired": p.KeyRequired, "supportsKey": p.Auth != "none"}
	}
	return result
}
