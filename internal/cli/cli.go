// Package cli is the relay-media-audio command line: one subcommand per workflow step.
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/gracefulinfra/relay-media-workers/internal/audio"
	"github.com/gracefulinfra/relay-media-workers/internal/buildinfo"
	"github.com/gracefulinfra/relay-media-workers/internal/callback"
	"github.com/gracefulinfra/relay-media-workers/internal/storage"
)

// Exit codes. The WorkflowTemplates retry everything except ExitInvalid.
const (
	ExitOK      = 0
	ExitError   = 1
	ExitUsage   = 2
	ExitInvalid = 3
)

// output is a file the job asks the workflow to write.
type output struct {
	Name string `json:"name"`
	Key  string `json:"key"`
}

// file is what a step that wrote a rendition or waveform reports to `package`.
type file struct {
	callback.Output
	MIME        string `json:"mime,omitempty"`
	Format      string `json:"format,omitempty"`
	DurationMs  int64  `json:"durationMs,omitempty"`
	BitrateKbps int    `json:"bitrateKbps,omitempty"`
}

type env struct {
	getenv   func(string) string
	log      *slog.Logger
	tools    audio.Tools
	newStore func(context.Context) (storage.Store, error)
}

type options struct {
	inputKey, inputSHA string
	inputBytes         int64
	outputs            string
	name               string
	loudness           string
	normalize          bool
	files              multi
	status, message    string
	resultFile         string
	inventoryFile      string
	resultJSON         string
	inventoryJSON      string
	workDir            string
}

type multi []string

func (m *multi) String() string     { return strings.Join(*m, ",") }
func (m *multi) Set(v string) error { *m = append(*m, v); return nil }

// Run executes one subcommand and returns the process exit code.
func Run(ctx context.Context, args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	e := env{
		getenv: getenv,
		log:    slog.New(slog.NewJSONHandler(stderr, nil)).With(slog.String("job_id", getenv("RELAY_JOB_ID"))),
		tools:  audio.Tools{FFmpeg: or(getenv("RELAY_FFMPEG"), "ffmpeg"), FFprobe: or(getenv("RELAY_FFPROBE"), "ffprobe")},
		newStore: func(ctx context.Context) (storage.Store, error) {
			return storage.NewS3(ctx, getenv)
		},
	}
	return e.run(ctx, args, stdout)
}

func or(v, fallback string) string {
	if v == "" {
		return fallback
	}
	return v
}

var steps = map[string]func(env, context.Context, options) (any, error){
	"probe":    env.probe,
	"loudness": env.loudness,
	"encode":   env.encode,
	"waveform": env.waveform,
	"package":  env.pack,
	"report":   env.report,
}

func (e env) run(ctx context.Context, args []string, stdout io.Writer) int {
	if len(args) == 1 && args[0] == "version" {
		_ = json.NewEncoder(stdout).Encode(buildinfo.Get("relay-media-audio"))
		return ExitOK
	}
	if len(args) == 0 || steps[args[0]] == nil {
		e.log.ErrorContext(ctx, "usage: relay-media-audio probe|loudness|encode|waveform|package|report|version [flags]")
		return ExitUsage
	}
	var o options
	fs := flag.NewFlagSet(args[0], flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&o.inputKey, "input-key", "", "master object key")
	fs.StringVar(&o.inputSHA, "input-sha256", "", "master SHA-256")
	fs.Int64Var(&o.inputBytes, "input-bytes", 0, "master size")
	fs.StringVar(&o.outputs, "outputs", "[]", "JSON array of {name,key} the job expects")
	fs.StringVar(&o.name, "name", "", "output name this step writes")
	fs.StringVar(&o.loudness, "loudness", "", "result of the loudness step")
	fs.BoolVar(&o.normalize, "normalize", false, "normalize to the loudness target")
	fs.Var(&o.files, "file", "result of an encode or waveform step (repeatable)")
	fs.StringVar(&o.status, "status", "", "report: the workflow's status")
	fs.StringVar(&o.message, "message", "", "report: why it failed")
	fs.StringVar(&o.inventoryJSON, "inventory", "", "report: inventory from package")
	fs.StringVar(&o.resultJSON, "result", "", "report: result from probe or package")
	fs.StringVar(&o.resultFile, "result-file", "", "also write the JSON result here")
	fs.StringVar(&o.inventoryFile, "inventory-file", "", "package: also write the inventory here")
	fs.StringVar(&o.workDir, "work-dir", os.TempDir(), "scratch directory")
	if err := fs.Parse(args[1:]); err != nil {
		e.log.ErrorContext(ctx, "flags", slog.Any("error", err))
		return ExitUsage
	}
	log := e.log.With(slog.String("step", args[0]))

	result, err := steps[args[0]](e, ctx, o)
	if err != nil && args[0] == "report" {
		// The exit handler never fails the workflow: a lost report is recovered by relay-api's reconciler, and
		// a failed handler would turn a successful run into a failed one.
		log.ErrorContext(ctx, "report not delivered", slog.Any("error", err))
		return ExitOK
	}
	if err != nil {
		log.ErrorContext(ctx, "step failed", slog.Any("error", err))
		var bad *audio.InvalidError
		if errors.As(err, &bad) {
			// Report now: the reason would otherwise be lost, the workflow only knows an exit code.
			e.reportInvalid(ctx, bad)
			return ExitInvalid
		}
		return ExitError
	}
	data, err := json.Marshal(result)
	if err == nil && o.resultFile != "" {
		err = os.WriteFile(o.resultFile, data, 0o600)
	}
	if err != nil {
		log.ErrorContext(ctx, "write result", slog.Any("error", err))
		return ExitError
	}
	_, _ = fmt.Fprintf(stdout, "%s\n", data)
	log.InfoContext(ctx, "step done")
	return ExitOK
}

