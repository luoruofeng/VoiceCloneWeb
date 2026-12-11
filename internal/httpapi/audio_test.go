package httpapi

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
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

var testWAV = []byte("RIFF....WAVEfmt fake audio payload for download tests")

type audioEnv struct {
	handler http.Handler
	store   *store.SQLite
	files   *blobs.Store
	key     string
}

// newAudioEnv seeds a job whose only item already produced a file.
func newAudioEnv(t *testing.T) *audioEnv {
	t.Helper()
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "app.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	files, err := blobs.New(dir, []byte("audio-test-secret"))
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
	job := &domain.Job{
		ID: "j_test", VoiceID: "v_test", Status: domain.JobQueued, Total: 1, CreatedAt: time.Now(),
		Items: []*domain.Item{{JobID: "j_test", Index: 0, Text: "你好。", Status: domain.ItemQueued}},
	}
	if err := db.CreateJob(ctx, job); err != nil {
		t.Fatalf("create job: %v", err)
	}
	path, err := files.PrepareOutput("j_test", 0)
	if err != nil {
		t.Fatalf("prepare output: %v", err)
	}
	if err := os.WriteFile(path, testWAV, 0o600); err != nil {
		t.Fatalf("write output: %v", err)
	}
	if ok, err := db.ClaimItem(ctx, "j_test", 0); err != nil || !ok {
		t.Fatalf("claim = %v %v", ok, err)
	}
	if ok, err := db.FinishItem(ctx, "j_test", 0, path, 1200, nil); err != nil || !ok {
		t.Fatalf("finish = %v %v", ok, err)
	}

	queue, err := worker.New(worker.Options{Store: db, Blobs: files, TTS: tts.NewMock()})
	if err != nil {
		t.Fatalf("build worker: %v", err)
	}
	cfg := config.Default()
	server := New(Options{
		Config: cfg, Auth: security.NewAPIKeyValidator(cfg.Auth.APIKey),
		Limiter: ratelimit.NewMemory(), Store: db, Blobs: files,
		Worker: queue, Prober: fakeProcessor{},
	})
	return &audioEnv{handler: server.Handler(), store: db, files: files, key: cfg.Auth.APIKey}
}

func (e *audioEnv) get(t *testing.T, token string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/v1/audio/"+token, nil)
	req.Header.Set("X-Api-Key", e.key)
	rec := httptest.NewRecorder()
	e.handler.ServeHTTP(rec, req)
	return rec
}

func TestDownloadTamperedTokenIsGone(t *testing.T) {
	env := newAudioEnv(t)
	token := env.files.Sign("j_test", 0, time.Now().Add(15*time.Minute))
	// Flip the last byte of the signature.
	tampered := token[:len(token)-1] + "A"
	if tampered == token {
		tampered = token[:len(token)-1] + "B"
	}
	if rec := env.get(t, tampered); rec.Code != http.StatusGone {
		t.Fatalf("status = %d, want 410: %s", rec.Code, rec.Body.String())
	}
}

func TestDownloadExpiredTokenIsGone(t *testing.T) {
	env := newAudioEnv(t)
	token := env.files.Sign("j_test", 0, time.Now().Add(-time.Minute))
	if rec := env.get(t, token); rec.Code != http.StatusGone {
		t.Fatalf("status = %d, want 410: %s", rec.Code, rec.Body.String())
	}
}

func TestDownloadTwiceWithinGrace(t *testing.T) {
	env := newAudioEnv(t)
	token := env.files.Sign("j_test", 0, time.Now().Add(15*time.Minute))

	first := env.get(t, token)
	if first.Code != http.StatusOK {
		t.Fatalf("first status = %d: %s", first.Code, first.Body.String())
	}
	if first.Body.String() != string(testWAV) {
		t.Fatalf("body = %q, want %q", first.Body.String(), testWAV)
	}
	// Downloading marks the item but never deletes the file: the cleaner owns
	// deletion, after the grace period.
	second := env.get(t, token)
	if second.Code != http.StatusOK {
		t.Fatalf("second status = %d, want 200 (grace period)", second.Code)
	}
	if _, err := os.Stat(filepath.Join(env.files.Root(), "out", "j_test", "0.wav")); err != nil {
		t.Fatalf("file must still exist: %v", err)
	}
	job, err := env.store.GetJob(context.Background(), "j_test")
	if err != nil {
		t.Fatalf("get job: %v", err)
	}
	if job.Items[0].DownloadedAt == nil {
		t.Fatal("downloaded_at must be recorded after a complete transfer")
	}
}

// brokenWriter fails on the first write, which is how an interrupted download
// looks to the handler.
type brokenWriter struct{ header http.Header }

func (b *brokenWriter) Header() http.Header {
	if b.header == nil {
		b.header = http.Header{}
	}
	return b.header
}
func (b *brokenWriter) Write([]byte) (int, error) { return 0, errors.New("client went away") }
func (b *brokenWriter) WriteHeader(int)           {}

func TestInterruptedDownloadKeepsFile(t *testing.T) {
	env := newAudioEnv(t)
	token := env.files.Sign("j_test", 0, time.Now().Add(15*time.Minute))

	req := httptest.NewRequest(http.MethodGet, "/v1/audio/"+token, nil)
	req.Header.Set("X-Api-Key", env.key)
	env.handler.ServeHTTP(&brokenWriter{}, req)

	if _, err := os.Stat(filepath.Join(env.files.Root(), "out", "j_test", "0.wav")); err != nil {
		t.Fatalf("interrupted transfer must keep the file: %v", err)
	}
	job, err := env.store.GetJob(context.Background(), "j_test")
	if err != nil {
		t.Fatalf("get job: %v", err)
	}
	if job.Items[0].DownloadedAt != nil {
		t.Fatal("an interrupted transfer must not be marked as downloaded")
	}
}

func TestDownloadAfterPurgeIsGone(t *testing.T) {
	env := newAudioEnv(t)
	token := env.files.Sign("j_test", 0, time.Now().Add(15*time.Minute))
	if _, err := env.store.PurgeOutputs(context.Background(), time.Now().Add(2*time.Hour), 0, time.Hour); err != nil {
		t.Fatalf("purge: %v", err)
	}
	if err := env.files.RemoveOutput("j_test", 0); err != nil {
		t.Fatalf("remove output: %v", err)
	}
	rec := env.get(t, token)
	if rec.Code != http.StatusGone {
		t.Fatalf("status = %d, want 410", rec.Code)
	}
	if body, _ := io.ReadAll(rec.Body); len(body) == 0 {
		t.Fatal("410 must carry a JSON error body")
	}
}
