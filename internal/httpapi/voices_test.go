package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/luoruofeng/voice-clone-web/internal/blobs"
	"github.com/luoruofeng/voice-clone-web/internal/config"
	"github.com/luoruofeng/voice-clone-web/internal/domain"
	"github.com/luoruofeng/voice-clone-web/internal/ratelimit"
	"github.com/luoruofeng/voice-clone-web/internal/security"
	"github.com/luoruofeng/voice-clone-web/internal/store"
)

// fakeProcessor returns canned probe results and copies the sample instead of
// transcoding, so upload validation can be tested without ffmpeg installed.
type fakeProcessor struct {
	probe        domain.AudioProbe
	probeErr     error
	normalized   domain.AudioProbe
	normalizeErr error
}

func (f fakeProcessor) ProbeFile(_ context.Context, _ string) (domain.AudioProbe, error) {
	return f.probe, f.probeErr
}

func (f fakeProcessor) Normalize(_ context.Context, src, dst string) (domain.AudioProbe, error) {
	if f.normalizeErr != nil {
		return domain.AudioProbe{}, f.normalizeErr
	}
	data, err := os.ReadFile(src)
	if err != nil {
		return domain.AudioProbe{}, err
	}
	if err := os.WriteFile(dst, data, 0o600); err != nil {
		return domain.AudioProbe{}, err
	}
	if f.normalized.SampleRate == 0 {
		return domain.AudioProbe{SampleRate: 24000, Channels: 1, DurationMS: 8000}, nil
	}
	return f.normalized, nil
}

func newUploadEnv(t *testing.T, processor AudioProcessor) (*httptest.Server, string) {
	t.Helper()
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "app.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	files, err := blobs.New(dir, []byte("upload-test-secret"))
	if err != nil {
		t.Fatalf("open blobs: %v", err)
	}
	cfg := config.Default()
	server := New(Options{
		Config:  cfg,
		Auth:    security.NewAPIKeyValidator(cfg.Auth.APIKey),
		Limiter: ratelimit.NewMemory(),
		Store:   db,
		Blobs:   files,
		Prober:  processor,
	})
	ts := httptest.NewServer(server.Handler())
	t.Cleanup(ts.Close)
	return ts, dir
}

func uploadSample(t *testing.T, ts *httptest.Server, payload string) (int, string) {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("file", "reference.wav")
	if err != nil {
		t.Fatalf("multipart: %v", err)
	}
	if _, err := part.Write([]byte(payload)); err != nil {
		t.Fatalf("write part: %v", err)
	}
	if err := writer.WriteField("name", "我的声音"); err != nil {
		t.Fatalf("write name: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close writer: %v", err)
	}

	req, err := http.NewRequest(http.MethodPost, ts.URL+"/v1/voices", &body)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("X-Api-Key", config.DefaultAPIKey)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatalf("upload: %v", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(raw)
}

func TestCreateVoiceRejectsUnusableAudio(t *testing.T) {
	base := domain.AudioProbe{
		Codec: "pcm_s16le", Container: "wav", SampleRate: 44100, Channels: 1,
		DurationMS: 8000, SilenceRatio: 0.1,
	}
	cases := []struct {
		name      string
		processor AudioProcessor
		want      string
	}{
		{
			name:      "forged container header",
			processor: fakeProcessor{probeErr: errors.New("unsupported or corrupt audio: Invalid data")},
			want:      "unsupported_format",
		},
		{
			name:      "unsupported codec",
			processor: fakeProcessor{probe: withProbeCodec(base, "amr_nb")},
			want:      "unsupported_format",
		},
		{
			name:      "too short",
			processor: fakeProcessor{probe: withProbeDuration(base, 1000)},
			want:      "audio_too_short",
		},
		{
			name:      "too long",
			processor: fakeProcessor{probe: withProbeDuration(base, 31000)},
			want:      "audio_too_long",
		},
		{
			name:      "sample rate too low",
			processor: fakeProcessor{probe: withProbeRate(base, 8000)},
			want:      "sample_rate_too_low",
		},
		{
			name:      "too many channels",
			processor: fakeProcessor{probe: withProbeChannels(base, 3)},
			want:      "too_many_channels",
		},
		{
			name:      "too much silence",
			processor: fakeProcessor{probe: withProbeSilence(base, 0.9)},
			want:      "too_much_silence",
		},
		{
			name:      "clipping",
			processor: fakeProcessor{probe: withProbeClipping(base, 0.5)},
			want:      "clipping_detected",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ts, dir := newUploadEnv(t, tc.processor)
			status, body := uploadSample(t, ts, "RIFF....WAVEfmt fake audio payload")
			if status != http.StatusUnprocessableEntity {
				t.Fatalf("status = %d, want 422: %s", status, body)
			}
			if !strings.Contains(body, tc.want) {
				t.Fatalf("body = %s, want reason %q", body, tc.want)
			}
			entries, err := os.ReadDir(filepath.Join(dir, "voices"))
			if err != nil {
				t.Fatalf("read voices dir: %v", err)
			}
			if len(entries) != 0 {
				t.Fatalf("rejected upload left %d voice dirs behind", len(entries))
			}
		})
	}
}

