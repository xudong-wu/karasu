//go:build !linux

package inbox

import "os"

const readFlags = os.O_RDONLY

func regular(st os.FileInfo) bool    { return st.Mode().IsRegular() }
func identity(st os.FileInfo) string { return "" }
func writerOpen(f *os.File) bool     { return false }
