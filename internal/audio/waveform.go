package audio

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os/exec"
)

// Waveform is the player's overview of an episode: one peak per point, 0 to 100.
type Waveform struct {
	Version    int   `json:"version"`
	DurationMs int64 `json:"durationMs"`
	Peaks      []int `json:"peaks"`
}

const (
	waveRate  = 8000
	blockSize = waveRate / 100 // 10 ms
	maxPeaks  = 1800
)

// Waveform decodes the file to mono and keeps the peaks. Memory grows with duration, not file size.
func (t Tools) Waveform(ctx context.Context, path string) (Waveform, error) {
	args := append([]string{"-nostdin", "-v", "error"}, inputArgs(path)...)
	args = append(args, "-map", "0:a:0", "-ac", "1", "-ar", fmt.Sprint(waveRate), "-c:a", "pcm_s16le", "-f", "s16le", "pipe:1")
	cmd := exec.CommandContext(ctx, t.FFmpeg, args...) //nolint:gosec // fixed binary; arguments are never a shell line
	var errOut tail
	cmd.Stderr = &errOut
	out, err := cmd.StdoutPipe()
	if err != nil {
		return Waveform{}, err
	}
	if err := cmd.Start(); err != nil {
		return Waveform{}, fmt.Errorf("ffmpeg waveform: %w", err)
	}
	blocks, samples, readErr := readBlocks(out)
	if err := cmd.Wait(); err != nil {
		return Waveform{}, fmt.Errorf("ffmpeg waveform: %w: %s", err, lastLine(errOut.String(), path))
	}
	if readErr != nil {
		return Waveform{}, fmt.Errorf("ffmpeg waveform: %w", readErr)
	}
	return Waveform{Version: 1, DurationMs: samples * 1000 / waveRate, Peaks: reduce(blocks, maxPeaks)}, nil
}

// readBlocks returns the peak of every block of samples, and the sample count.
func readBlocks(r io.Reader) (blocks []int, samples int64, err error) {
	buf := make([]byte, blockSize*2)
	for {
		n, err := io.ReadFull(r, buf)
		if n >= 2 {
			peak := 0
			for i := 0; i+1 < n; i += 2 {
				v := int(int16(binary.LittleEndian.Uint16(buf[i:]))) //nolint:gosec // reinterpreting PCM
				if v < 0 {
					v = -v
				}
				peak = max(peak, v)
			}
			blocks = append(blocks, peak)
			samples += int64(n / 2)
		}
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return blocks, samples, nil
		}
		if err != nil {
			return blocks, samples, err
		}
	}
}

// reduce merges blocks into at most limit peaks scaled to 0-100.
func reduce(blocks []int, limit int) []int {
	n := min(len(blocks), limit)
	peaks := make([]int, n)
	for i := range peaks {
		peak := 0
		for _, v := range blocks[i*len(blocks)/n : (i+1)*len(blocks)/n] {
			peak = max(peak, v)
		}
		peaks[i] = min(100, (peak*100+16383)/32767)
	}
	return peaks
}
