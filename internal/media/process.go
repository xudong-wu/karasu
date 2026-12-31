package media

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"karasu/internal/config"
	"karasu/internal/diagnostics"
	"karasu/internal/inference"
	"karasu/internal/library"
	"karasu/internal/private"
	"karasu/internal/transport"
	"karasu/worker"
)

const unavailable = private.Problem("无法连接已配置的处理机或缺少视频依赖。文件已保留，可稍后重试。")
const processing = private.Problem("未能处理此视频。请检查格式和 OCR 依赖后重试。")

type Processor struct {
	Inference      *inference.Router
	Workers        []config.Worker
	Logs           *diagnostics.Log
	YouTubeProxy   string
	YouTubeCookies *config.YouTubeCookies
}

func (p Processor) Process(ctx context.Context, j library.Job, out string, report func(string)) (library.Result, error) {
	var result library.Result
	if j.Limits == (config.Limits{}) {
		j.Limits = config.Defaults()
	}
	if j.Settings == (config.Recognition{}) {
		j.Settings = config.Standard()
	}
	if err := j.Limits.Validate(); err != nil {
		return result, err
	}
	if err := j.Settings.Validate(); err != nil {
		return result, err
	}
	title := ""
	path := source(j.Dir)
	if path == "" && j.URL != "" {
		var err error
		download := j
		download.Dir = out
		title, err = p.download(ctx, download, report)
		if err != nil {
			return result, err
		}
		// Publish the video last. Interrupted downloads and incomplete
		// merged streams stay inside the disposable job directory.
		src := source(out)
		if src == "" {
			return result, diagnostics.Failure{Kind: diagnostics.DownloadFailed}
		}
		if fi, err := os.Lstat(src); err != nil || fi.Size() > j.Limits.Bytes() {
			return result, diagnostics.Failure{Kind: diagnostics.TooLarge}
		}
		for _, item := range []struct {
			path  string
			limit int64
		}{
			{subtitle(out), 8 << 20},
			{firstFile(out, "*.json3"), 32 << 20},
			{src, j.Limits.Bytes()},
		} {
			if item.path == "" {
				continue
			}
			if err = ctx.Err(); err != nil {
				return result, err
			}
			if item.path != src {
				// Skip oversized optional online subtitles instead of failing the video import.
				if fi, err := os.Lstat(item.path); err != nil || !fi.Mode().IsRegular() || fi.Size() <= 0 || fi.Size() > item.limit {
					continue
				}
			}
			if err = os.Rename(item.path, filepath.Join(j.Dir, filepath.Base(item.path))); err != nil {
				return result, err
			}
		}
		path = source(j.Dir)
	}
	if path == "" {
		return result, diagnostics.Failure{Kind: diagnostics.DownloadFailed}
	}
	p.Logs.Record(diagnostics.Processing, j.ID, time.Time{})
	// Fall through only if a worker could not start. A malformed video does
	// not justify sending it to additional machines.
	for _, w := range p.Workers {
		if ctx.Err() != nil {
			return result, ctx.Err()
		}
		report("正在连接视频处理进程")
		r, err := p.run(ctx, w, j, path, out, report)
		if errors.Is(err, unavailable) {
			continue
		}
		r.Title = title
		if err == nil {
			switch r.Speech {
			case "ready":
				p.Logs.Record(diagnostics.Speech, j.ID, time.Time{})
			case "empty":
				p.Logs.Record(diagnostics.SpeechEmpty, j.ID, time.Time{})
			case "failed":
				p.Logs.Record(diagnostics.SpeechFailed, j.ID, time.Time{})
			}
			if r.Recovered {
				p.Logs.Record(diagnostics.Recovered, j.ID, time.Time{})
			}
			if r.Adaptive {
				p.Logs.Record(diagnostics.Adaptive, j.ID, time.Time{})
			}
			if len(r.Regions) > 1 {
				p.Logs.Record(diagnostics.MultiRegion, j.ID, time.Time{})
			}
			if len(r.Box) > 0 {
				p.Logs.Record(diagnostics.Region, j.ID, time.Time{})
			}
			if r.Sparse {
				p.Logs.Record(diagnostics.Sparse, j.ID, time.Time{})
			}
		}
		return r, err
	}
	return result, diagnostics.Failure{Kind: diagnostics.Worker}
}

