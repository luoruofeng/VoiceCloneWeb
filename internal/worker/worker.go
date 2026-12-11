// Package worker turns queued jobs into audio files. One goroutine per GPU
// slot consumes job ids from an in-process channel and processes the texts of a
// job one by one, so the first result is downloadable before the last one is
// rendered.
package worker

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"sync"
	"time"

	"github.com/luoruofeng/voice-clone-web/internal/blobs"
	"github.com/luoruofeng/voice-clone-web/internal/domain"
	"github.com/luoruofeng/voice-clone-web/internal/tts"
)

// Options configures the worker.
type Options struct {
	Store            domain.Store
	Blobs            *blobs.Store
	TTS              tts.Client
	Logger           *slog.Logger
	Concurrency      int
	QueueSize        int
	ItemTimeout      time.Duration
	MaxOutputSeconds int
	SampleRate       int
	Format           string
	Now              func() time.Time
}

// Worker consumes job ids and renders their texts.
type Worker struct {
	opts  Options
	queue chan string
	wg    sync.WaitGroup
}

// New validates the options and returns a worker.
func New(opts Options) (*Worker, error) {
	if opts.Store == nil || opts.Blobs == nil || opts.TTS == nil {
		return nil, errors.New("worker: store, blobs and tts are required")
	}
	if opts.Concurrency <= 0 {
		opts.Concurrency = 1
	}
	if opts.QueueSize <= 0 {
		opts.QueueSize = 200
	}
	if opts.ItemTimeout <= 0 {
		opts.ItemTimeout = 120 * time.Second
	}
	if opts.SampleRate <= 0 {
		opts.SampleRate = 24000
	}
	if opts.Format == "" {
		opts.Format = "wav"
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	return &Worker{opts: opts, queue: make(chan string, opts.QueueSize)}, nil
}

// TryEnqueue hands a job to the worker. It never blocks: a full queue is
// reported so the handler can answer 503 instead of buffering forever.
func (w *Worker) TryEnqueue(jobID string) bool {
	select {
	case w.queue <- jobID:
		return true
	default:
		return false
	}
}

// Depth reports how many jobs are waiting.
func (w *Worker) Depth() int { return len(w.queue) }

// Capacity reports the queue size.
func (w *Worker) Capacity() int { return cap(w.queue) }

// Start launches the consumer goroutines.
func (w *Worker) Start(ctx context.Context) {
	for i := 0; i < w.opts.Concurrency; i++ {
		w.wg.Add(1)
		go func(slot int) {
			defer w.wg.Done()
			for {
				select {
				case <-ctx.Done():
					return
				case jobID := <-w.queue:
					w.processJob(ctx, jobID)
				}
			}
		}(i)
	}
}

// Wait blocks until every consumer stopped.
func (w *Worker) Wait() { w.wg.Wait() }

// WaitContext blocks until every consumer stopped or the context is done. It is
// used during shutdown so a slow model call cannot hold the process forever.
func (w *Worker) WaitContext(ctx context.Context) error {
	done := make(chan struct{})
	go func() {
		w.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Enqueue re-queues jobs after a restart, until the queue is full.
func (w *Worker) Enqueue(ctx context.Context, jobIDs []string) {
	for _, id := range jobIDs {
		select {
		case <-ctx.Done():
			return
		case w.queue <- id:
		}
	}
}

func (w *Worker) processJob(ctx context.Context, jobID string) {
	// Shutdown must not abort the item that is already on the GPU: finish it,
	// persist the result, then stop before claiming the next one. WithoutCancel
	// keeps values (logging) but drops the cancellation that SIGTERM triggers.
	drain := context.WithoutCancel(ctx)

	job, err := w.opts.Store.GetJob(drain, jobID)
	if err != nil {
		w.opts.Logger.Error("load job", "job_id", jobID, "error", err)
		return
	}
	voice, voiceErr := w.opts.Store.GetVoice(drain, job.VoiceID)
	if voiceErr != nil {
		for _, it := range job.Items {
			if it.Status != domain.ItemQueued {
				continue
			}
			if !w.claim(drain, jobID, it.Index) {
				continue
			}
			w.finish(drain, jobID, it.Index, "", 0, &domain.ItemError{
				Code: domain.ItemErrorInternal, Message: "voice is no longer available",
			})
		}
		w.settle(drain, jobID)
		return
	}

	for _, it := range job.Items {
		if it.Status != domain.ItemQueued {
			continue
		}
		if ctx.Err() != nil {
			break
		}
		if !w.claim(drain, jobID, it.Index) {
			continue
		}
		w.render(drain, job, it, voice)
	}
	w.settle(drain, jobID)
}

func (w *Worker) claim(ctx context.Context, jobID string, index int) bool {
	ok, err := w.opts.Store.ClaimItem(ctx, jobID, index)
	if err != nil {
		w.opts.Logger.Error("claim item", "job_id", jobID, "index", index, "error", err)
		return false
	}
	return ok
}

func (w *Worker) render(ctx context.Context, job *domain.Job, item *domain.Item, voice *domain.Voice) {
	started := w.opts.Now()
	outPath, err := w.opts.Blobs.PrepareOutput(job.ID, item.Index)
	if err != nil {
		w.finish(ctx, job.ID, item.Index, "", 0, &domain.ItemError{Code: domain.ItemErrorInternal, Message: "could not allocate output"})
		return
	}

	itemCtx, cancel := context.WithTimeout(ctx, w.opts.ItemTimeout)
	defer cancel()
	result, err := w.opts.TTS.Synthesize(itemCtx, tts.Request{
		VoiceID:          voice.ID,
		ReferencePath:    voice.SamplePath,
		ReferenceSHA256:  voice.SampleSHA256,
		Transcript:       voice.Transcript,
		Text:             item.Text,
		Format:           w.opts.Format,
		SampleRate:       w.opts.SampleRate,
		OutputPath:       outPath,
		MaxOutputSeconds: w.opts.MaxOutputSeconds,
	})
	if err != nil {
		_ = os.Remove(outPath)
		code := domain.ItemErrorModel
		switch {
		case errors.Is(err, tts.ErrTimeout):
			code = domain.ItemErrorTimeout
		case errors.Is(err, tts.ErrOutputInvalid):
			code = domain.ItemErrorOutputInvalid
		case errors.Is(err, tts.ErrUnavailable):
			code = domain.ItemErrorModel
		}
		w.opts.Logger.Warn("synthesis failed", "job_id", job.ID, "index", item.Index,
			"code", code, "error", err, "elapsed_ms", time.Since(started).Milliseconds())
		w.finish(ctx, job.ID, item.Index, "", 0, &domain.ItemError{Code: code, Message: "synthesis failed"})
		return
	}

	// Trust the file, not the worker: a zero byte or missing file must never be
	// reported as a success.
	info, statErr := os.Stat(outPath)
	if statErr != nil || info.Size() == 0 {
		_ = os.Remove(outPath)
		w.finish(ctx, job.ID, item.Index, "", 0, &domain.ItemError{
			Code: domain.ItemErrorOutputInvalid, Message: "worker produced no audio",
		})
		return
	}
	w.finish(ctx, job.ID, item.Index, outPath, result.DurationMS, nil)
}

func (w *Worker) finish(ctx context.Context, jobID string, index int, path string, durationMS int, itemErr *domain.ItemError) {
	if _, err := w.opts.Store.FinishItem(ctx, jobID, index, path, durationMS, itemErr); err != nil {
		w.opts.Logger.Error("finish item", "job_id", jobID, "index", index, "error", err)
	}
}

func (w *Worker) settle(ctx context.Context, jobID string) {
	job, err := w.opts.Store.SettleJob(ctx, jobID, w.opts.Now())
	if err != nil {
		w.opts.Logger.Error("settle job", "job_id", jobID, "error", err)
		return
	}
	w.opts.Logger.Info("job finished", "job_id", jobID, "status", job.Status,
		"total", job.Total, "done", job.Done)
}
