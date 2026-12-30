package library

import (
	"context"
	"math"
	"os"
	"path/filepath"
	"time"

	"karasu/internal/caption"
	"karasu/internal/config"
	"karasu/internal/diagnostics"
	"karasu/internal/private"
)

// Job includes only the inputs needed by a processor. Neither AI credentials
// nor Anki state are available through this interface.
type Job struct {
	Regions            [][]float64
	RunID              string
	Settings           config.Recognition
	Limits             config.Limits
	ID, Dir, URL, Mode string
	Box                []float64
	Bright             bool
	Prepared           bool
	HasTracks          bool
}
type Result struct {
	Regions     [][]float64
	Adaptive    bool
	Recovered   bool
	Title       string
	Box         []float64
	Speech      string
	Sparse      bool
	Duration    float64
	File        string
	Audio       bool
	Assets      map[string]string
	Tracks      []ResultTrack
	Message     string
	NeedsReview bool
}
type ResultTrack struct {
	Name string        `json:"name"`
	Rows []caption.Row `json:"rows"`
}
type Processor interface {
	Process(context.Context, Job, string, func(string)) (Result, error)
}

// Save the requested crop independently of published tracks. Cancelling a
// rescan leaves their original proof frames intact, even through a restart.
type scanRequest struct {
	Mode   string    `json:"mode"`
	Box    []float64 `json:"box,omitempty"`
	Bright bool      `json:"bright"`
}

func (s *Store) job(e entry) Job {
	prefs := s.options.Current()
	if e.Recognition != nil {
		prefs = *e.Recognition
	}
	j := Job{ID: e.ID, RunID: e.JobID, Settings: prefs, Limits: s.limits, Dir: s.folder(e.ID), Mode: e.Mode, Box: e.Box, Bright: e.Bright == nil || *e.Bright, Prepared: e.File != "", HasTracks: len(e.Tracks) > 0}
	if !e.Loaded {
		j.URL = e.URL
	}
	if q := e.Rescan; q != nil {
		j.Mode, j.Box, j.Bright = q.Mode, q.Box, q.Bright
	}
	if !ValidBox(j.Box) || j.Mode != "ocr" {
		j.Box = []float64{0, float64(prefs.Top) / 100, 1, float64(prefs.Bottom) / 100}
	}
	if j.Mode != "ocr" && prefs.Reuse && j.Prepared && e.RegionSamples == prefs.MinSamples && e.RegionLimit == prefs.Regions && len(e.Regions) <= prefs.Regions {
		for _, box := range e.Regions {
			if ValidBox(box) {
				j.Regions = append(j.Regions, box)
			}
		}
	}
	return j
}

func ValidBox(box []float64) bool {
	return len(box) == 4 && box[0] >= 0 && box[1] >= 0 && box[2] <= 1 && box[3] <= 1 &&
		box[2]-box[0] >= .1 && box[3]-box[1] >= .04
}

const QueueAtCapacity = private.Problem("处理队列已满，请等待任务完成或取消排队中的任务。")

func (s *Store) Retry(id, mode string, box []float64, bright *bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return closed
	}
	e, err := s.read(id)
	if err != nil {
		return err
	}
	if s.process == nil || e.Mode == "subtitles" {
		return private.Problem("没有可处理的视频或未配置处理方式。")
	}
	if e.State == "working" {
		return Working
	}
	if s.queueFull() {
		return QueueAtCapacity
	}
	j := s.job(e)
	if mode != "" {
		if (mode != "speech" && mode != "combined") || !e.Audio || !j.Prepared || len(box) != 0 || bright != nil {
			return private.Problem("请选择有声音的视频进行语音识别。")
		}
		j.Mode, j.Box, j.Bright = mode, nil, true
	} else if len(box) == 0 && bright != nil {
		return private.Problem("亮度选项仅用于画面字幕框选。")
	}
	if len(box) > 0 {
		if !ValidBox(box) {
			return private.Problem("请在画面内框选更大的字幕区域。")
		}
		j.Mode = "ocr"
		j.Box = box
		if bright != nil {
			j.Bright = *bright
		}
	}
	if mode != "" || len(box) > 0 {
		e.Rescan = &scanRequest{Mode: j.Mode, Box: j.Box, Bright: j.Bright}
	}
	s.enqueue(&e)
	if err = s.saveMeta(e, false); err != nil {
		return err
	}
	s.logs.Record(diagnostics.Retried, id, time.Time{})
	s.signal()
	return nil
}

func (s *Store) commit(j Job, r Result) error {
	e, err := s.read(j.ID)
	if err != nil {
		return err
	}
	if !sourcePattern.MatchString(r.File) || math.IsNaN(r.Duration) || !(r.Duration > 0 && r.Duration <= s.limits.Seconds()) {
		return private.Problem("视频数据无效。")
	}
	// Validate every asset name and track count/content before mutating j.Dir.
	for name := range r.Assets {
		switch name {
		case "play.mp4", "voice.mp3", "peaks.json", "screens.json":
		default:
			return private.Problem("处理结果无效。")
		}
	}
	if len(e.Tracks)+len(r.Tracks) > 512 {
		return private.Problem("此课程的字幕版本已达上限。")
	}
	for _, track := range r.Tracks {
		if len(track.Rows) == 0 {
			return private.Problem("没有找到可用的字幕。")
		}
	}
	for name, src := range r.Assets {
		if err = os.Rename(src, filepath.Join(j.Dir, name)); err != nil {
			return err
		}
	}
	if r.Title != "" {
		e.Title = sanitizeTitle(r.Title, e.Title)
	}
	e.URL = ""
	e.Loaded = true
	e.File = r.File
	e.Duration = r.Duration
	e.Audio = r.Audio
	if ValidBox(e.Box) {
		for i := range e.Tracks {
			if len(e.Tracks[i].Box) == 0 {
				e.Tracks[i].Box = e.Box
			}
		}
	}
	e.Mode, e.Rescan = j.Mode, nil
	// Speech-only jobs never inspect frames. Preserve the previous crop,
	// brightness and cached regions for the next OCR pass.
	if j.Mode != "speech" {
		e.Box = j.Box
		e.Bright = &j.Bright
	}
	if ValidBox(r.Box) {
		e.Box = r.Box
		e.Regions = r.Regions
		e.RegionSamples, e.RegionLimit = j.Settings.MinSamples, j.Settings.Regions
	} else if (j.Mode == "auto" || j.Mode == "combined") && j.Settings.Language == "ja" {
		// Failed fresh discovery must not revive a stale region next time.
		e.Regions, e.RegionSamples, e.RegionLimit = nil, 0, 0
	}
	for _, track := range r.Tracks {
		if err = addTrack(j.Dir, &e, track.Rows, track.Name, ""); err != nil {
			return err
		}
		hasOCR := j.Mode == "ocr"
		if !hasOCR {
			for _, row := range track.Rows {
				if row.Frame != nil || len(row.Box) > 0 {
					hasOCR = true
					break
				}
			}
		}
		if hasOCR {
			e.Tracks[len(e.Tracks)-1].Box = e.Box
		}
	}
	endJob(&e)
	e.State = "ready"
	e.Message = r.Message
	if r.NeedsReview || len(e.Tracks) == 0 {
		e.State = "error"
		if e.Message == "" {
			e.Message = "未找到日语字幕。可框选识别区域或导入 SRT / VTT。"
		}
	}
	return s.save(e)
}
