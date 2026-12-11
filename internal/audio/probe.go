// Package audio inspects reference audio with ffprobe/ffmpeg in a constrained
// subprocess. Client supplied metadata is never trusted: container, codec,
// duration, sample rate, silence and clipping are measured locally.
package audio

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/luoruofeng/voice-clone-web/internal/domain"
)

// Prober runs ffprobe/ffmpeg with strict resource limits.
type Prober struct {
	FFprobePath      string
	FFmpegPath       string
	Timeout          time.Duration
	TranscodeTimeout time.Duration
}

// NewProber returns a prober with production safe defaults.
func NewProber() *Prober {
	return &Prober{
		FFprobePath:      "ffprobe",
		FFmpegPath:       "ffmpeg",
		Timeout:          10 * time.Second,
		TranscodeTimeout: 60 * time.Second,
	}
}

type ffprobeOutput struct {
	Format struct {
		Duration   string `json:"duration"`
		Size       string `json:"size"`
		FormatName string `json:"format_name"`
	} `json:"format"`
	Streams []struct {
		CodecType  string `json:"codec_type"`
		CodecName  string `json:"codec_name"`
		SampleRate string `json:"sample_rate"`
		Channels   int    `json:"channels"`
		Duration   string `json:"duration"`
	} `json:"streams"`
}

// ProbeFile inspects a local file.
func (p *Prober) ProbeFile(ctx context.Context, path string) (domain.AudioProbe, error) {
	timeout := p.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	probeCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	args := []string{
		"-v", "error",
		"-print_format", "json",
		"-show_format",
		"-show_streams",
		"-i", path,
	}
	cmd := exec.CommandContext(probeCtx, p.FFprobePath, args...)
	cmd.WaitDelay = 2 * time.Second
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &limitedWriter{w: &stdout, limit: 1 << 20}
	cmd.Stderr = &limitedWriter{w: &stderr, limit: 64 << 10}
	if err := cmd.Run(); err != nil {
		if probeCtx.Err() != nil {
			return domain.AudioProbe{}, domain.NewError(domain.CodeInvalidArgument, "audio probe timed out")
		}
		return domain.AudioProbe{}, domain.NewError(domain.CodeInvalidArgument, "unsupported or corrupt audio: %s", firstLine(stderr.String()))
	}

	var out ffprobeOutput
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		return domain.AudioProbe{}, domain.NewError(domain.CodeInvalidArgument, "audio metadata could not be parsed")
	}

	probe := domain.AudioProbe{Container: out.Format.FormatName}
	found := false
	for _, s := range out.Streams {
		if s.CodecType != "audio" {
			continue
		}
		found = true
		probe.Codec = s.CodecName
		probe.SampleRate, _ = strconv.Atoi(s.SampleRate)
		probe.Channels = s.Channels
		break
	}
	if !found {
		return domain.AudioProbe{}, domain.NewError(domain.CodeInvalidArgument, "file contains no audio stream")
	}
	durationMs := 0
	if d, err := strconv.ParseFloat(out.Format.Duration, 64); err == nil {
		durationMs = int(d * 1000)
	}
	probe.DurationMS = durationMs
	probe.SizeBytes, _ = strconv.ParseInt(out.Format.Size, 10, 64)

	// Silence and peak level are measured by ffmpeg. Failures here downgrade to
	// warnings: they must not make an otherwise valid file unusable, but the
	// operator should see that the quality signal is missing.
	silentMS, peak, err := p.measure(probeCtx, path)
	if err != nil {
		probe.Warnings = append(probe.Warnings, "quality_measurement_unavailable")
	} else {
		// silencedetect only closes a silence period when sound resumes, so a
		// fully silent file reports nothing. A near-silent peak is the reliable
		// signal in that case.
		if peak <= -50 {
			silentMS = float64(probe.DurationMS)
		}
		if probe.DurationMS > 0 {
			probe.SilenceRatio = silentMS / float64(probe.DurationMS)
			if probe.SilenceRatio > 1 {
				probe.SilenceRatio = 1
			}
		}
		if peak > -0.2 {
			probe.Clipping = 0.1
		}
	}
	if probe.SampleRate == 0 || probe.Channels == 0 || probe.DurationMS == 0 {
		return domain.AudioProbe{}, domain.NewError(domain.CodeInvalidArgument, "audio stream metadata is incomplete")
	}
	return probe, nil
}

