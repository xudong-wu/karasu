package config

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"karasu/internal/private"
)

// Limits are set by the operator, never by a browser or a subtitle file.
type Limits struct {
	Uploads           int    `json:"uploads"`
	Workers           int    `json:"workers"`
	Queue             int    `json:"queue"`
	Retries           int    `json:"retries"`
	Delay             int    `json:"retrySeconds"`
	MaxMiB            int    `json:"maxMiB"`
	MaxMinutes        int    `json:"maxMinutes"`
	Timeout           int    `json:"timeoutMinutes"`
	Transfer          int    `json:"transferMinutes"`
	Threads           int    `json:"threads"`
	Device            string `json:"device"` // Speech device, kept for older clients.
	OCRDevice         string `json:"ocrDevice"`
	SpeechThreads     int    `json:"speechThreads"`
	OCRThreads        int    `json:"ocrThreads"`
	SpeechConcurrency int    `json:"speechConcurrency"`
	OCRConcurrency    int    `json:"ocrConcurrency"`
	SpeechRequests    int    `json:"speechRequests"`
	OCRRequests       int    `json:"ocrRequests"`
	route             string
}

func Defaults() Limits {
	return Limits{Uploads: 2, Workers: 1, Queue: 12, Retries: 2, Delay: 10, MaxMiB: 4096, MaxMinutes: 240, Timeout: 240, Transfer: 120, Threads: 6, Device: "cpu", OCRDevice: "cpu", SpeechThreads: 6, OCRThreads: 6, SpeechConcurrency: 1, OCRConcurrency: 1, SpeechRequests: 64, OCRRequests: 256}
}

func (l Limits) TransferTimeout() time.Duration { return time.Duration(l.Transfer) * time.Minute }
func (l Limits) Bytes() int64                   { return int64(l.MaxMiB) << 20 }
func (l Limits) Seconds() float64               { return float64(l.MaxMinutes) * 60 }

type field struct {
	name      string
	ptr       *int
	low, high int
}

func (l *Limits) fields() []field {
	return []field{
		{"KARASU_SPEECH_THREADS", &l.SpeechThreads, 1, 64},
		{"KARASU_OCR_THREADS", &l.OCRThreads, 1, 64},
		{"KARASU_SPEECH_CONCURRENCY", &l.SpeechConcurrency, 1, 16},
		{"KARASU_OCR_CONCURRENCY", &l.OCRConcurrency, 1, 16},
		{"KARASU_SPEECH_MAX_REQUESTS", &l.SpeechRequests, 1, 10000},
		{"KARASU_OCR_MAX_REQUESTS", &l.OCRRequests, 1, 100000},
		{"KARASU_WORKERS", &l.Workers, 1, 16},
		{"KARASU_UPLOADS", &l.Uploads, 1, 16},
		{"KARASU_QUEUE_SIZE", &l.Queue, 1, 10000},
		{"KARASU_RETRIES", &l.Retries, 0, 6},
		{"KARASU_RETRY_SECONDS", &l.Delay, 1, 3600},
		{"KARASU_MAX_VIDEO_MIB", &l.MaxMiB, 1, 32768},
		{"KARASU_MAX_VIDEO_MINUTES", &l.MaxMinutes, 1, 720},
		{"KARASU_TIMEOUT_MINUTES", &l.Timeout, 1, 1440},
		{"KARASU_TRANSFER_MINUTES", &l.Transfer, 1, 1440},
		{"KARASU_THREADS", &l.Threads, 1, 64},
	}
}
func (l Limits) Validate() error {
	for _, f := range l.fields() {
		if *f.ptr < f.low || *f.ptr > f.high {
			return private.Problem(fmt.Sprintf("%s 需要 %d 至 %d 的整数。", f.name, f.low, f.high))
		}
	}
	for _, device := range []string{l.Device, l.OCRDevice} {
		if device != "cpu" && device != "cuda" && device != "remote" {
			return private.Problem("请检查语音和画面识别设备。")
		}
	}
	return nil
}
func Resources() (Limits, error) {
	l := Defaults()
	for _, f := range l.fields() {
		if raw := os.Getenv(f.name); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil {
				return l, private.Problem("请检查 " + f.name + " 的数值。")
			}
			*f.ptr = n
		}
	}
	if os.Getenv("KARASU_SPEECH_THREADS") == "" {
		l.SpeechThreads = l.Threads
	}
	if os.Getenv("KARASU_OCR_THREADS") == "" {
		l.OCRThreads = l.Threads
	}
	var routes []string
	for _, task := range []struct {
		name   string
		device *string
	}{{"SPEECH", &l.Device}, {"OCR", &l.OCRDevice}} {
		prefix := "KARASU_" + task.name + "_"
		device := os.Getenv(prefix + "DEVICE")
		if device == "" && task.name == "SPEECH" {
			device = os.Getenv("KARASU_DEVICE")
		}
		if device == "" {
			device = "cpu"
		}
		if device != "cpu" && device != "cuda" {
			return l, private.Problem(prefix + "DEVICE 仅支持 cpu 或 cuda。")
		}
		if url := os.Getenv(prefix + "URL"); url != "" {
			device = "remote"
			routes = append(routes, task.name, url, os.Getenv(prefix+"MODEL"), os.Getenv(prefix+"PROVIDER"))
		}
		*task.device = device
	}
	// Never resume an offline upload against a newly configured external
	// endpoint. The queue stores a route fingerprint, never an address or key.
	if len(routes) > 0 {
		l.route = fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(routes, "\x00"))))
	}
	return l, l.Validate()
}