type event struct {
	Infer     string  `json:"infer,omitempty"`
	Threshold float64 `json:"threshold,omitempty"`
	Ready     bool    `json:"ready"`
	Linked    bool    `json:"linked"`
	OCR       bool    `json:"ocr"`
	Progress  string  `json:"progress"`
	File      string  `json:"file"`
	Size      int64   `json:"size"`
	Error     string  `json:"error"`
	Done      bool    `json:"done"`
}

func readFrame(r *bufio.Reader) (event, error) {
	var e event
	b, err := r.ReadSlice('\n')
	if err != nil || len(b) > 8192 || json.Unmarshal(b, &e) != nil {
		return e, processing
	}
	return e, nil
}

func send(w io.Writer, name string, n int64, from io.Reader, buf []byte) error {
	if err := json.NewEncoder(w).Encode(event{File: name, Size: n}); err != nil {
		return err
	}
	copied, err := io.CopyBuffer(w, io.LimitReader(from, n), buf)
	if err != nil {
		return err
	}
	if copied != n {
		return io.ErrUnexpectedEOF
	}
	return nil
}
func sendFile(w io.Writer, path, name string, maxSize int64, buf []byte) error {
	if path == "" {
		return nil
	}
	f, actual, err := private.OpenRegular(path, maxSize, false)
	if err != nil {
		return processing
	}
	defer f.Close()
	if actual.Size() <= 0 {
		return processing
	}
	return send(w, name, actual.Size(), f, buf)
}
func sendJob(in io.Writer, j library.Job, src string, ocr, linked bool) error {
	buf := make([]byte, 256<<10)
	scripts := map[string]string{"worker.py": worker.Media, "captions.py": worker.Captions,
		"job.py": worker.Job, "speech.py": worker.Speech, "inference.py": worker.Inference, "fusion.py": worker.Fusion}
	for name, text := range scripts {
		if err := send(in, name, int64(len(text)), strings.NewReader(text), buf); err != nil {
			return err
		}
	}
	if !linked {
		if err := sendFile(in, src, "video", j.Limits.Bytes(), buf); err != nil {
			return err
		}
	}
	if err := sendFile(in, subtitle(j.Dir), "manual.srt", 8<<20, buf); err != nil {
		return err
	}
	if err := sendFile(in, firstFile(j.Dir, "*.json3"), "timings.json3", 32<<20, buf); err != nil {
		return err
	}
	if j.Prepared {
		if err := sendFile(in, firstFile(j.Dir, "peaks.json"), "peaks.json", 4<<20, buf); err != nil {
			return err
		}
	}
	return json.NewEncoder(in).Encode(map[string]any{"run": true, "settings": j.Settings, "limits": j.Limits, "box": j.Box, "regions": j.Regions, "bright": j.Bright,
		"mode": j.Mode, "prepared": j.Prepared, "hasTracks": j.HasTracks, "ext": filepath.Ext(src), "ocr": ocr})
}

