package worker

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/luoruofeng/voice-clone-web/internal/blobs"
	"github.com/luoruofeng/voice-clone-web/internal/domain"
	"github.com/luoruofeng/voice-clone-web/internal/store"
	"github.com/luoruofeng/voice-clone-web/internal/tts"
)

// blockingTTS holds the first synthesis call until released, which lets the
// test cancel the worker context while an item is on the "GPU".
type blockingTTS struct {
	started chan struct{}
	release chan struct{}
	calls   atomic.Int32
}

func newBlockingTTS() *blockingTTS {
	return &blockingTTS{started: make(chan struct{}, 1), release: make(chan struct{})}
}

func (b *blockingTTS) Synthesize(_ context.Context, req tts.Request) (tts.Result, error) {
	b.calls.Add(1)
	select {
	case b.started <- struct{}{}:
	default:
	}
	<-b.release
	if err := os.WriteFile(req.OutputPath, []byte("RIFF....WAVEfmt fake audio"), 0o600); err != nil {
		return tts.Result{}, err
	}
	return tts.Result{DurationMS: 1000, SampleRate: 24000}, nil
}

func (*blockingTTS) Health(context.Context) error { return nil }
func (*blockingTTS) Available() error             { return nil }
func (*blockingTTS) Close() error                 { return nil }

// countingTTS records how often each text was rendered, which is how the tests
// detect a job that is processed twice after a duplicate queue entry.
type countingTTS struct {
	mu    sync.Mutex
	calls map[string]int
}

func newCountingTTS() *countingTTS { return &countingTTS{calls: map[string]int{}} }

func (c *countingTTS) Synthesize(_ context.Context, req tts.Request) (tts.Result, error) {
	c.mu.Lock()
	c.calls[req.Text]++
	c.mu.Unlock()
	if err := os.WriteFile(req.OutputPath, []byte("RIFF....WAVEfmt fake audio"), 0o600); err != nil {
		return tts.Result{}, err
	}
	return tts.Result{DurationMS: 1000, SampleRate: 24000}, nil
}

func (c *countingTTS) snapshot() map[string]int {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make(map[string]int, len(c.calls))
	for text, n := range c.calls {
		out[text] = n
	}
	return out
}

func (*countingTTS) Health(context.Context) error { return nil }
func (*countingTTS) Available() error             { return nil }
func (*countingTTS) Close() error                 { return nil }

// newWorkerEnv builds the store, the data directory and a test voice.
func newWorkerEnv(t *testing.T) (*store.SQLite, *blobs.Store) {
	t.Helper()
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "app.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	files, err := blobs.New(dir, []byte("worker-test-secret"))
	if err != nil {
		t.Fatalf("open blobs: %v", err)
	}
	if err := db.CreateVoice(context.Background(), &domain.Voice{
		ID: "v_test", Name: "test", SamplePath: filepath.Join(dir, "voice.wav"),
		SampleSHA256: "deadbeef", DurationMS: 8000, SampleRate: 24000, CreatedAt: time.Now(),
	}); err != nil {
		t.Fatalf("create voice: %v", err)
	}
	return db, files
}

func createJob(t *testing.T, db domain.Store, id string, texts ...string) {
	t.Helper()
	job := &domain.Job{
		ID: id, VoiceID: "v_test", Status: domain.JobQueued, Total: len(texts), CreatedAt: time.Now(),
	}
	for i, text := range texts {
		job.Items = append(job.Items, &domain.Item{JobID: id, Index: i, Text: text, Status: domain.ItemQueued})
	}
	if err := db.CreateJob(context.Background(), job); err != nil {
		t.Fatalf("create job %s: %v", id, err)
	}
}

func waitSettled(t *testing.T, db domain.Store, ids []string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		pending := 0
		for _, id := range ids {
			job, err := db.GetJob(context.Background(), id)
			if err != nil {
				t.Fatalf("get job %s: %v", id, err)
			}
			switch job.Status {
			case domain.JobSucceeded, domain.JobPartial, domain.JobFailed, domain.JobExpired:
			default:
				pending++
			}
		}
		if pending == 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("jobs did not settle within the deadline")
}

func TestShutdownFinishesCurrentItemThenStops(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "app.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	files, err := blobs.New(dir, []byte("worker-test-secret"))
	if err != nil {
		t.Fatalf("open blobs: %v", err)
	}
	ctx := context.Background()
	if err := db.CreateVoice(ctx, &domain.Voice{
		ID: "v_test", Name: "test", SamplePath: filepath.Join(dir, "voice.wav"),
		SampleSHA256: "deadbeef", DurationMS: 8000, SampleRate: 24000, CreatedAt: time.Now(),
	}); err != nil {
		t.Fatalf("create voice: %v", err)
	}
	job := &domain.Job{
		ID: "j_test", VoiceID: "v_test", Status: domain.JobQueued, Total: 2, CreatedAt: time.Now(),
		Items: []*domain.Item{
			{JobID: "j_test", Index: 0, Text: "第一段", Status: domain.ItemQueued},
			{JobID: "j_test", Index: 1, Text: "第二段", Status: domain.ItemQueued},
		},
	}
	if err := db.CreateJob(ctx, job); err != nil {
		t.Fatalf("create job: %v", err)
	}

	engine := newBlockingTTS()
	w, err := New(Options{
		Store: db, Blobs: files, TTS: engine,
		Concurrency: 1, QueueSize: 4, ItemTimeout: 10 * time.Second,
	})
	if err != nil {
		t.Fatalf("build worker: %v", err)
	}
	runCtx, cancel := context.WithCancel(context.Background())
	w.Start(runCtx)
	if !w.TryEnqueue(job.ID) {
		t.Fatal("enqueue failed")
	}

	select {
	case <-engine.started:
	case <-time.After(5 * time.Second):
		t.Fatal("synthesis did not start")
	}
	// Signal shutdown while item 0 is in flight, then let it finish.
	cancel()
	close(engine.release)

	waitCtx, waitCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer waitCancel()
	if err := w.WaitContext(waitCtx); err != nil {
		t.Fatalf("worker did not drain: %v", err)
	}

	got, err := db.GetJob(context.Background(), job.ID)
	if err != nil {
		t.Fatalf("get job: %v", err)
	}
	if got.Done != 1 {
		t.Fatalf("done = %d, want 1 (only the in-flight item)", got.Done)
	}
	if got.Items[0].Status != domain.ItemSucceeded {
		t.Fatalf("item 0 = %s, want succeeded", got.Items[0].Status)
	}
	if got.Items[1].Status != domain.ItemQueued {
		t.Fatalf("item 1 = %s, want queued for restart", got.Items[1].Status)
	}
	if got.Status != domain.JobRunning {
		t.Fatalf("job = %s, want running until the rest is retried", got.Status)
	}
	if calls := engine.calls.Load(); calls != 1 {
		t.Fatalf("synthesis calls = %d, want 1", calls)
	}
}

