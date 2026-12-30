package config

import (
	"os"
	"path/filepath"
	"strings"

	"karasu/internal/private"
)

// Folders are an operator setting. Only the media library can be relocated
// independently of the directory containing secrets and the desktop queue.
type Folders struct {
	Inbox     string
	Processed string
}

func MediaDirs(data string) (Folders, error) {
	f := Folders{Inbox: os.Getenv("KARASU_INBOX"), Processed: os.Getenv("KARASU_PROCESSED")}
	if f.Inbox == "" {
		f.Inbox = filepath.Join(data, "inbox")
	} else if f.Inbox == "off" {
		f.Inbox = ""
	}
	if f.Processed == "" {
		f.Processed = filepath.Join(data, "library")
	}
	bad := private.Problem("请为 KARASU_INBOX 和 KARASU_PROCESSED 设置独立的绝对路径，目录权限需为 0700。")
	cleanData := filepath.Clean(data)
	for _, p := range []*string{&f.Processed, &f.Inbox} {
		if *p == "" {
			continue
		}
		if !filepath.IsAbs(*p) {
			return Folders{}, bad
		}
		*p = filepath.Clean(*p)
		if filepath.Dir(*p) == *p || *p == cleanData {
			return Folders{}, bad
		}
	}
	// Reject lexical overlaps before creating directories on disk.
	if lexicalContains(f.Processed, cleanData) || lexicalContains(f.Inbox, cleanData) ||
		lexicalContains(f.Inbox, f.Processed) || lexicalContains(f.Processed, f.Inbox) {
		return Folders{}, bad
	}
	for _, p := range []*string{&f.Processed, &f.Inbox} {
		if *p == "" {
			continue
		}
		if err := private.Directory(*p); err != nil {
			return Folders{}, bad
		}
		resolved, err := filepath.EvalSymlinks(*p)
		if err != nil {
			return Folders{}, bad
		}
		*p = resolved
	}
	// Bind mounts can alias a directory even when their paths differ.
	if containsDir(f.Processed, data) || containsDir(f.Inbox, data) ||
		containsDir(f.Inbox, f.Processed) || containsDir(f.Processed, f.Inbox) {
		return Folders{}, bad
	}
	return f, nil
}

func lexicalContains(parent, child string) bool {
	if parent == "" || child == "" {
		return false
	}
	return child == parent || strings.HasPrefix(child, parent+string(filepath.Separator))
}

func containsDir(parent, child string) bool {
	if parent == "" || child == "" {
		return false
	}
	target, err := os.Stat(parent)
	if err != nil {
		return true
	}
	child, err = filepath.EvalSymlinks(child)
	if err != nil {
		return true
	}
	// The lexical test also works for directories with search-only ancestors.
	if child == parent || strings.HasPrefix(child, parent+string(filepath.Separator)) {
		return true
	}
	for {
		if st, err := os.Stat(child); err == nil && os.SameFile(target, st) {
			return true
		}
		next := filepath.Dir(child)
		if next == child {
			return false
		}
		child = next
	}
}