func (l Limits) Route() string { return l.route }

// Recognition is copied into each job. Mid-import settings changes cannot
// mix recognition methods across chunks or a container restart.
type Recognition struct {
	ScreenGaps  bool    `json:"screenGaps"`
	Recover     bool    `json:"recoverGaps"`
	Reuse       bool    `json:"reuseRegions"`
	Top         int     `json:"fallbackTop"`
	Bottom      int     `json:"fallbackBottom"`
	Provider    string  `json:"provider"`
	Model       string  `json:"model"`
	Language    string  `json:"language"`
	Sensitivity string  `json:"sensitivity"`
	Threshold   float64 `json:"threshold"`
	Beam        int     `json:"beam"`
	Chunk       int     `json:"chunkSeconds"`
	FPS         int     `json:"fps"`
	Confidence  float64 `json:"confidence"`
	Similarity  float64 `json:"similarity"`
	Tolerance   float64 `json:"tolerance"`
	Gap         int     `json:"gapSeconds"`
	MinSamples  int     `json:"minSamples"`
	Regions     int     `json:"regions"`
}

func Standard() Recognition {
	return Recognition{Top: 71, Bottom: 98, Reuse: true, Recover: true, ScreenGaps: true, Provider: "whisper-cpp", Model: "builtin", Language: "ja", Sensitivity: "auto", Threshold: .40, Beam: 4, Chunk: 900, FPS: 5, Confidence: .88, Similarity: .72, Tolerance: 1.05, Gap: 60, MinSamples: 3, Regions: 3}
}

var modelName = regexp.MustCompile(`^[A-Za-z0-9][a-zA-Z0-9_.-]{0,95}$`)
var languages = []string{"ja", "auto", "en", "zh", "ko", "de", "fr", "es", "it", "pt", "ru", "vi", "id", "th"}

const StaleSettings = private.Problem("设置已更新，请刷新后重试。")
const invalidSettings = private.Problem("请检查识别设置、可用模型及参数范围。")

// Range is also returned to the web form so its input constraints cannot
// drift away from the values accepted by the server.
type Range struct {
	Field string  `json:"field"`
	Min   float64 `json:"min"`
	Max   float64 `json:"max"`
	Step  float64 `json:"step"`
	value float64
}

func (r Recognition) ranges() []Range {
	return []Range{
		{"threshold", .1, .9, .01, r.Threshold},
		{"beam", 1, 8, 1, float64(r.Beam)},
		{"chunkSeconds", 30, 1800, 1, float64(r.Chunk)},
		{"fps", 1, 12, 1, float64(r.FPS)},
		{"minSamples", 2, 8, 1, float64(r.MinSamples)},
		{"regions", 1, 4, 1, float64(r.Regions)},
		{"fallbackTop", 0, 95, 1, float64(r.Top)},
		{"fallbackBottom", 5, 100, 1, float64(r.Bottom)},
		{"confidence", .6, 1, .01, r.Confidence},
		{"similarity", .5, 1, .01, r.Similarity},
		{"tolerance", .1, 3, .01, r.Tolerance},
		{"gapSeconds", 10, 600, 1, float64(r.Gap)},
	}
}
func (r Recognition) Validate() error {
	if r.Bottom-r.Top < 5 || !slices.Contains([]string{"whisper-cpp", "faster-whisper", "external"}, r.Provider) || (r.Provider == "external" && r.Model != "configured") || !modelName.MatchString(r.Model) || strings.Contains(r.Model, "..") ||
		!slices.Contains(languages, r.Language) || !slices.Contains([]string{"auto", "fixed"}, r.Sensitivity) {
		return invalidSettings
	}
	for _, f := range r.ranges() {
		if !(f.value >= f.Min && f.value <= f.Max) {
			return invalidSettings
		}
	}
	return nil
}

type Model struct {
	Provider string `json:"provider"`
	ID       string `json:"id"`
	Label    string `json:"label"`
}
type Settings struct {
	Ranges    []Range     `json:"ranges"`
	Limits    Limits      `json:"limits"`
	Current   Recognition `json:"current"`
	Default   Recognition `json:"default"`
	Available []Model     `json:"available"`
	Languages []string    `json:"languages"`
	Revision  uint64      `json:"revision"`
	Reset     bool        `json:"reset"`
}
type Processing struct {
	mu       sync.RWMutex
	path     string
	settings Settings
}