func (p Processor) run(parent context.Context, w config.Worker, j library.Job, src, out string, report func(string)) (library.Result, error) {
	var empty library.Result
	fi, err := os.Lstat(src)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() <= 0 {
		return empty, processing
	}
	if fi.Size() > j.Limits.Bytes() {
		return empty, diagnostics.Failure{Kind: diagnostics.TooLarge}
	}
	ctx, cancel := context.WithTimeout(parent, time.Duration(j.Limits.Timeout)*time.Minute)
	defer cancel()
	var cmd *exec.Cmd
	if w.Host != "" {
		// Host and executable were validated at startup. Use a fresh SSH process.
		line := transport.Quote(w.Python) + " -I -B -u -c " + transport.Quote(worker.Bootstrap)
		cmd = exec.CommandContext(ctx, "ssh", append(transport.SSHArgs(), "--", w.Host, line)...)
		cmd.Env = transport.SSHEnv()
	} else {
		python := w.Python
		if python == "" {
			python = "python3"
		}
		cmd = exec.CommandContext(ctx, python, "-I", "-B", "-u", "-c", worker.Bootstrap)
		// Keep multi-gigabyte jobs on the configured data volume. The
		// container's small /tmp is reserved for transient system files.
		cmd.Env = []string{"KARASU_VIDEO_INPUT=" + src, "HOME=" + os.Getenv("HOME"), "PATH=" + os.Getenv("PATH"), "LANG=C.UTF-8", "TMPDIR=" + out, "OMP_NUM_THREADS=" + strconv.Itoa(j.Limits.Threads), "OPENBLAS_NUM_THREADS=1", "HF_HUB_OFFLINE=1", "TOKENIZERS_PARALLELISM=false"}
	}
	ownGroup(cmd)
	cmd.WaitDelay = 2 * time.Second
	in, err := cmd.StdinPipe()
	if err != nil {
		return empty, unavailable
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return empty, unavailable
	}
	if err = cmd.Start(); err != nil {
		return empty, unavailable
	}
	complete := false
	defer func() {
		if !complete {
			in.Close()
			cancel()
			_ = cmd.Wait()
		}
	}()
	startTimeout := time.AfterFunc(15*time.Second, cancel)
	reader := bufio.NewReaderSize(stdout, 64<<10)
	hello, err := readFrame(reader)
	if !startTimeout.Stop() || ctx.Err() != nil {
		return empty, unavailable
	}
	if err != nil || !hello.Ready || w.OCR && !hello.OCR && j.Mode == "ocr" {
		return empty, unavailable
	}
	if w.Host != "" {
		report("正在通过 SSH 临时传送视频")
	} else {
		report("正在准备本机处理")
	}
	if err = sendJob(in, j, src, w.OCR && hello.OCR, w.Host == "" && hello.Linked); err != nil {
		return empty, processing
	}
	// Enforce the selected mode before forwarding any media. A decoder
	// cannot initiate a second kind of upload on a single-task job.
	bridge := inferenceBridge{
		ctx: ctx, session: p.Inference.Session(j.Settings), output: in, report: report, logs: p.Logs, lesson: j.ID,
		speech: j.Mode == "speech" || j.Mode == "combined" || j.Mode == "auto",
		ocr:    w.OCR && hello.OCR && (j.Mode == "ocr" || j.Mode == "combined" || j.Mode == "auto" && j.Settings.Language == "ja"),
	}
	result, err := receive(reader, src, out, j, &bridge, report)
	if err != nil {
		return empty, err
	}
	in.Close()
	complete = true
	if err = cmd.Wait(); err != nil {
		return empty, processing
	}
	return result, nil
}

func receive(reader *bufio.Reader, src, out string, j library.Job, bridge *inferenceBridge, report func(string)) (library.Result, error) {
	var r library.Result
	limits := map[string]int64{"result.json": 32 << 20, "screens.json": 32 << 20, "peaks.json": 4 << 20, "play.mp4": j.Limits.Bytes(), "voice.mp3": int64(j.Limits.Seconds())*12000 + (1 << 20)}
	files := map[string]string{}
	copyBuf := make([]byte, 256<<10)
	for {
		e, err := readFrame(reader)
		if err != nil || e.Error != "" {
			return r, processing
		}
		if e.Infer != "" {
			if err = bridge.exchange(reader, e); err != nil {
				return r, err
			}
			continue
		}
		if e.Done {
			break
		}
		if e.Progress != "" {
			report(private.Head(e.Progress, 90))
			continue
		}
		if e.Size <= 0 || e.Size > limits[e.File] || files[e.File] != "" {
			return r, processing
		}
		path := filepath.Join(out, e.File)
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return r, err
		}
		copied, err := io.CopyBuffer(f, io.LimitReader(reader, e.Size), copyBuf)
		syncErr := f.Sync()
		closeErr := f.Close()
		if err != nil || syncErr != nil || closeErr != nil || copied != e.Size {
			return r, processing
		}
		files[e.File] = path
	}
	return validateResult(files, src, j)
}