// Normalize transcodes src into the model's native input format: 24 kHz mono
// 16-bit PCM WAV with leading and trailing silence trimmed. The result is
// probed again, so a broken transcode is never committed as a usable voice.
func (p *Prober) Normalize(ctx context.Context, src, dst string) (domain.AudioProbe, error) {
	timeout := p.TranscodeTimeout
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	transcodeCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	// Trim leading silence, reverse, trim again, reverse back: this removes
	// only the head and tail without cutting internal pauses.
	const trim = "silenceremove=start_periods=1:start_duration=0.05:start_threshold=-50dB," +
		"areverse,silenceremove=start_periods=1:start_duration=0.05:start_threshold=-50dB,areverse"
	args := []string{
		"-hide_banner", "-nostdin", "-v", "error", "-y",
		"-i", src,
		"-af", trim,
		"-ac", "1", "-ar", "24000", "-c:a", "pcm_s16le", "-f", "wav",
		dst,
	}
	cmd := exec.CommandContext(transcodeCtx, p.FFmpegPath, args...)
	cmd.WaitDelay = 2 * time.Second
	var stderr bytes.Buffer
	cmd.Stdout = io.Discard
	cmd.Stderr = &limitedWriter{w: &stderr, limit: 64 << 10}
	if err := cmd.Run(); err != nil {
		_ = os.Remove(dst)
		if transcodeCtx.Err() != nil {
			return domain.AudioProbe{}, fmt.Errorf("audio normalize timed out")
		}
		return domain.AudioProbe{}, fmt.Errorf("audio normalize failed: %s", firstLine(stderr.String()))
	}
	probe, err := p.ProbeFile(ctx, dst)
	if err != nil {
		_ = os.Remove(dst)
		return domain.AudioProbe{}, fmt.Errorf("normalized audio is invalid: %w", err)
	}
	if probe.SampleRate != 24000 || probe.Channels != 1 || probe.DurationMS <= 0 {
		_ = os.Remove(dst)
		return domain.AudioProbe{}, fmt.Errorf("normalized audio has unexpected stream: %s", Describe(probe))
	}
	return probe, nil
}

func (p *Prober) measure(ctx context.Context, path string) (silentMS float64, peakDB float64, err error) {
	args := []string{
		"-hide_banner", "-nostdin", "-v", "info",
		"-i", path,
		"-af", "silencedetect=n=-50dB:d=0.5,volumedetect",
		"-f", "null", "-",
	}
	cmd := exec.CommandContext(ctx, p.FFmpegPath, args...)
	cmd.WaitDelay = 2 * time.Second
	var stderr bytes.Buffer
	cmd.Stdout = io.Discard
	cmd.Stderr = &limitedWriter{w: &stderr, limit: 256 << 10}
	if err := cmd.Run(); err != nil {
		return 0, 0, err
	}
	text := stderr.String()
	var silentMs float64
	for _, line := range strings.Split(text, "\n") {
		if idx := strings.Index(line, "silence_duration:"); idx >= 0 {
			if secs, err := strconv.ParseFloat(strings.TrimSpace(line[idx+len("silence_duration:"):]), 64); err == nil {
				silentMs += secs * 1000
			}
		}
	}
	if idx := strings.Index(text, "max_volume:"); idx >= 0 {
		rest := strings.TrimSpace(text[idx+len("max_volume:"):])
		fields := strings.Fields(rest)
		if len(fields) > 0 {
			peakDB, _ = strconv.ParseFloat(fields[0], 64)
		}
	}
	return silentMs, peakDB, nil
}

type limitedWriter struct {
	w     io.Writer
	limit int
	n     int
}

func (l *limitedWriter) Write(p []byte) (int, error) {
	if l.n >= l.limit {
		return len(p), nil
	}
	remaining := l.limit - l.n
	if len(p) > remaining {
		if _, err := l.w.Write(p[:remaining]); err != nil {
			return 0, err
		}
		l.n = l.limit
		return len(p), nil
	}
	n, err := l.w.Write(p)
	l.n += n
	return n, err
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if idx := strings.IndexByte(s, '\n'); idx >= 0 {
		s = s[:idx]
	}
	if len(s) > 200 {
		s = s[:200]
	}
	return s
}

// Available reports whether ffprobe can be executed at all.
func (p *Prober) Available() bool {
	_, err := exec.LookPath(p.FFprobePath)
	return err == nil
}

// Describe renders a probe for logs.
func Describe(probe domain.AudioProbe) string {
	return fmt.Sprintf("%s/%s %dHz %dch %.2fs silence=%.2f clip=%.2f",
		probe.Container, probe.Codec, probe.SampleRate, probe.Channels, probe.Duration(), probe.SilenceRatio, probe.Clipping)
}
