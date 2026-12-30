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

// JobEvent is emitted to SSE subscribers whenever an item finishes or a job settles.
type JobEvent struct {
	Type         string `json:"type"` // "item" | "done"
	JobID        string `json:"job_id"`
	JobStatus    string `json:"job_status,omitempty"`
	Done         int    `json:"done,omitempty"`
	Total        int    `json:"total,omitempty"`
	Index        int    `json:"index,omitempty"`
	Status       string `json:"status,omitempty"`
	DurationMS   int    `json:"duration_ms,omitempty"`
	ErrorCode    string `json:"error_code,omitempty"`
	ErrorMessage string `json:"error_message,omitempty"`
}

// Worker consumes job ids and renders their texts.
type Worker struct {
	opts    Options
	queue   chan string
	wg      sync.WaitGroup
	mu      sync.Mutex
	subs    map[string]map[chan JobEvent]struct{}
	cancels map[string]context.CancelFunc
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
	return &Worker{
		opts:    opts,
		queue:   make(chan string, opts.QueueSize),
		subs:    make(map[string]map[chan JobEvent]struct{}),
		cancels: make(map[string]context.CancelFunc),
	}, nil
}

// Subscribe registers a channel to receive live JobEvents for jobID.
func (w *Worker) Subscribe(jobID string) (<-chan JobEvent, func()) {
	ch := make(chan JobEvent, 64)
	w.mu.Lock()
	if w.subs[jobID] == nil {
		w.subs[jobID] = make(map[chan JobEvent]struct{})
	}
	w.subs[jobID][ch] = struct{}{}
	w.mu.Unlock()
	unsub := func() {
		w.mu.Lock()
		if m, ok := w.subs[jobID]; ok {
			delete(m, ch)
			if len(m) == 0 {
				delete(w.subs, jobID)
			}
		}
		w.mu.Unlock()
	}
	return ch, unsub
}

func (w *Worker) publish(jobID string, evt JobEvent) {
	w.mu.Lock()
	m := w.subs[jobID]
	targets := make([]chan JobEvent, 0, len(m))
	for ch := range m {
		targets = append(targets, ch)
	}
	w.mu.Unlock()
	for _, ch := range targets {
		select {
		case ch <- evt:
		default:
		}
	}
}

// Cancel aborts an in-flight job immediately if it is currently executing.
func (w *Worker) Cancel(jobID string) {
	w.mu.Lock()
	cancel, ok := w.cancels[jobID]
	w.mu.Unlock()
	if ok && cancel != nil {
		cancel()
	}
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
	jobCtx, cancelJob := context.WithCancel(drain)
	w.mu.Lock()
	w.cancels[jobID] = cancelJob
	w.mu.Unlock()
	defer func() {
		w.mu.Lock()
		delete(w.cancels, jobID)
		w.mu.Unlock()
		cancelJob()
	}()

	job, err := w.opts.Store.GetJob(drain, jobID)
	if err != nil {
		w.opts.Logger.Error("load job", "job_id", jobID, "error", err)
		return
	}

	var voice *domain.Voice
	if job.VoiceType != "preset" {
		v, voiceErr := w.opts.Store.GetVoice(drain, job.VoiceID)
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
		voice = v
	}

	for _, it := range job.Items {
		if it.Status != domain.ItemQueued {
			continue
		}
		if ctx.Err() != nil || jobCtx.Err() != nil {
			break
		}
		if !w.claim(drain, jobID, it.Index) {
			continue
		}
		w.render(jobCtx, drain, job, it, voice)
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

func (w *Worker) render(jobCtx, persistCtx context.Context, job *domain.Job, item *domain.Item, voice *domain.Voice) {
	started := w.opts.Now()
	format := job.Format
	if format == "" {
		format = w.opts.Format
	}
	outPath, err := w.opts.Blobs.PrepareOutputWithFormat(job.ID, item.Index, format)
	if err != nil {
		w.finish(persistCtx, job.ID, item.Index, "", 0, &domain.ItemError{Code: domain.ItemErrorInternal, Message: "could not allocate output"})
		return
	}

	req := tts.Request{
		Text:             item.Text,
		Language:         job.Language,
		Format:           format,
		SampleRate:       w.opts.SampleRate,
		OutputPath:       outPath,
		MaxOutputSeconds: w.opts.MaxOutputSeconds,
	}
	if voice != nil {
		req.VoiceID = voice.ID
		req.ReferencePath = voice.SamplePath
		req.ReferenceSHA256 = voice.SampleSHA256
		req.Transcript = voice.Transcript
	} else {
		req.VoiceID = job.PresetVoiceID
	}

	itemCtx, cancel := context.WithTimeout(jobCtx, w.opts.ItemTimeout)
	defer cancel()
	result, err := w.opts.TTS.Synthesize(itemCtx, req)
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
		w.finish(persistCtx, job.ID, item.Index, "", 0, &domain.ItemError{Code: code, Message: "synthesis failed"})
		return
	}

	// Trust the file, not the worker: a zero byte or missing file must never be
	// reported as a success.
	info, statErr := os.Stat(outPath)
	if statErr != nil || info.Size() == 0 {
		_ = os.Remove(outPath)
		w.finish(persistCtx, job.ID, item.Index, "", 0, &domain.ItemError{
			Code: domain.ItemErrorOutputInvalid, Message: "worker produced no audio",
		})
		return
	}
	w.finish(persistCtx, job.ID, item.Index, outPath, result.DurationMS, nil)
}

func (w *Worker) finish(ctx context.Context, jobID string, index int, path string, durationMS int, itemErr *domain.ItemError) {
	if _, err := w.opts.Store.FinishItem(ctx, jobID, index, path, durationMS, itemErr); err != nil {
		w.opts.Logger.Error("finish item", "job_id", jobID, "index", index, "error", err)
		return
	}
	evt := JobEvent{
		Type:       "item",
		JobID:      jobID,
		Index:      index,
		Status:     string(domain.ItemSucceeded),
		DurationMS: durationMS,
	}
	if itemErr != nil {
		evt.Status = string(domain.ItemFailed)
		evt.ErrorCode = itemErr.Code
		evt.ErrorMessage = itemErr.Message
	}
	w.publish(jobID, evt)
}

func (w *Worker) settle(ctx context.Context, jobID string) {
	job, err := w.opts.Store.SettleJob(ctx, jobID, w.opts.Now())
	if err != nil {
		w.opts.Logger.Error("settle job", "job_id", jobID, "error", err)
		return
	}
	w.publish(jobID, JobEvent{
		Type:      "done",
		JobID:     jobID,
		JobStatus: string(job.Status),
		Done:      job.Done,
		Total:     job.Total,
	})
	w.opts.Logger.Info("job finished", "job_id", jobID, "status", job.Status,
		"total", job.Total, "done", job.Done)
}
