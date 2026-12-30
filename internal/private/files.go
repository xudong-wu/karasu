// Package private defines the boundary between personal state and shareable sources.
package private

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"unicode/utf8"
)

// Problem is the only error type safe to display in the reader. Never wrap
// upstream error bodies, subprocess output, user paths or secrets in one.
type Problem string

func (p Problem) Error() string { return string(p) }
func Message(err error) string {
	var p Problem
	if errors.As(err, &p) {
		return string(p)
	}
	return "操作未完成。请检查本机设置或稍后重试。"
}
func Token(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic("randomness unavailable")
	}
	return hex.EncodeToString(b)
}

func Directory(name string) error {
	if err := os.MkdirAll(name, 0700); err != nil {
		return err
	}
	st, err := os.Lstat(name)
	if err != nil {
		return err
	}
	if !st.IsDir() {
		return errors.New("invalid data directory")
	}
	if !isPrivatePerm(st.Mode()) {
		return Problem("数据目录仅限本人访问。请检查目录权限。")
	}
	return nil
}

// OpenRegular rejects symlinks and special files before opening them, then
// verifies the opened handle matches the inspected file. Personal settings and
// key files additionally require owner-only access.
func OpenRegular(name string, max int64, secret bool) (*os.File, os.FileInfo, error) {
	info, err := os.Lstat(name)
	if err != nil {
		return nil, nil, err
	}
	if !info.Mode().IsRegular() || (max >= 0 && info.Size() > max) || (secret && !isPrivatePerm(info.Mode())) {
		return nil, nil, Problem("请检查本地配置文件的大小、类型和权限。")
	}
	f, err := openRegularNoFollow(name)
	if err != nil {
		return nil, nil, err
	}
	actual, err := f.Stat()
	if err != nil || !os.SameFile(info, actual) {
		f.Close()
		return nil, nil, errors.New("file changed")
	}
	if !actual.Mode().IsRegular() || (max >= 0 && actual.Size() > max) || (secret && !isPrivatePerm(actual.Mode())) {
		f.Close()
		return nil, nil, Problem("请检查本地配置文件的大小、类型和权限。")
	}
	return f, actual, nil
}

// ReadRegular rejects symlinks and special files before opening them. Personal
// settings and key files additionally require owner-only access.
func ReadRegular(name string, max int64, secret bool) ([]byte, error) {
	f, actual, err := OpenRegular(name, max, secret)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	size := actual.Size()
	if size == 0 {
		return []byte{}, nil
	}
	// Preallocate exact file size (+1 to detect concurrent growth past max).
	buf := make([]byte, 0, size+1)
	for {
		if int64(len(buf)) > max {
			return nil, errors.New("cannot read file")
		}
		if len(buf) == cap(buf) {
			nextCap := cap(buf) * 2
			if int64(nextCap) > max+1 {
				nextCap = int(max + 1)
			}
			grown := make([]byte, len(buf), nextCap)
			copy(grown, buf)
			buf = grown
		}
		n, rerr := f.Read(buf[len(buf):cap(buf)])
		buf = buf[:len(buf)+n]
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return nil, errors.New("cannot read file")
		}
	}
	if int64(len(buf)) > max {
		return nil, errors.New("cannot read file")
	}
	return buf, nil
}

// DecodeStrict decodes a single JSON value while rejecting unknown fields and
// trailing tokens.
func DecodeStrict(r io.Reader, v any) error {
	dec := json.NewDecoder(r)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		if err == nil {
			return errors.New("trailing data")
		}
		return err
	}
	return nil
}

func Load(name string, v any) error {
	b, err := ReadRegular(name, 64<<20, false)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

func Save(name string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return Write(name, b)
}

func Write(name string, b []byte) error {
	dir := filepath.Dir(name)
	f, err := os.CreateTemp(dir, ".save-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err = os.Rename(tmp, name); err != nil {
		return err
	}
	return syncDir(dir)
}

func Head(s string, n int) string {
	if n <= 0 {
		return ""
	}
	if len(s) <= n {
		return s
	}
	count := 0
	for i := range s {
		if count == n {
			return s[:i]
		}
		count++
	}
	return s
}
func Tail(s string, n int) string {
	if n <= 0 {
		return ""
	}
	if len(s) <= n {
		return s
	}
	i := len(s)
	for count := 0; count < n && i > 0; count++ {
		_, size := utf8.DecodeLastRuneInString(s[:i])
		i -= size
	}
	return s[i:]
}