// TestConcurrentJobsRenderEachItemOnce submits 20 jobs at the same time and
// checks that every text is rendered exactly once and every item keeps its own
// state: a duplicate queue entry or a shared claim must show up here.
func TestConcurrentJobsRenderEachItemOnce(t *testing.T) {
	db, files := newWorkerEnv(t)
	engine := newCountingTTS()
	w, err := New(Options{
		Store: db, Blobs: files, TTS: engine,
		Concurrency: 1, QueueSize: 64, ItemTimeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatalf("build worker: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w.Start(ctx)

	const jobCount, perJob = 20, 3
	ids := make([]string, 0, jobCount)
	texts := make([]string, 0, jobCount*perJob)
	for j := 0; j < jobCount; j++ {
		id := fmt.Sprintf("j_%02d", j)
		own := make([]string, 0, perJob)
		for i := 0; i < perJob; i++ {
			own = append(own, fmt.Sprintf("job %02d text %d", j, i))
		}
		createJob(t, db, id, own...)
		ids = append(ids, id)
		texts = append(texts, own...)
	}

	var wg sync.WaitGroup
	for _, id := range ids {
		wg.Add(1)
		go func(jobID string) {
			defer wg.Done()
			if !w.TryEnqueue(jobID) {
				t.Errorf("enqueue %s failed", jobID)
			}
		}(id)
	}
	wg.Wait()
	waitSettled(t, db, ids)

	for _, id := range ids {
		job, err := db.GetJob(context.Background(), id)
		if err != nil {
			t.Fatalf("get job %s: %v", id, err)
		}
		if job.Status != domain.JobSucceeded {
			t.Fatalf("job %s = %s, want succeeded", id, job.Status)
		}
		if job.Done != perJob || len(job.Items) != perJob {
			t.Fatalf("job %s: done=%d items=%d, want %d", id, job.Done, len(job.Items), perJob)
		}
		for _, item := range job.Items {
			if item.Status != domain.ItemSucceeded {
				t.Fatalf("job %s item %d = %s", id, item.Index, item.Status)
			}
			if item.Text == "" {
				t.Fatalf("job %s item %d lost its text", id, item.Index)
			}
		}
	}
	counts := engine.snapshot()
	if len(counts) != len(texts) {
		t.Fatalf("rendered %d distinct texts, want %d", len(counts), len(texts))
	}
	for _, text := range texts {
		if counts[text] != 1 {
			t.Fatalf("text %q rendered %d times, want 1", text, counts[text])
		}
	}
}

// TestRestartRecoversInFlightItems replays the startup sequence of the process:
// a job whose item was running when the process died must be reset, re-queued
// and completed.
func TestRestartRecoversInFlightItems(t *testing.T) {
	db, files := newWorkerEnv(t)
	createJob(t, db, "j_crash", "第一段", "第二段")
	ctx := context.Background()
	// The old process claimed item 0 and died before finishing it.
	if ok, err := db.ClaimItem(ctx, "j_crash", 0); err != nil || !ok {
		t.Fatalf("claim = %v %v, want true", ok, err)
	}

	recovered, err := db.ResetRunning(ctx)
	if err != nil {
		t.Fatalf("reset running: %v", err)
	}
	if len(recovered) != 1 || recovered[0] != "j_crash" {
		t.Fatalf("recovered = %v, want [j_crash]", recovered)
	}

	engine := newCountingTTS()
	w, err := New(Options{
		Store: db, Blobs: files, TTS: engine,
		Concurrency: 1, QueueSize: 8, ItemTimeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatalf("build worker: %v", err)
	}
	runCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w.Start(runCtx)
	w.Enqueue(runCtx, recovered)
	waitSettled(t, db, recovered)

	job, err := db.GetJob(ctx, "j_crash")
	if err != nil {
		t.Fatalf("get job: %v", err)
	}
	if job.Status != domain.JobSucceeded || job.Done != 2 {
		t.Fatalf("job = %s done=%d, want succeeded/2", job.Status, job.Done)
	}
	if counts := engine.snapshot(); counts["第一段"] != 1 || counts["第二段"] != 1 {
		t.Fatalf("rendered %v, want each text once", counts)
	}
}
