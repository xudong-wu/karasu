package library

import (
	"context"
	"io"
	"os"

	"karasu/internal/private"
)

// WriteVideo stages the original from an upload or a watched directory.
// Limit each read, respect shutdown, and sync before the lesson is published.
func WriteVideo(ctx context.Context, path string, src io.Reader, limit int64) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	n, err := io.CopyBuffer(f, io.LimitReader(cancellable{ctx, src}, limit+1), make([]byte, 256<<10))
	if err == nil && (n <= 0 || n > limit) {
		err = private.Problem("视频为空或超过导入上限。")
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	return closeErr
}

type cancellable struct {
	ctx context.Context
	r   io.Reader
}

func (c cancellable) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}