func (p *Processing) Current() Recognition {
	if p == nil {
		return Standard()
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.settings.Current
}
func (p *Processing) cloneLocked() Settings {
	s := p.settings
	s.Ranges = slices.Clone(s.Ranges)
	s.Available = slices.Clone(s.Available)
	s.Languages = slices.Clone(s.Languages)
	return s
}

func (p *Processing) Snapshot() Settings {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.cloneLocked()
}

func (p *Processing) permits(r Recognition) bool {
	if r.Validate() != nil {
		return false
	}
	for _, m := range p.settings.Available {
		if m.Provider == r.Provider && m.ID == r.Model {
			return true
		}
	}
	return false
}

func (p *Processing) Save(r Recognition, revision uint64) (Settings, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.settings.Revision != revision {
		return Settings{}, StaleSettings
	}
	if !p.permits(r) {
		return Settings{}, invalidSettings
	}
	if err := private.Save(p.path, r); err != nil {
		return Settings{}, err
	}
	p.settings.Current = r
	p.settings.Revision++
	p.settings.Reset = false
	return p.cloneLocked(), nil
}
func regular(path string) bool {
	fi, err := os.Lstat(path)
	return err == nil && fi.Mode().IsRegular() && fi.Size() > 0
}

func completeCT2(dir string) bool {
	// The adapter refuses a directory with symlinks, including optional files.
	// Apply the same rule here so the selector never offers such a model.
	files, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, item := range files {
		if item.Type()&os.ModeSymlink != 0 {
			return false
		}
	}
	for _, name := range []string{"model.bin", "config.json", "tokenizer.json"} {
		if !regular(filepath.Join(dir, name)) {
			return false
		}
	}
	return regular(filepath.Join(dir, "vocabulary.json")) || regular(filepath.Join(dir, "vocabulary.txt"))
}

// Only permit the baked-in model and named files immediately under a
// dedicated, operator-mounted, read-only model directory. No executable,
// arbitrary paths, network URLs or keys are accepted from the reader.
func discover(root string, faster bool, device string) []Model {
	var result []Model
	if device == "cpu" {
		result = append(result, Model{"whisper-cpp", "builtin", "Whisper large-v3-turbo · Q5"})
	}
	files, _ := os.ReadDir(root)
	for _, f := range files {
		id := f.Name()
		if id == "builtin" || !modelName.MatchString(id) || strings.Contains(id, "..") {
			continue
		}
		file := filepath.Join(root, id)
		if device == "cpu" && strings.HasSuffix(id, ".bin") && regular(file) {
			result = append(result, Model{"whisper-cpp", id, id})
		} else if faster && f.IsDir() && completeCT2(file) {
			result = append(result, Model{"faster-whisper", id, id})
		}
	}
	return result
}
func NewProcessing(data string, l Limits) (*Processing, error) {
	return openProcessing(data, l, "/models", l.Device == "cuda" || os.Getenv("KARASU_SPEECH_PROVIDER") == "faster-whisper")
}
func openProcessing(data string, l Limits, models string, faster bool) (*Processing, error) {
	if err := l.Validate(); err != nil {
		return nil, err
	}
	r := Standard()
	if l.Device == "cuda" {
		r.Provider = "faster-whisper"
	}
	for name, dst := range map[string]*string{"KARASU_SPEECH_PROVIDER": &r.Provider, "KARASU_SPEECH_MODEL": &r.Model, "KARASU_SPEECH_LANGUAGE": &r.Language} {
		if v := os.Getenv(name); v != "" {
			*dst = v
		}
	}
	var available []Model
	if l.Device == "remote" {
		r.Provider, r.Model = "external", "configured"
		available = []Model{{"external", "configured", "外部语音模型"}}
	} else {
		available = discover(models, faster, l.Device)
		// One engine image per task. A Faster Whisper service cannot load
		// GGML weights from the reader's saved model menu.
		available = slices.DeleteFunc(available, func(m Model) bool { return m.Provider != r.Provider })
	}
	p := &Processing{path: filepath.Join(data, "recognition.json"), settings: Settings{
		Limits: l, Default: r, Current: r, Languages: languages, Ranges: r.ranges(), Available: available, Revision: uint64(time.Now().UnixMilli())}}
	if !p.permits(r) {
		return nil, private.Problem("请检查 KARASU_SPEECH_PROVIDER、KARASU_SPEECH_MODEL、KARASU_SPEECH_LANGUAGE、设备及 /models 挂载。")
	}
	b, err := private.ReadRegular(p.path, 16384, true)
	if errors.Is(err, os.ErrNotExist) {
		return p, nil
	}
	if err != nil {
		return nil, err
	}
	if private.DecodeStrict(bytes.NewReader(b), &r) != nil || r.Validate() != nil {
		return nil, invalidSettings
	}
	// A model mount may have changed. Keep the reader accessible, signal
	// the fallback in settings and leave the saved file alone.
	if !p.permits(r) {
		r.Provider, r.Model = p.settings.Default.Provider, p.settings.Default.Model
		p.settings.Current = r
		p.settings.Reset = true
		return p, nil
	}
	p.settings.Current = r
	return p, nil
}