func TestCreateVoiceNormalizesSample(t *testing.T) {
	processor := fakeProcessor{
		probe: domain.AudioProbe{
			Codec: "pcm_s16le", Container: "wav", SampleRate: 44100, Channels: 2,
			DurationMS: 8000, SilenceRatio: 0.1,
		},
		normalized: domain.AudioProbe{SampleRate: 24000, Channels: 1, DurationMS: 7500},
	}
	ts, dir := newUploadEnv(t, processor)
	status, body := uploadSample(t, ts, "RIFF....WAVEfmt fake audio payload")
	if status != http.StatusCreated {
		t.Fatalf("status = %d, want 201: %s", status, body)
	}

	var created struct {
		VoiceID    string `json:"voice_id"`
		Status     string `json:"status"`
		DurationMS int    `json:"duration_ms"`
		SampleRate int    `json:"sample_rate"`
	}
	if err := json.Unmarshal([]byte(body), &created); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if created.Status != "ready" || created.SampleRate != 24000 || created.DurationMS != 7500 {
		t.Fatalf("response = %+v, want ready/24000/7500", created)
	}

	voiceDir := filepath.Join(dir, "voices", created.VoiceID)
	if _, err := os.Stat(filepath.Join(voiceDir, "reference.wav")); err != nil {
		t.Fatalf("reference.wav missing: %v", err)
	}
	for _, leftover := range []string{"reference.staging", "reference.normalized"} {
		if _, err := os.Stat(filepath.Join(voiceDir, leftover)); !os.IsNotExist(err) {
			t.Fatalf("%s should have been cleaned up", leftover)
		}
	}
}

// TestCreateVoiceRejectsOversizedUpload covers the 100 MB case: the response is
// 413 (not 400) and nothing is left in data/voices.
func TestCreateVoiceRejectsOversizedUpload(t *testing.T) {
	ts, dir := newUploadEnv(t, fakeProcessor{probe: domain.AudioProbe{
		Codec: "pcm_s16le", Container: "wav", SampleRate: 24000, Channels: 1,
		DurationMS: 8000, SilenceRatio: 0.1,
	}})

	// One byte over the configured 20 MiB limit is enough to prove the branch;
	// the payload is streamed, so this does not need a 100 MB fixture.
	limit := config.Default().Storage.MaxUploadBytes
	status, body := uploadSample(t, ts, strings.Repeat("x", int(limit)+1))
	if status != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want 413: %s", status, body)
	}
	if !strings.Contains(body, "PAYLOAD_TOO_LARGE") {
		t.Fatalf("body = %s, want PAYLOAD_TOO_LARGE", body)
	}

	entries, err := os.ReadDir(filepath.Join(dir, "voices"))
	if err != nil {
		t.Fatalf("read voices dir: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("rejected upload left %d voice dirs behind", len(entries))
	}
}

func withProbeDuration(p domain.AudioProbe, ms int) domain.AudioProbe {
	p.DurationMS = ms
	return p
}

func withProbeRate(p domain.AudioProbe, rate int) domain.AudioProbe {
	p.SampleRate = rate
	return p
}

func withProbeChannels(p domain.AudioProbe, n int) domain.AudioProbe {
	p.Channels = n
	return p
}

func withProbeSilence(p domain.AudioProbe, ratio float64) domain.AudioProbe {
	p.SilenceRatio = ratio
	return p
}

func withProbeClipping(p domain.AudioProbe, ratio float64) domain.AudioProbe {
	p.Clipping = ratio
	return p
}

func withProbeCodec(p domain.AudioProbe, codec string) domain.AudioProbe {
	p.Codec = codec
	return p
}