func validateResult(files map[string]string, src string, j library.Job) (library.Result, error) {
	var r library.Result
	var data struct {
		Regions     [][]float64           `json:"regions"`
		Adaptive    bool                  `json:"adaptive"`
		Speech      string                `json:"speech"`
		Sparse      bool                  `json:"sparse"`
		Box         []float64             `json:"region"`
		Duration    float64               `json:"duration"`
		Convert     bool                  `json:"convert"`
		Audio       bool                  `json:"audio"`
		Message     string                `json:"message"`
		NeedsReview bool                  `json:"needsReview"`
		Tracks      []library.ResultTrack `json:"tracks"`
	}
	if private.Load(files["result.json"], &data) != nil || math.IsNaN(data.Duration) || data.Duration <= 0 || data.Duration > j.Limits.Seconds() || len(data.Tracks) > 3 || (data.Box != nil && !library.ValidBox(data.Box)) {
		return r, processing
	}
	delete(files, "result.json")
	if len(data.Regions) > j.Settings.Regions {
		return r, processing
	}
	for _, region := range data.Regions {
		if !library.ValidBox(region) {
			return r, processing
		}
	}
	var recovered bool
	for _, track := range data.Tracks {
		if len(track.Rows) > 50000 || len(track.Rows) == 0 || utf8.RuneCountInString(track.Name) > 40 {
			return r, processing
		}
		for _, row := range track.Rows {
			if row.Recovered {
				recovered = true
			}
			if row.Box != nil && !library.ValidBox(row.Box) ||
				row.Frame != nil && (*row.Frame < 0 || *row.Frame > data.Duration+.01) ||
				row.Score != nil && (*row.Score < 0 || *row.Score > 1) ||
				row.Start < 0 || row.Start >= row.End || row.End > data.Duration+.01 || row.Text == "" || utf8.RuneCountInString(row.Text) > 4000 {
				return r, processing
			}
		}
	}
	r = library.Result{Duration: data.Duration, Audio: data.Audio, Message: private.Head(data.Message, 160), NeedsReview: data.NeedsReview,
		File: filepath.Base(src), Tracks: data.Tracks, Assets: files,
		Speech: data.Speech, Sparse: data.Sparse, Box: data.Box, Regions: data.Regions, Adaptive: data.Adaptive, Recovered: recovered}
	if data.Convert {
		r.File = "play.mp4"
	}
	for _, name := range []string{"voice.mp3", "peaks.json", "play.mp4"} {
		expected := !j.Prepared && ((name == "play.mp4" && data.Convert) || (name != "play.mp4" && data.Audio))
		if expected != (files[name] != "") {
			return library.Result{}, processing
		}
	}
	if mp3 := files["voice.mp3"]; mp3 != "" {
		info, err := os.Stat(mp3)
		if err != nil || info.Size() == 0 || info.Size()%288 != 0 {
			return library.Result{}, processing
		}
	}
	if screens := files["screens.json"]; screens != "" {
		var cues []library.ScreenHint
		if private.Load(screens, &cues) != nil || len(cues) > 50000 {
			return library.Result{}, processing
		}
		for _, c := range cues {
			if math.IsNaN(c.Start+c.End) || math.IsInf(c.Start+c.End, 0) || c.Start < 0 || c.End < c.Start || c.End > data.Duration+.01 || len(c.Lines) > 64 {
				return library.Result{}, processing
			}
		}
	}
	return r, nil
}