func (e env) reportInvalid(ctx context.Context, bad *audio.InvalidError) {
	t, ok, err := callback.FromEnv(e.getenv)
	if err == nil && ok {
		err = t.Send(ctx, callback.Report{Status: "failed", Message: bad.Error(), InvalidMedia: true})
	}
	if err != nil {
		e.log.ErrorContext(ctx, "report invalid media", slog.Any("error", err))
	}
}

// fetch downloads the master into a fresh scratch directory and checks it is the file that was uploaded.
func (e env) fetch(ctx context.Context, o options) (st storage.Store, path string, cleanup func(), err error) {
	cleanup = func() {}
	if o.inputKey == "" {
		return nil, "", cleanup, errors.New("--input-key is required")
	}
	if st, err = e.newStore(ctx); err != nil {
		return nil, "", cleanup, err
	}
	dir, err := os.MkdirTemp(o.workDir, "relay-*")
	if err != nil {
		return nil, "", cleanup, err
	}
	cleanup = func() { _ = os.RemoveAll(dir) }
	path = filepath.Join(dir, "master")
	n, sum, err := st.Download(ctx, o.inputKey, path)
	if err != nil {
		return nil, "", cleanup, err
	}
	if (o.inputBytes > 0 && n != o.inputBytes) || (o.inputSHA != "" && sum != o.inputSHA) {
		return nil, "", cleanup, fmt.Errorf("the stored master (%d bytes, sha256 %s) is not the file that was uploaded", n, sum)
	}
	return st, path, cleanup, nil
}

func (e env) probe(ctx context.Context, o options) (any, error) {
	_, path, cleanup, err := e.fetch(ctx, o)
	defer cleanup()
	if err != nil {
		return nil, err
	}
	return e.tools.Probe(ctx, path)
}

func (e env) loudness(ctx context.Context, o options) (any, error) {
	_, path, cleanup, err := e.fetch(ctx, o)
	defer cleanup()
	if err != nil {
		return nil, err
	}
	info, err := e.tools.Probe(ctx, path)
	if err != nil {
		return nil, err
	}
	return e.tools.Measure(ctx, path, info.Channels)
}

// requested finds the key for an output name; ok is false when the job does not want it.
func requested(outputs, name string) (string, bool, error) {
	var list []output
	if err := json.Unmarshal([]byte(outputs), &list); err != nil {
		return "", false, fmt.Errorf("--outputs: %w", err)
	}
	i := slices.IndexFunc(list, func(o output) bool { return o.Name == name })
	if i < 0 {
		return "", false, nil
	}
	return list[i].Key, true, nil
}

// write uploads a produced file and describes it.
func write(ctx context.Context, st storage.Store, name, key, path, mime string) (file, error) {
	n, sum, err := st.Upload(ctx, key, path, mime)
	if err != nil {
		return file{}, err
	}
	return file{Output: callback.Output{Name: name, Key: key, SHA256: sum, Bytes: n}, MIME: mime}, nil
}

