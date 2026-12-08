package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/gracefulinfra/relay-media-workers/internal/audio"
	"github.com/gracefulinfra/relay-media-workers/internal/callback"
	"github.com/gracefulinfra/relay-media-workers/internal/storage"
)

type fakeStore struct {
	data map[string][]byte
	meta map[string]storage.Object
}

func sum(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

func (f fakeStore) Download(_ context.Context, key, path string) (int64, string, error) {
	b, ok := f.data[key]
	if !ok {
		return 0, "", fmt.Errorf("no object %s", key)
	}
	return int64(len(b)), sum(b), os.WriteFile(path, b, 0o600)
}

func (f fakeStore) Upload(_ context.Context, key, path, contentType string) (int64, string, error) {
	b, err := os.ReadFile(path) //nolint:gosec // test scratch file
	if err != nil {
		return 0, "", err
	}
	f.data[key] = b
	f.meta[key] = storage.Object{Bytes: int64(len(b)), ContentType: contentType, CacheControl: storage.CacheControl}
	return int64(len(b)), sum(b), nil
}

func (f fakeStore) Head(_ context.Context, key string) (storage.Object, error) {
	o, ok := f.meta[key]
	if !ok {
		return o, fmt.Errorf("no object %s", key)
	}
	return o, nil
}

type harness struct {
	t       *testing.T
	store   fakeStore
	vars    map[string]string
	reports []callback.Report
}

const attemptKey = "attempt-key"

func newHarness(t *testing.T) *harness {
	h := &harness{t: t, store: fakeStore{data: map[string][]byte{}, meta: map[string]storage.Object{}}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if r.Header.Get("Relay-Signature") != callback.Sign(attemptKey, body) || r.Header.Get("Relay-Expires") != "99" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var rep callback.Report
		_ = json.Unmarshal(body, &rep)
		h.reports = append(h.reports, rep)
	}))
	t.Cleanup(srv.Close)
	h.vars = map[string]string{"RELAY_CALLBACK_URL": srv.URL, "RELAY_CALLBACK_KEY": attemptKey,
		"RELAY_CALLBACK_EXPIRES": "99", "RELAY_JOB_ATTEMPT": "2"}
	return h
}

func (h *harness) master(name string) []string {
	b, err := os.ReadFile(filepath.Join("..", "audio", "testdata", name)) //nolint:gosec // test fixture
	if err != nil {
		h.t.Fatal(err)
	}
	h.store.data["masters/m"] = b
	return []string{"--input-key", "masters/m", "--input-sha256", sum(b), "--input-bytes", strconv.Itoa(len(b))}
}

func (h *harness) run(args ...string) (int, string) {
	e := env{
		getenv:   func(k string) string { return h.vars[k] },
		log:      slog.New(slog.NewJSONHandler(io.Discard, nil)),
		tools:    audio.Tools{FFmpeg: "ffmpeg", FFprobe: "ffprobe"},
		newStore: func(context.Context) (storage.Store, error) { return h.store, nil },
	}
	var out bytes.Buffer
	code := e.run(context.Background(), append(args, "--work-dir", h.t.TempDir()), &out)
	return code, string(bytes.TrimSpace(out.Bytes()))
}

func (h *harness) ok(args ...string) string {
	code, out := h.run(args...)
	if code != ExitOK {
		h.t.Fatalf("%v: exit %d", args, code)
	}
	return out
}

