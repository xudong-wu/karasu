package inbox

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"karasu/internal/caption"
	"karasu/internal/library"
	"karasu/internal/private"
)

func (p input) matches(st os.FileInfo) bool {
	return st != nil && regular(st) && os.SameFile(st, p.info) && p.key == signature(p.name, st)
}

func (w *Watcher) importGroup(ctx context.Context, g batch) error {
	if err := w.check(g); err != nil {
		return err
	}
	dir, err := w.lib.Scratch()
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	in := library.Import{Dir: dir, Title: strings.TrimSpace(g.title), Mode: "subtitles"}
	// Validate the caption before spending time copying a large video.
	for _, video := range []bool{false, true} {
		for _, p := range g.parts {
			if p.video != video {
				continue
			}
			if err = w.stage(ctx, p, &in); err != nil {
				return err
			}
			in.Receipts = append(in.Receipts, p.key)
		}
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	// Recheck both the identities and the pairing. A sidecar or a download
	// marker may have arrived while a multi-gigabyte video was being copied.
	groups, err := w.groups(g.title)
	if err != nil {
		return err
	}
	if len(groups) != 1 || groups[0].waiting || len(groups[0].parts) != len(g.parts) {
		return changed
	}
	for i, p := range groups[0].parts {
		if !g.parts[i].matches(p.info) || g.parts[i].name != p.name {
			return changed
		}
	}
	id, err := w.lib.Import(in)
	if err != nil {
		return err
	}
	// The original bytes, receipt and metadata are now in the same lesson
	// folder, even when the video worker later needs a retry.
	err = w.lib.ConfirmIntake(id, func() error {
		var firstErr error
		for _, p := range g.parts {
			if err := w.consume(p); err != nil && firstErr == nil {
				firstErr = err
			}
		}
		return firstErr
	})
	if err != nil {
		return library.AlreadyReceived
	}
	return nil
}

func (w *Watcher) stage(ctx context.Context, p input, in *library.Import) error {
	f, err := w.dir.OpenFile(p.name, readFlags, 0)
	if errors.Is(err, os.ErrNotExist) {
		return changed
	}
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !p.matches(st) || writerOpen(f) {
		return changed
	}
	if p.video {
		in.Mode = "auto"
		err = library.WriteVideo(ctx, filepath.Join(in.Dir, "source"+p.ext), f, w.lib.Limits().Bytes())
	} else {
		in.Subtitles, err = io.ReadAll(io.LimitReader(f, caption.MaxBytes+1))
		if err == nil && int64(len(in.Subtitles)) != st.Size() {
			return changed
		}
		if err == nil {
			_, err = caption.Parse(in.Subtitles, 86400)
		}
		if err == nil {
			err = private.Write(filepath.Join(in.Dir, "sidecar"+p.ext), in.Subtitles)
		}
	}
	if err != nil {
		return err
	}
	after, err := f.Stat()
	if err != nil || !p.matches(after) || writerOpen(f) {
		return changed
	}
	return nil
}

// Claim the name before unlinking so a new file dropped under the same
// name cannot be removed by this transfer. The private, random holding name
// stays on the inbox filesystem even when the processed volume is separate.
func (w *Watcher) consume(p input) error {
	before, err := w.dir.Lstat(p.name)
	if err != nil || !p.matches(before) {
		return changed
	}
	tmp := ".karasu-" + private.Token(16)
	if err = w.dir.Rename(p.name, tmp); err != nil {
		return err
	}
	after, err := w.dir.Lstat(tmp)
	// Rename updates ctime. The file ID, size and mtime must still agree.
	clean := err == nil && regular(after) && os.SameFile(after, p.info) && after.Size() == p.info.Size() && after.ModTime().Equal(p.info.ModTime())
	if clean {
		f, err := w.dir.OpenFile(tmp, readFlags, 0)
		if err == nil {
			clean = !writerOpen(f)
			f.Close()
		} else {
			clean = false
		}
	}
	if !clean {
		// Never overwrite another arrival when returning a replaced file,
		// and never leave a user's replacement hidden behind a dot-prefixed name.
		if w.dir.Link(tmp, p.name) == nil {
			_ = w.dir.Remove(tmp)
		} else {
			_ = w.dir.Rename(tmp, p.name+".karasu-kept-"+private.Token(4))
		}
		return changed
	}
	return w.dir.Remove(tmp)
}
