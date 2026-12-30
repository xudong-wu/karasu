package media

import (
	"context"
	"encoding/json"
	"io"
	"strconv"
	"time"

	"karasu/internal/diagnostics"
	"karasu/internal/inference"
)

// A reader job has exactly one request in flight. The decoder can send media
// and an operation name, never a URL, authentication header or model path.
type inferenceBridge struct {
	ctx         context.Context
	session     *inference.Session
	output      io.Writer
	enc         *json.Encoder
	buf         []byte
	report      func(string)
	logs        *diagnostics.Log
	lesson      string
	speech, ocr bool
}

func (b *inferenceBridge) exchange(input io.Reader, e event) error {
	allowed := b.ocr
	if e.Infer == "transcribe" {
		allowed = b.speech
	}
	if !allowed || e.Size <= 0 || e.Size > inference.InputLimit(e.Infer) {
		return processing
	}
	if b.enc == nil {
		b.enc = json.NewEncoder(b.output)
	}
	size := int(e.Size)
	if cap(b.buf) < size {
		b.buf = make([]byte, size)
	}
	data := b.buf[:size]
	if _, err := io.ReadFull(input, data); err != nil {
		return processing
	}
	start := time.Now()
	result, err := b.session.Infer(b.ctx, e.Infer, data, e.Threshold, func(v float64) error {
		b.report("正在识别语音 · 当前分段 " + strconv.Itoa(int(v*100)) + "%")
		return b.ctx.Err()
	})
	// Release large speech buffers after use while retaining small OCR buffers.
	if cap(b.buf) > 2<<20 {
		b.buf = nil
	}
	if err != nil {
		if b.ctx.Err() != nil {
			return b.ctx.Err()
		}
		b.logs.Failed(err, diagnostics.Worker, b.lesson, start)
		// OCR and speech are independent. Let the worker finish whichever
		// pass remains and keep the reader's existing tracks on an error.
		return b.enc.Encode(event{Error: "inference"})
	}
	if err = b.enc.Encode(event{Size: int64(len(result))}); err != nil {
		return err
	}
	_, err = b.output.Write(result)
	return err
}
