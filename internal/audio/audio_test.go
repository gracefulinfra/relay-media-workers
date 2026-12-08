package audio

import (
	"context"
	"encoding/json"
	"flag"
	"math"
	"os"
	"path/filepath"
	"testing"
)

var update = flag.Bool("update", false, "rewrite testdata/golden.json")

var tools = Tools{FFmpeg: "ffmpeg", FFprobe: "ffprobe"}

type golden struct {
	Probe    Info     `json:"probe"`
	Loudness Loudness `json:"loudness"`
}

func fixture(name string) string { return filepath.Join("testdata", name) }

func TestGoldenProbeAndLoudness(t *testing.T) {
	ctx := context.Background()
	got := map[string]golden{}
	for _, name := range []string{"tone-mono.wav", "tone-stereo.mp3", "speech.flac"} {
		info, err := tools.Probe(ctx, fixture(name))
		if err != nil {
			t.Fatalf("probe %s: %v", name, err)
		}
		l, err := tools.Measure(ctx, fixture(name), info.Channels)
		if err != nil {
			t.Fatalf("loudness %s: %v", name, err)
		}
		got[name] = golden{Probe: info, Loudness: l}
	}
	path := fixture("golden.json")
	if *update {
		data, _ := json.MarshalIndent(got, "", "  ")
		if err := os.WriteFile(path, append(data, '\n'), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(path) //nolint:gosec // test fixture
	if err != nil {
		t.Fatal(err)
	}
	var want map[string]golden
	if err := json.Unmarshal(data, &want); err != nil {
		t.Fatal(err)
	}
	for name, g := range got {
		w := want[name]
		if g.Probe != w.Probe {
			t.Errorf("%s probe = %+v, want %+v", name, g.Probe, w.Probe)
		}
		a, b := g.Loudness, w.Loudness
		if a.Channels != b.Channels || a.TargetLUFS != b.TargetLUFS || a.Measurable != b.Measurable {
			t.Errorf("%s loudness = %+v, want %+v", name, a, b)
		}
		// Floating point differs slightly between CPU architectures.
		for field, v := range map[string][2]float64{
			"integrated": {a.IntegratedI, b.IntegratedI}, "truePeak": {a.TruePeak, b.TruePeak},
			"range": {a.Range, b.Range}, "threshold": {a.Threshold, b.Threshold},
		} {
			if math.Abs(v[0]-v[1]) > 0.3 {
				t.Errorf("%s %s = %.2f, want %.2f", name, field, v[0], v[1])
			}
		}
	}
}

func TestProbeRejectsBadInput(t *testing.T) {
	dir := t.TempDir()
	empty := filepath.Join(dir, "empty.mp3")
	text := filepath.Join(dir, "playlist.mp3")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	// A playlist that would fetch a URL if ffmpeg followed it.
	if err := os.WriteFile(text, []byte("#EXTM3U\n#EXTINF:10,\nhttp://127.0.0.1:9/a.mp3\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{fixture("corrupt.mp3"), fixture("damaged.flac"), empty, text} {
		_, err := tools.Probe(context.Background(), path)
		if !IsInvalid(err) {
			t.Errorf("%s: error = %v, want invalid media", filepath.Base(path), err)
		} else {
			t.Log(err)
		}
	}
}

func TestParseProbeLimits(t *testing.T) {
	cases := map[string]string{
		"no audio":    `{"streams":[],"format":{"duration":"1"}}`,
		"video":       `{"streams":[{"codec_type":"video","codec_name":"h264"},{"codec_type":"audio","codec_name":"aac","sample_rate":"44100","channels":2}],"format":{"duration":"1"}}`,
		"codec":       `{"streams":[{"codec_type":"audio","codec_name":"vorbis","sample_rate":"44100","channels":2}],"format":{"duration":"1"}}`,
		"duration":    `{"streams":[{"codec_type":"audio","codec_name":"mp3","sample_rate":"44100","channels":2}],"format":{"duration":"0"}}`,
		"sample rate": `{"streams":[{"codec_type":"audio","codec_name":"mp3","sample_rate":"4000","channels":2}],"format":{"duration":"1"}}`,
		"channels":    `{"streams":[{"codec_type":"audio","codec_name":"mp3","sample_rate":"44100","channels":12}],"format":{"duration":"1"}}`,
	}
	for name, in := range cases {
		if _, err := parseProbe([]byte(in)); !IsInvalid(err) {
			t.Errorf("%s: error = %v, want invalid media", name, err)
		}
	}
}

func TestEncodeAndNormalize(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		master, name string
		normalize    bool
		target       float64
		channels     int
	}{
		{"speech.flac", "mp3", true, TargetMonoLUFS, 1},
		{"tone-stereo.mp3", "mp3", true, TargetStereoLUFS, 2},
		{"tone-stereo.mp3", "m4a", false, TargetStereoLUFS, 2},
	} {
		info, err := tools.Probe(ctx, fixture(c.master))
		if err != nil {
			t.Fatal(err)
		}
		before, err := tools.Measure(ctx, fixture(c.master), info.Channels)
		if err != nil {
			t.Fatal(err)
		}
		r := Renditions[c.name]
		out := filepath.Join(t.TempDir(), "out."+c.name)
		if err := tools.Encode(ctx, fixture(c.master), out, r, before, c.normalize); err != nil {
			t.Fatal(err)
		}
		got, err := tools.Probe(ctx, out)
		if err != nil {
			t.Fatal(err)
		}
		if got.Format != r.Format || got.SampleRateHz != SampleRate || got.Channels != c.channels {
			t.Errorf("%s %s: %+v", c.master, c.name, got)
		}
		if c.name == "mp3" && got.BitrateKbps < 126 || c.name == "mp3" && got.BitrateKbps > 132 {
			t.Errorf("%s mp3 bitrate = %d, want 128 CBR", c.master, got.BitrateKbps)
		}
		after, err := tools.Measure(ctx, out, got.Channels)
		if err != nil {
			t.Fatal(err)
		}
		want := before.IntegratedI
		if c.normalize {
			want = c.target
		}
		if math.Abs(after.IntegratedI-want) > 1.5 {
			t.Errorf("%s %s normalize=%v: %.1f LUFS, want about %.1f", c.master, c.name, c.normalize, after.IntegratedI, want)
		}
	}
}

func TestWaveform(t *testing.T) {
	w, err := tools.Waveform(context.Background(), fixture("tone-mono.wav"))
	if err != nil {
		t.Fatal(err)
	}
	if w.Version != 1 || w.DurationMs != 3000 || len(w.Peaks) != 300 {
		t.Fatalf("version %d, %d ms, %d peaks", w.Version, w.DurationMs, len(w.Peaks))
	}
	for _, p := range w.Peaks {
		if p < 5 || p > 20 { // lavfi's sine is 1/8 of full scale
			t.Fatalf("peak = %d", p)
		}
	}
	if got := reduce(make([]int, 100000), maxPeaks); len(got) != maxPeaks {
		t.Fatalf("long input: %d peaks", len(got))
	}
}
