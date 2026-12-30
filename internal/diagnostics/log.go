// Package diagnostics records only predefined events and bounded metadata.
// Neither error strings nor arbitrary subprocess output are log fields.
package diagnostics

import (
	"encoding/json"
	"errors"
	"io"
	"log"
	"regexp"
	"sync"
	"time"

	"karasu/internal/private"
)

const Limit = 200

type Kind struct{ code, area, level, text string }

type Event struct {
	Seq     uint64    `json:"seq"`
	At      time.Time `json:"at"`
	Area    string    `json:"area"`
	Level   string    `json:"level"`
	Code    string    `json:"code"`
	Message string    `json:"message"`
	Lesson  string    `json:"lesson,omitempty"`
	Millis  int64     `json:"ms,omitempty"`
	HTTP    int       `json:"http,omitempty"`
	Exit    int       `json:"exit,omitempty"`
}

// Failure carries safe details across the processor and library boundary.
// The reader receives only the catalog entry via private.Message.
type Failure struct {
	Kind Kind
	HTTP int
	Exit int
}

func (f Failure) Error() string { return f.Kind.text }
func (f Failure) Unwrap() error { return private.Problem(f.Kind.text) }

type Log struct {
	mu     sync.Mutex
	ring   [Limit]Event
	seq    uint64
	output *log.Logger
}

func New(out io.Writer) *Log {
	l := &Log{}
	if out != nil {
		l.output = log.New(out, "", 0)
	}
	return l
}

var lessonID = regexp.MustCompile(`^[a-f0-9]{12}$`)

func (l *Log) Record(k Kind, lesson string, start time.Time) {
	l.add(Failure{Kind: k}, lesson, start)
}

func (l *Log) Failed(err error, fallback Kind, lesson string, start time.Time) {
	var f Failure
	if !errors.As(err, &f) || f.Kind.code == "" {
		f = Failure{Kind: fallback}
	}
	l.add(f, lesson, start)
}

func (l *Log) add(f Failure, lesson string, start time.Time) {
	if l == nil || f.Kind.code == "" {
		return
	}
	k := f.Kind
	e := Event{Code: k.code, Area: k.area, Level: k.level, Message: k.text}
	if lessonID.MatchString(lesson) {
		e.Lesson = lesson
	}
	if f.HTTP >= 100 && f.HTTP <= 599 {
		e.HTTP = f.HTTP
	}
	if f.Exit >= 1 && f.Exit <= 255 {
		e.Exit = f.Exit
	}
	if !start.IsZero() {
		e.Millis = max(1, time.Since(start).Milliseconds())
	}
	l.mu.Lock()
	l.seq++
	e.Seq = l.seq
	e.At = time.Now().UTC()
	l.ring[(l.seq-1)%Limit] = e
	l.mu.Unlock()
	if l.output != nil {
		e.Lesson = "" // keep stable identifiers out of Docker's retained logs
		data, _ := json.Marshal(e)
		l.output.Print(string(data))
	}
}

// Snapshot returns a copy, newest first.
func (l *Log) Snapshot() []Event {
	if l == nil {
		return []Event{}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	items := make([]Event, min(l.seq, Limit))
	for i := range items {
		items[i] = l.ring[(l.seq-1-uint64(i))%Limit]
	}
	return items
}
