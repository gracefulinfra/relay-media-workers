package audio

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// Info is what the probe records about a master.
type Info struct {
	// Format is the contract's AssetFormat.
	Format       string `json:"format"`
	Codec        string `json:"codec"`
	DurationMs   int64  `json:"durationMs"`
	SampleRateHz int    `json:"sampleRateHz"`
	Channels     int    `json:"channels"`
	BitrateKbps  int    `json:"bitrateKbps"`
}

// Limits a master has to satisfy.
const (
	minSampleRate = 8000
	maxSampleRate = 192000
	maxChannels   = 8
)

func formatOf(codec string) (string, bool) {
	switch {
	case codec == "mp3":
		return "mp3", true
	case strings.HasPrefix(codec, "pcm_"):
		return "wav", true
	case codec == "flac":
		return "flac", true
	case codec == "aac":
		return "aac_m4a", true
	case codec == "opus":
		return "opus", true
	}
	return "", false
}

type ffprobeOutput struct {
	Streams []struct {
		CodecType   string `json:"codec_type"`
		CodecName   string `json:"codec_name"`
		SampleRate  string `json:"sample_rate"`
		Channels    int    `json:"channels"`
		Duration    string `json:"duration"`
		Disposition struct {
			AttachedPic int `json:"attached_pic"`
		} `json:"disposition"`
	} `json:"streams"`
	Format struct {
		Duration string `json:"duration"`
		BitRate  string `json:"bit_rate"`
	} `json:"format"`
}

// Probe reads the header facts and checks them, then decodes the whole file. An error from any of these is
// an *InvalidError unless the tool itself could not run.
func (t Tools) Probe(ctx context.Context, path string) (Info, error) {
	args := append([]string{"-v", "error", "-show_format", "-show_streams", "-of", "json"}, inputArgs(path)...)
	out, stderr, err := run(ctx, t.FFprobe, args...)
	if err != nil {
		if exited(err) {
			return Info{}, invalid("the file cannot be read as audio (%s)", lastLine(stderr, path))
		}
		return Info{}, fmt.Errorf("ffprobe: %w", err)
	}
	info, err := parseProbe(out)
	if err != nil {
		return Info{}, err
	}
	return info, t.decode(ctx, path)
}

func parseProbe(out []byte) (Info, error) {
	var p ffprobeOutput
	if err := json.Unmarshal(out, &p); err != nil {
		return Info{}, fmt.Errorf("ffprobe output: %w", err)
	}
	var info Info
	var streamDuration string
	found := false
	for _, s := range p.Streams {
		switch {
		case s.CodecType == "video" && s.Disposition.AttachedPic == 0:
			return Info{}, invalid("the file has a video stream; video masters are not supported yet")
		case s.CodecType == "audio" && !found:
			found = true
			info.Codec, info.Channels, streamDuration = s.CodecName, s.Channels, s.Duration
			info.SampleRateHz, _ = strconv.Atoi(s.SampleRate)
		}
	}
	if !found {
		return Info{}, invalid("the file has no audio stream")
	}
	format, ok := formatOf(info.Codec)
	if !ok {
		return Info{}, invalid("the audio codec %q is not supported", info.Codec)
	}
	info.Format = format
	seconds, err := strconv.ParseFloat(p.Format.Duration, 64)
	if err != nil {
		seconds, _ = strconv.ParseFloat(streamDuration, 64)
	}
	info.DurationMs = int64(math.Round(seconds * 1000))
	if info.DurationMs <= 0 {
		return Info{}, invalid("the duration is zero or unknown")
	}
	if info.SampleRateHz < minSampleRate || info.SampleRateHz > maxSampleRate {
		return Info{}, invalid("the sample rate %d Hz is outside %d-%d Hz", info.SampleRateHz, minSampleRate, maxSampleRate)
	}
	if info.Channels < 1 || info.Channels > maxChannels {
		return Info{}, invalid("%d channels; 1 to %d are supported", info.Channels, maxChannels)
	}
	if bits, err := strconv.ParseInt(p.Format.BitRate, 10, 64); err == nil && bits > 0 {
		info.BitrateKbps = int((bits + 500) / 1000)
	}
	return info, nil
}

// decode reads every frame. Any decoder error means the file is damaged.
func (t Tools) decode(ctx context.Context, path string) error {
	args := append([]string{"-nostdin", "-v", "error", "-xerror"}, inputArgs(path)...)
	args = append(args, "-map", "0:a:0", "-f", "null", "-")
	_, stderr, err := run(ctx, t.FFmpeg, args...)
	if err != nil && !exited(err) {
		return fmt.Errorf("ffmpeg decode: %w", err)
	}
	if err != nil || strings.TrimSpace(stderr) != "" {
		return invalid("the audio does not decode cleanly (%s)", lastLine(stderr, path))
	}
	return nil
}