func (e env) encode(ctx context.Context, o options) (any, error) {
	r, ok := audio.Renditions[o.name]
	if !ok {
		return nil, fmt.Errorf("--name: unknown rendition %q", o.name)
	}
	key, wanted, err := requested(o.outputs, o.name)
	if err != nil || !wanted {
		return struct{}{}, err
	}
	var l audio.Loudness
	if err := json.Unmarshal([]byte(o.loudness), &l); err != nil {
		return nil, fmt.Errorf("--loudness: %w", err)
	}
	st, path, cleanup, err := e.fetch(ctx, o)
	defer cleanup()
	if err != nil {
		return nil, err
	}
	out := filepath.Join(filepath.Dir(path), "out."+r.Name)
	if err := e.tools.Encode(ctx, path, out, r, l, o.normalize); err != nil {
		return nil, err
	}
	info, err := e.tools.Probe(ctx, out)
	if err != nil {
		// Our own output being unreadable is a worker failure, not bad input.
		return nil, errors.New("check output: " + err.Error())
	}
	f, err := write(ctx, st, r.Name, key, out, r.MIME)
	f.Format, f.DurationMs, f.BitrateKbps = r.Format, info.DurationMs, r.BitrateKbps
	return f, err
}

const waveformMIME = "application/json"

func (e env) waveform(ctx context.Context, o options) (any, error) {
	key, wanted, err := requested(o.outputs, "waveform")
	if err != nil || !wanted {
		return struct{}{}, err
	}
	st, path, cleanup, err := e.fetch(ctx, o)
	defer cleanup()
	if err != nil {
		return nil, err
	}
	w, err := e.tools.Waveform(ctx, path)
	if err != nil {
		return nil, err
	}
	data, err := json.Marshal(w)
	if err != nil {
		return nil, err
	}
	out := filepath.Join(filepath.Dir(path), "waveform.json")
	if err := os.WriteFile(out, data, 0o600); err != nil {
		return nil, err
	}
	f, err := write(ctx, st, "waveform", key, out, waveformMIME)
	f.Format, f.DurationMs = "waveform_json", w.DurationMs
	return f, err
}

// packaged is the result of `package`: what relay-api needs to register the renditions.
type packaged struct {
	Files map[string]file `json:"files"`
}

// pack checks every requested output against storage (length, type, caching) and writes the inventory.
func (e env) pack(ctx context.Context, o options) (any, error) {
	var want []output
	if err := json.Unmarshal([]byte(o.outputs), &want); err != nil {
		return nil, fmt.Errorf("--outputs: %w", err)
	}
	have := map[string]file{}
	for _, raw := range o.files {
		var f file
		if err := json.Unmarshal([]byte(raw), &f); err != nil {
			return nil, fmt.Errorf("--file: %w", err)
		}
		if f.Name != "" {
			have[f.Name] = f
		}
	}
	st, err := e.newStore(ctx)
	if err != nil {
		return nil, err
	}
	inventory := make([]callback.Output, 0, len(want))
	result := packaged{Files: map[string]file{}}
	for _, w := range want {
		f, ok := have[w.Name]
		if !ok || f.Key != w.Key {
			return nil, fmt.Errorf("output %q was not produced", w.Name)
		}
		obj, err := st.Head(ctx, f.Key)
		if err != nil {
			return nil, err
		}
		if obj.Bytes != f.Bytes || obj.ContentType != f.MIME || obj.CacheControl != storage.CacheControl {
			return nil, fmt.Errorf("output %q in storage is %d bytes, %q, %q; wrote %d bytes, %q",
				w.Name, obj.Bytes, obj.ContentType, obj.CacheControl, f.Bytes, f.MIME)
		}
		inventory = append(inventory, f.Output)
		result.Files[f.Name] = f
	}
	if o.inventoryFile != "" {
		data, err := json.Marshal(inventory)
		if err != nil {
			return nil, err
		}
		if err := os.WriteFile(o.inventoryFile, data, 0o600); err != nil {
			return nil, err
		}
	}
	return result, nil
}

// report is the exit handler. Argo's status is Succeeded, Failed or Error.
func (e env) report(ctx context.Context, o options) (any, error) {
	t, ok, err := callback.FromEnv(e.getenv)
	if err != nil || !ok {
		return nil, errors.Join(err, errors.New("RELAY_CALLBACK_URL is not set"))
	}
	r := callback.Report{Status: "failed", Message: o.message}
	if o.status == "Succeeded" {
		r = callback.Report{Status: "succeeded"}
		if o.inventoryJSON != "" {
			if err := json.Unmarshal([]byte(o.inventoryJSON), &r.Outputs); err != nil {
				return nil, fmt.Errorf("--inventory: %w", err)
			}
		}
		if o.resultJSON != "" {
			if !json.Valid([]byte(o.resultJSON)) {
				return nil, errors.New("--result is not JSON")
			}
			r.Result = json.RawMessage(o.resultJSON)
		}
	}
	return map[string]string{"reported": r.Status}, t.Send(ctx, r)
}
