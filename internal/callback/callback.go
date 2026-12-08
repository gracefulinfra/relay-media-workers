// Package callback reports a job attempt to relay-api, signed with the attempt's key
// (relay-api docs/jobs.md).
package callback

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"
)

// Output is one file the attempt wrote.
type Output struct {
	Name   string `json:"name"`
	Key    string `json:"key"`
	SHA256 string `json:"sha256"`
	Bytes  int64  `json:"bytes"`
}

// Report is the callback body.
type Report struct {
	Attempt int             `json:"attempt"`
	Status  string          `json:"status"` // succeeded | failed
	Outputs []Output        `json:"outputs,omitempty"`
	Message string          `json:"message,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	// InvalidMedia marks a failure no retry can fix: the input itself is unusable.
	InvalidMedia bool `json:"invalidMedia,omitempty"`
}

// Target is where and how to report.
type Target struct {
	URL, Key, Expires string
	Attempt           int
	HTTP              *http.Client
	// Backoff between tries; zero uses two seconds.
	Backoff time.Duration
}

// FromEnv reads RELAY_CALLBACK_* and RELAY_JOB_ATTEMPT. ok is false when there is no callback.
func FromEnv(getenv func(string) string) (t Target, ok bool, err error) {
	t = Target{URL: getenv("RELAY_CALLBACK_URL"), Key: getenv("RELAY_CALLBACK_KEY"), Expires: getenv("RELAY_CALLBACK_EXPIRES")}
	if t.URL == "" {
		return t, false, nil
	}
	if t.Key == "" || t.Expires == "" {
		return t, false, errors.New("RELAY_CALLBACK_KEY and RELAY_CALLBACK_EXPIRES are required with RELAY_CALLBACK_URL")
	}
	if t.Attempt, err = strconv.Atoi(getenv("RELAY_JOB_ATTEMPT")); err != nil {
		return t, false, fmt.Errorf("RELAY_JOB_ATTEMPT: %w", err)
	}
	return t, true, nil
}

// Sign returns the hex HMAC-SHA256 of body under the attempt key.
func Sign(key string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(key))
	mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}

const tries = 5

// Send posts the report, retrying transport errors and 5xx. A 409 means the job moved on to a newer
// attempt: there is nothing left to do.
func (t Target) Send(ctx context.Context, r Report) error {
	r.Attempt = t.Attempt
	body, err := json.Marshal(r)
	if err != nil {
		return err
	}
	client := t.HTTP
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	backoff := t.Backoff
	if backoff == 0 {
		backoff = 2 * time.Second
	}
	for i := 1; ; i++ {
		status, err := t.post(ctx, client, body)
		switch {
		case err == nil && (status == http.StatusOK || status == http.StatusConflict):
			return nil
		case err == nil && status < http.StatusInternalServerError:
			return fmt.Errorf("callback: HTTP %d", status)
		case err == nil:
			err = fmt.Errorf("callback: HTTP %d", status)
		}
		if i == tries {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Duration(i) * backoff):
		}
	}
}

func (t Target) post(ctx context.Context, client *http.Client, body []byte) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.URL, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Relay-Expires", t.Expires)
	req.Header.Set("Relay-Signature", Sign(t.Key, body))
	resp, err := client.Do(req) //nolint:gosec // the URL comes from the dispatcher's configuration
	if err != nil {
		return 0, fmt.Errorf("callback: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	return resp.StatusCode, nil
}
