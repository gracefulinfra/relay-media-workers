package audio

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// Targets for normalization (EBU R128).
const (
	TargetStereoLUFS = -16.0
	TargetMonoLUFS   = -19.0
	truePeakDBTP     = -1.5
	loudnessRange    = 11.0
)

// Loudness is the first pass of loudnorm over a master.
type Loudness struct {
	Channels     int     `json:"channels"` // of the renditions: 1 or 2
	TargetLUFS   float64 `json:"targetLufs"`
	Measurable   bool    `json:"measurable"` // false for silence, which cannot be normalized
	IntegratedI  float64 `json:"integratedLufs"`
	TruePeak     float64 `json:"truePeakDbtp"`
	Range        float64 `json:"rangeLu"`
	Threshold    float64 `json:"thresholdLufs"`
	TargetOffset float64 `json:"targetOffsetLu"`
}

// OutputChannels is the rendition channel count for a master's: mono stays mono, everything else is stereo.
func OutputChannels(master int) int {
	if master <= 1 {
		return 1
	}
	return 2
}

// downmix puts the channel layout before loudnorm, so what is measured is what is encoded.
func downmix(channels int) string {
	if channels == 1 {
		return "aformat=channel_layouts=mono"
	}
	return "aformat=channel_layouts=stereo"
}

func target(channels int) float64 {
	if channels == 1 {
		return TargetMonoLUFS
	}
	return TargetStereoLUFS
}

func loudnorm(i float64) string {
	return fmt.Sprintf("loudnorm=I=%.1f:TP=%.1f:LRA=%.1f", i, truePeakDBTP, loudnessRange)
}

// Measure analyses the file for the given master channel count.
func (t Tools) Measure(ctx context.Context, path string, masterChannels int) (Loudness, error) {
	l := Loudness{Channels: OutputChannels(masterChannels)}
	l.TargetLUFS = target(l.Channels)
	args := append([]string{"-nostdin", "-hide_banner", "-nostats", "-v", "info"}, inputArgs(path)...)
	args = append(args, "-map", "0:a:0", "-af", downmix(l.Channels)+","+loudnorm(l.TargetLUFS)+":print_format=json", "-f", "null", "-")
	_, stderr, err := run(ctx, t.FFmpeg, args...)
	if err != nil {
		if exited(err) {
			return l, invalid("loudness analysis failed (%s)", lastLine(stderr, path))
		}
		return l, fmt.Errorf("ffmpeg loudnorm: %w", err)
	}
	return parseLoudness(l, stderr)
}

func parseLoudness(l Loudness, stderr string) (Loudness, error) {
	start, end := strings.LastIndexByte(stderr, '{'), strings.LastIndexByte(stderr, '}')
	if start < 0 || end < start {
		return l, fmt.Errorf("loudnorm printed no measurement")
	}
	var raw map[string]string
	if err := json.Unmarshal([]byte(stderr[start:end+1]), &raw); err != nil {
		return l, fmt.Errorf("loudnorm measurement: %w", err)
	}
	l.Measurable = true
	for _, f := range []struct {
		key string
		dst *float64
	}{
		{"input_i", &l.IntegratedI}, {"input_tp", &l.TruePeak}, {"input_lra", &l.Range},
		{"input_thresh", &l.Threshold}, {"target_offset", &l.TargetOffset},
	} {
		v, err := strconv.ParseFloat(raw[f.key], 64)
		if err != nil {
			return l, fmt.Errorf("loudnorm %s = %q", f.key, raw[f.key])
		}
		// Silence measures as -inf, which JSON cannot carry.
		if math.IsInf(v, 0) || math.IsNaN(v) {
			l.Measurable, v = false, 0
		}
		*f.dst = v
	}
	return l, nil
}

// normalizeFilter is the second pass, using the first pass's measurement.
func normalizeFilter(l Loudness) string {
	return loudnorm(l.TargetLUFS) + fmt.Sprintf(":measured_I=%.2f:measured_TP=%.2f:measured_LRA=%.2f:measured_thresh=%.2f:offset=%.2f:linear=true",
		l.IntegratedI, l.TruePeak, l.Range, l.Threshold, l.TargetOffset)
}