// The audio-process workflow, step by step: what package reports is what is in storage.
func TestAudioProcessSteps(t *testing.T) {
	h := newHarness(t)
	in := h.master("speech.flac")
	outputs := `[{"name":"mp3","key":"r/v1/a.mp3"},{"name":"waveform","key":"r/v1/w.json"}]`

	loudness := h.ok(append([]string{"loudness"}, in...)...)
	mp3 := h.ok(append([]string{"encode", "--name", "mp3", "--normalize=true", "--loudness", loudness, "--outputs", outputs}, in...)...)
	m4a := h.ok(append([]string{"encode", "--name", "m4a", "--loudness", loudness, "--outputs", outputs}, in...)...)
	if m4a != "{}" {
		t.Fatalf("m4a was not requested: %s", m4a)
	}
	wave := h.ok(append([]string{"waveform", "--outputs", outputs}, in...)...)

	dir := t.TempDir()
	inventoryFile, resultFile := filepath.Join(dir, "inventory.json"), filepath.Join(dir, "result.json")
	h.ok("package", "--outputs", outputs, "--file", mp3, "--file", m4a, "--file", wave,
		"--inventory-file", inventoryFile, "--result-file", resultFile)
	inventory, _ := os.ReadFile(inventoryFile) //nolint:gosec // test scratch file
	result, _ := os.ReadFile(resultFile)       //nolint:gosec // test scratch file
	h.ok("report", "--status", "Succeeded", "--inventory", string(inventory), "--result", string(result))

	if len(h.reports) != 1 || h.reports[0].Status != "succeeded" || h.reports[0].Attempt != 2 || len(h.reports[0].Outputs) != 2 {
		t.Fatalf("reports = %+v", h.reports)
	}
	for _, o := range h.reports[0].Outputs {
		b := h.store.data[o.Key]
		head := h.store.meta[o.Key]
		if o.Bytes != head.Bytes || o.SHA256 != sum(b) || head.CacheControl != storage.CacheControl {
			t.Errorf("%s: reported %+v, stored %+v", o.Name, o, head)
		}
	}
	if h.store.meta["r/v1/a.mp3"].ContentType != "audio/mpeg" || h.store.meta["r/v1/w.json"].ContentType != "application/json" {
		t.Errorf("content types: %+v", h.store.meta)
	}
	var got packaged
	if err := json.Unmarshal(h.reports[0].Result, &got); err != nil || got.Files["mp3"].DurationMs <= 0 || got.Files["mp3"].BitrateKbps != 128 {
		t.Errorf("result = %s (%v)", h.reports[0].Result, err)
	}
}

func TestPackageRejectsWrongLength(t *testing.T) {
	h := newHarness(t)
	h.store.meta["k"] = storage.Object{Bytes: 9, ContentType: "audio/mpeg", CacheControl: storage.CacheControl}
	code, _ := h.run("package", "--outputs", `[{"name":"mp3","key":"k"}]`,
		"--file", `{"name":"mp3","key":"k","bytes":10,"mime":"audio/mpeg","sha256":"x"}`)
	if code != ExitError {
		t.Fatalf("exit %d", code)
	}
}

func TestCorruptMasterFailsWithItsReason(t *testing.T) {
	h := newHarness(t)
	code, _ := h.run(append([]string{"probe"}, h.master("corrupt.mp3")...)...)
	if code != ExitInvalid {
		t.Fatalf("exit %d, want %d", code, ExitInvalid)
	}
	if len(h.reports) != 1 || h.reports[0].Status != "failed" || h.reports[0].Message == "" || !h.reports[0].InvalidMedia {
		t.Fatalf("reports = %+v", h.reports)
	}
	t.Log(h.reports[0].Message)
}

func TestChangedMasterIsRetriedNotRejected(t *testing.T) {
	h := newHarness(t)
	args := h.master("tone-mono.wav")
	h.store.data["masters/m"] = []byte("something else")
	if code, _ := h.run(append([]string{"probe"}, args...)...); code != ExitError || len(h.reports) != 0 {
		t.Fatalf("exit %d, reports %d", code, len(h.reports))
	}
}

func TestUndeliveredReportDoesNotFailTheWorkflow(t *testing.T) {
	h := newHarness(t)
	h.vars["RELAY_CALLBACK_KEY"] = "wrong" // refused with 401
	if code, _ := h.run("report", "--status", "Succeeded"); code != ExitOK || len(h.reports) != 0 {
		t.Fatalf("exit %d, reports %d", code, len(h.reports))
	}
}
