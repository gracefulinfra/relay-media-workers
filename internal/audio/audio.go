// Package audio runs ffmpeg and ffprobe on local files. Inputs are untrusted: every invocation restricts
// ffmpeg to local files, and nothing from the file reaches a shell.
package audio

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
)

// InvalidError says the input is not usable audio. Running the step again cannot help.
type InvalidError struct{ Reason string }

func (e *InvalidError) Error() string { return "invalid media: " + e.Reason }

func invalid(format string, args ...any) error {
	return &InvalidError{Reason: fmt.Sprintf(format, args...)}
}

// IsInvalid reports whether err means the input itself is bad.
func IsInvalid(err error) bool {
	var e *InvalidError
	return errors.As(err, &e)
}

// Tools locates the binaries.
type Tools struct {
	FFmpeg  string
	FFprobe string
}

// inputArgs opens path with only the local protocols enabled, so a crafted file cannot make ffmpeg fetch
// a URL.
func inputArgs(path string) []string {
	return []string{"-protocol_whitelist", "file,pipe", "-i", "file:" + path}
}

// maxStderr bounds what is kept of a noisy decoder's output.
const maxStderr = 64 << 10

type tail struct{ b []byte }

func (t *tail) Write(p []byte) (int, error) {
	t.b = append(t.b, p...)
	if len(t.b) > maxStderr {
		t.b = t.b[len(t.b)-maxStderr:]
	}
	return len(p), nil
}

func (t *tail) String() string { return string(t.b) }

// lastLine is the most useful part of ffmpeg's complaint, without the local path.
func lastLine(s, path string) string {
	s = strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(s, "file:"+path, "input"), path, "input"))
	if i := strings.LastIndexByte(s, '\n'); i >= 0 {
		s = s[i+1:]
	}
	if len(s) > 300 {
		s = s[:300]
	}
	return s
}

// run executes a tool and returns its stdout and the end of its stderr.
func run(ctx context.Context, bin string, args ...string) (stdout []byte, stderr string, err error) {
	var out bytes.Buffer
	var errOut tail
	cmd := exec.CommandContext(ctx, bin, args...) //nolint:gosec // fixed binary; arguments are never a shell line
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err = cmd.Run()
	return out.Bytes(), errOut.String(), err
}

// exited reports whether err is the tool running and failing, as opposed to not running or being killed.
func exited(err error) bool {
	var e *exec.ExitError
	return errors.As(err, &e) && e.Exited()
}
