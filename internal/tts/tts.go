// Package tts talks to the Qwen3-TTS worker. The worker and the API share the
// data directory, so audio moves as file paths instead of protobuf bytes.
package tts

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"sync"
	"time"
)

// Request is one synthesis call. Audio never travels inside the request: the
// worker reads the reference from the shared data directory and writes the
// result to OutputPath.
type Request struct {
	VoiceID          string
	ReferencePath    string
	ReferenceSHA256  string
	Transcript       string
	Text             string
	Language         string
	Format           string
	SampleRate       int
	OutputPath       string
	MaxOutputSeconds int
}

// Result carries what the control plane needs to expose the file.
type Result struct {
	DurationMS int
	SampleRate int
}

// Client is the only inference port. One engine is enough for the minimal
// deployment: there is no routing and no cross engine fallback.
type Client interface {
	Synthesize(ctx context.Context, req Request) (Result, error)
	Health(ctx context.Context) error
	// Available reports whether the client would accept a call right now. It is
	// how an open breaker becomes a fast 503 instead of a queued job that can
	// only fail.
	Available() error
	Close() error
}

// ErrUnavailable is returned while the breaker is open.
var ErrUnavailable = errors.New("tts: model unavailable")

// ErrTimeout marks a call that exceeded the per-item budget.
var ErrTimeout = errors.New("tts: synthesis timed out")

// ErrOutputInvalid marks audio the worker refused to hand out: it could not be
// decoded, was silent or had an implausible duration.
var ErrOutputInvalid = errors.New("tts: invalid output")

// Mock writes a valid WAV file so the whole pipeline runs without a GPU.
type Mock struct {
	mu       sync.Mutex
	latency  time.Duration
	failNext int
	calls    int
}

// NewMock returns a mock client.
func NewMock() *Mock { return &Mock{} }

// SetLatency configures artificial latency in tests.
func (m *Mock) SetLatency(d time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.latency = d
}

// FailNext makes the next n calls fail.
func (m *Mock) FailNext(n int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.failNext = n
}

// Calls reports how many synthesise calls were served.
func (m *Mock) Calls() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.calls
}

// Synthesize implements Client.
func (m *Mock) Synthesize(ctx context.Context, req Request) (Result, error) {
	m.mu.Lock()
	latency, shouldFail := m.latency, m.failNext > 0
	if shouldFail {
		m.failNext--
	}
	m.calls++
	m.mu.Unlock()
	if latency > 0 {
		select {
		case <-time.After(latency):
		case <-ctx.Done():
			return Result{}, ErrTimeout
		}
	}
	if shouldFail {
		return Result{}, errors.New("tts: mock failure")
	}
	if req.OutputPath == "" {
		return Result{}, errors.New("tts: empty output path")
	}
	// Roughly one second of audio per 10 runes, bounded so tests stay fast.
	runes := len([]rune(req.Text))
	if runes < 5 {
		runes = 5
	}
	seconds := float64(runes) / 10
	if seconds > 30 {
		seconds = 30
	}
	rate := req.SampleRate
	if rate <= 0 {
		rate = 24000
	}
	audio := renderWAV(rate, seconds)
	if err := os.WriteFile(req.OutputPath, audio, 0o640); err != nil {
		return Result{}, fmt.Errorf("tts: write mock output: %w", err)
	}
	return Result{DurationMS: int(seconds * 1000), SampleRate: rate}, nil
}

// Health implements Client.
func (m *Mock) Health(context.Context) error { return nil }

// Available implements Client.
func (m *Mock) Available() error { return nil }

// Close implements Client.
func (m *Mock) Close() error { return nil }

// renderWAV builds a 16 bit mono PCM WAV with a quiet tone so the file is both
// decodable and non silent.
func renderWAV(sampleRate int, seconds float64) []byte {
	samples := int(float64(sampleRate) * seconds)
	if samples < 1 {
		samples = 1
	}
	dataLen := samples * 2
	out := make([]byte, 44+dataLen)
	copy(out[0:4], "RIFF")
	writeLE32(out[4:8], uint32(36+dataLen))
	copy(out[8:12], "WAVE")
	copy(out[12:16], "fmt ")
	writeLE32(out[16:20], 16)
	writeLE16(out[20:22], 1)
	writeLE16(out[22:24], 1)
	writeLE32(out[24:28], uint32(sampleRate))
	writeLE32(out[28:32], uint32(sampleRate*2))
	writeLE16(out[32:34], 2)
	writeLE16(out[34:36], 16)
	copy(out[36:40], "data")
	writeLE32(out[40:44], uint32(dataLen))
	for i := 0; i < samples; i++ {
		// 220 Hz sine at ~-20 dBFS.
		v := int16(3000 * math.Sin(2*math.Pi*220*float64(i)/float64(sampleRate)))
		out[44+2*i] = byte(v)
		out[45+2*i] = byte(v >> 8)
	}
	return out
}

func writeLE32(b []byte, v uint32) {
	b[0], b[1], b[2], b[3] = byte(v), byte(v>>8), byte(v>>16), byte(v>>24)
}

func writeLE16(b []byte, v uint16) {
	b[0], b[1] = byte(v), byte(v>>8)
}
