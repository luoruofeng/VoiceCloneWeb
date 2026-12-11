package audio

import (
	"bytes"
	"context"
	"encoding/binary"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/luoruofeng/voice-clone-web/internal/domain"
)

func TestEvaluateRejectsBadSamples(t *testing.T) {
	base := domain.AudioProbe{Codec: "pcm_s16le", SampleRate: 24000, Channels: 1, DurationMS: 8000}
	cases := []struct {
		name  string
		probe domain.AudioProbe
		want  string
	}{
		{"too short", withDuration(base, 1000), "audio_too_short"},
		{"too long", withDuration(base, 31000), "audio_too_long"},
		{"low sample rate", withRate(base, 8000), "sample_rate_too_low"},
		{"too many channels", withChannels(base, 3), "too_many_channels"},
		{"too much silence", withSilence(base, 0.9), "too_much_silence"},
		{"clipping", withClipping(base, 0.5), "clipping_detected"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, notes, ok := domain.DefaultQualityThresholds().Evaluate(tc.probe)
			if ok {
				t.Fatalf("expected rejection, got notes=%v", notes)
			}
			found := false
			for _, note := range notes {
				if note == tc.want {
					found = true
					break
				}
			}
			if !found {
				t.Fatalf("notes = %v, want %q", notes, tc.want)
			}
		})
	}
}

func TestEvaluateAcceptsStereoForDownmix(t *testing.T) {
	probe := domain.AudioProbe{
		Codec: "pcm_s16le", SampleRate: 44100, Channels: 2, DurationMS: 8000,
	}
	if _, notes, ok := domain.DefaultQualityThresholds().Evaluate(probe); !ok {
		t.Fatalf("stereo must be accepted: it is downmixed to mono, notes=%v", notes)
	}
}

func TestProbeFileReadsRealAudio(t *testing.T) {
	requireFFmpeg(t)
	prober := NewProber()
	dir := t.TempDir()

	t.Run("8 kHz mono", func(t *testing.T) {
		path := writeWAV(t, filepath.Join(dir, "8k.wav"), 8000, 1, 2, false)
		probe, err := prober.ProbeFile(context.Background(), path)
		if err != nil {
			t.Fatalf("probe: %v", err)
		}
		if probe.SampleRate != 8000 || probe.Channels != 1 {
			t.Fatalf("probe = %d Hz %d ch, want 8000 Hz mono", probe.SampleRate, probe.Channels)
		}
		if _, notes, ok := domain.DefaultQualityThresholds().Evaluate(probe); ok {
			t.Fatalf("8 kHz must be rejected, notes=%v", notes)
		}
	})

	t.Run("stereo", func(t *testing.T) {
		path := writeWAV(t, filepath.Join(dir, "stereo.wav"), 24000, 2, 2, false)
		probe, err := prober.ProbeFile(context.Background(), path)
		if err != nil {
			t.Fatalf("probe: %v", err)
		}
		if probe.Channels != 2 {
			t.Fatalf("channels = %d, want 2", probe.Channels)
		}
	})

	t.Run("all silence", func(t *testing.T) {
		path := writeWAV(t, filepath.Join(dir, "silence.wav"), 24000, 1, 5, true)
		probe, err := prober.ProbeFile(context.Background(), path)
		if err != nil {
			t.Fatalf("probe: %v", err)
		}
		if probe.SilenceRatio < 0.9 {
			t.Fatalf("silence ratio = %.2f, want >= 0.9", probe.SilenceRatio)
		}
		if _, notes, ok := domain.DefaultQualityThresholds().Evaluate(probe); ok {
			t.Fatalf("all silence must be rejected, notes=%v", notes)
		}
	})

	t.Run("too long", func(t *testing.T) {
		path := writeWAV(t, filepath.Join(dir, "long.wav"), 8000, 1, 31, true)
		probe, err := prober.ProbeFile(context.Background(), path)
		if err != nil {
			t.Fatalf("probe: %v", err)
		}
		if probe.DurationMS < 30000 {
			t.Fatalf("duration = %d ms, want >= 30000", probe.DurationMS)
		}
	})

	t.Run("forged container header", func(t *testing.T) {
		path := filepath.Join(dir, "fake.wav")
		if err := os.WriteFile(path, []byte("RIFF....WAVEfmt fake audio payload"), 0o600); err != nil {
			t.Fatalf("write fake wav: %v", err)
		}
		if _, err := prober.ProbeFile(context.Background(), path); err == nil {
			t.Fatal("expected a probe error for a forged header")
		}
	})
}

func TestNormalizeTranscodesToModelInput(t *testing.T) {
	requireFFmpeg(t)
	prober := NewProber()
	dir := t.TempDir()
	src := writeWAV(t, filepath.Join(dir, "stereo-44k.wav"), 44100, 2, 4, false)
	dst := filepath.Join(dir, "reference.normalized")

	probe, err := prober.Normalize(context.Background(), src, dst)
	if err != nil {
		t.Fatalf("normalize: %v", err)
	}
	if probe.SampleRate != 24000 || probe.Channels != 1 {
		t.Fatalf("normalized = %d Hz %d ch, want 24000 Hz mono", probe.SampleRate, probe.Channels)
	}
	if probe.DurationMS < 3000 {
		t.Fatalf("normalized duration = %d ms, want >= 3000", probe.DurationMS)
	}
	if _, err := os.Stat(dst); err != nil {
		t.Fatalf("normalized file missing: %v", err)
	}
}

func requireFFmpeg(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe not installed")
	}
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
}

// writeWAV builds a valid PCM16 WAV so the probe/normalize path can be tested
// without shipping fixtures.
func writeWAV(t *testing.T, path string, rate, channels, seconds int, silent bool) string {
	t.Helper()
	samples := rate * seconds
	dataSize := samples * channels * 2
	var buf bytes.Buffer
	buf.WriteString("RIFF")
	writeLE(&buf, uint32(36+dataSize))
	buf.WriteString("WAVEfmt ")
	writeLE(&buf, uint32(16))
	writeLE(&buf, uint16(1))
	writeLE(&buf, uint16(channels))
	writeLE(&buf, uint32(rate))
	writeLE(&buf, uint32(rate*channels*2))
	writeLE(&buf, uint16(channels*2))
	writeLE(&buf, uint16(16))
	buf.WriteString("data")
	writeLE(&buf, uint32(dataSize))
	if silent {
		buf.Write(make([]byte, dataSize))
	} else {
		for i := 0; i < samples; i++ {
			value := int16(12000 * math.Sin(2*math.Pi*440*float64(i)/float64(rate)))
			for c := 0; c < channels; c++ {
				writeLE(&buf, value)
			}
		}
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatalf("write wav: %v", err)
	}
	return path
}

func writeLE(buf *bytes.Buffer, value any) {
	if err := binary.Write(buf, binary.LittleEndian, value); err != nil {
		panic(err)
	}
}

func withDuration(p domain.AudioProbe, ms int) domain.AudioProbe {
	p.DurationMS = ms
	return p
}

func withRate(p domain.AudioProbe, rate int) domain.AudioProbe {
	p.SampleRate = rate
	return p
}

func withChannels(p domain.AudioProbe, n int) domain.AudioProbe {
	p.Channels = n
	return p
}

func withSilence(p domain.AudioProbe, ratio float64) domain.AudioProbe {
	p.SilenceRatio = ratio
	return p
}
func withClipping(p domain.AudioProbe, ratio float64) domain.AudioProbe {
	p.Clipping = ratio
	return p
}
