package inference

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
)

type local struct{ client *http.Client }

func (p *local) Infer(ctx context.Context, r Request, progress Progress) (json.RawMessage, error) {
	if InputLimit(r.Operation) == 0 {
		return nil, badResult
	}
	request, err := http.NewRequestWithContext(ctx, "POST", "http://karasu/v1/"+r.Operation, bytes.NewReader(r.Input))
	if err != nil {
		return nil, err
	}
	limit := imageReply
	if r.Operation == "transcribe" {
		limit = speechReply
		request.Header.Set("Content-Type", "audio/wav")
		request.Header.Set("X-Karasu-Provider", r.Settings.Provider)
		request.Header.Set("X-Karasu-Model", r.Settings.Model)
		request.Header.Set("X-Karasu-Language", r.Settings.Language)
		request.Header.Set("X-Karasu-Threshold", strconv.FormatFloat(r.Threshold, 'f', 3, 64))
		request.Header.Set("X-Karasu-Beam", strconv.Itoa(r.Settings.Beam))
	} else {
		request.Header.Set("Content-Type", "image/png")
	}
	resp, err := p.client.Do(request)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil, statusError(resp.StatusCode)
	}
	dec := json.NewDecoder(io.LimitReader(resp.Body, int64(limit+1<<20)))
	for {
		var event struct {
			Progress *float64        `json:"progress"`
			Result   json.RawMessage `json:"result"`
			Error    string          `json:"error"`
		}
		if err = dec.Decode(&event); err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			var syntax *json.SyntaxError
			var typeErr *json.UnmarshalTypeError
			if errors.As(err, &syntax) || errors.As(err, &typeErr) {
				return nil, badResult
			}
			return nil, err
		}
		if event.Error != "" {
			return nil, statusError(http.StatusServiceUnavailable)
		}
		if v := event.Progress; v != nil {
			if *v < 0 || *v > 1 || r.Operation != "transcribe" {
				return nil, badResult
			}
			if progress != nil {
				if err = progress(*v); err != nil {
					return nil, err
				}
			}
			continue
		}
		if len(event.Result) > limit || len(event.Result) == 0 || event.Result[0] != '{' {
			return nil, badResult
		}
		// Drain trailing newline so HTTP/1.1 keep-alive can reuse the Unix socket.
		_, _ = io.CopyN(io.Discard, resp.Body, 64)
		return event.Result, nil
	}
}
