package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/luoruofeng/voice-clone-web/internal/blobs"
	"github.com/luoruofeng/voice-clone-web/internal/config"
	"github.com/luoruofeng/voice-clone-web/internal/domain"
	"github.com/luoruofeng/voice-clone-web/internal/ratelimit"
	"github.com/luoruofeng/voice-clone-web/internal/security"
	"github.com/luoruofeng/voice-clone-web/internal/store"
	"github.com/luoruofeng/voice-clone-web/internal/tts"
	"github.com/luoruofeng/voice-clone-web/internal/worker"
)

// unavailableTTS reports an open breaker, which is what the API must turn into
// a fast 503 instead of accepting work that cannot be rendered.
type unavailableTTS struct{}

func (unavailableTTS) Synthesize(context.Context, tts.Request) (tts.Result, error) {
	return tts.Result{}, tts.ErrUnavailable
}
func (unavailableTTS) Health(context.Context) error { return nil }
func (unavailableTTS) Available() error             { return tts.ErrUnavailable }
func (unavailableTTS) Close() error                 { return nil }

func TestModelUnavailableRejectsSubmission(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "app.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	files, err := blobs.New(dir, []byte("jobs-test-secret"))
	if err != nil {
		t.Fatalf("open blobs: %v", err)
	}
	ctx := context.Background()
	if err := db.CreateVoice(ctx, &domain.Voice{
		ID: "v_test", SamplePath: filepath.Join(dir, "ref.wav"), SampleSHA256: "abc",
		DurationMS: 8000, SampleRate: 24000, CreatedAt: time.Now(),
	}); err != nil {
		t.Fatalf("create voice: %v", err)
	}
	queue, err := worker.New(worker.Options{Store: db, Blobs: files, TTS: tts.NewMock()})
	if err != nil {
		t.Fatalf("build worker: %v", err)
	}
	cfg := config.Default()
	server := New(Options{
		Config: cfg, Auth: security.NewAPIKeyValidator(cfg.Auth.APIKey),
		Limiter: ratelimit.NewMemory(), Store: db, Blobs: files,
		Worker: queue, Prober: fakeProcessor{}, TTS: unavailableTTS{},
	})
	ts := httptest.NewServer(server.Handler())
	t.Cleanup(ts.Close)

	body, _ := json.Marshal(map[string]any{"voice_id": "v_test", "texts": []string{"你好。"}})
	req, err := http.NewRequest(http.MethodPost, ts.URL+"/v1/jobs", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("X-Api-Key", cfg.Auth.APIKey)
	req.Header.Set("Content-Type", "application/json")
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503: %s", resp.StatusCode, raw)
	}
	if got := resp.Header.Get("Retry-After"); got != "30" {
		t.Fatalf("Retry-After = %q, want 30", got)
	}
	if !bytes.Contains(raw, []byte("MODEL_UNAVAILABLE")) {
		t.Fatalf("body = %s, want MODEL_UNAVAILABLE", raw)
	}
	queued, err := db.QueuedJobs(ctx)
	if err != nil {
		t.Fatalf("queued jobs: %v", err)
	}
	if len(queued) != 0 {
		t.Fatalf("queued = %v, want no job written", queued)
	}
}
