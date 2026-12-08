package audio

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

// Rendition is one delivery encoding.
type Rendition struct {
	// Name is the job output name.
	Name        string
	Format      string // contract AssetFormat
	MIME        string
	BitrateKbps int
	codec       []string
}

// SampleRate of every rendition.
const SampleRate = 44100

// Renditions the pipeline can make. MP3 128 kbps CBR is the default enclosure; M4A is opt-in per show.
var Renditions = map[string]Rendition{
	"mp3": {Name: "mp3", Format: "mp3", MIME: "audio/mpeg", BitrateKbps: 128,
		codec: []string{"-c:a", "libmp3lame", "-b:a", "128k", "-id3v2_version", "3", "-f", "mp3"}},
	"m4a": {Name: "m4a", Format: "aac_m4a", MIME: "audio/mp4", BitrateKbps: 96,
		codec: []string{"-c:a", "aac", "-b:a", "96k", "-movflags", "+faststart", "-f", "ipod"}},
}

// Encode writes one rendition of in to out. With normalize, the loudness measurement drives loudnorm.
func (t Tools) Encode(ctx context.Context, in, out string, r Rendition, l Loudness, normalize bool) error {
	filter := downmix(l.Channels)
	if normalize && l.Measurable {
		filter += "," + normalizeFilter(l)
	}
	args := append([]string{"-nostdin", "-v", "error", "-y"}, inputArgs(in)...)
	args = append(args, "-map", "0:a:0", "-map_metadata", "-1", "-af", filter,
		"-ar", strconv.Itoa(SampleRate), "-ac", strconv.Itoa(l.Channels))
	args = append(args, r.codec...)
	args = append(args, "file:"+out)
	_, stderr, err := run(ctx, t.FFmpeg, args...)
	if err != nil {
		return fmt.Errorf("ffmpeg encode %s: %w: %s", r.Name, err, strings.TrimSpace(lastLine(stderr, in)))
	}
	return nil
}
