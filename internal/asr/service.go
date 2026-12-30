// Package asr manages lightweight asynchronous speech recognition tasks.
// Uploaded audio files are deleted immediately after transcription completes
// or fails, leaving only the small word-level JSON until fetched or expired.
package asr

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/luoruofeng/voice-clone-web/internal/blobs"
	"github.com/luoruofeng/voice-clone-web/internal/domain"
)

// WordTimestamp is a single recognized token with millisecond boundaries.
type WordTimestamp struct {
	Text       string  `json:"text"`
	StartMS    int     `json:"start_ms"`
	EndMS      int     `json:"end_ms"`
	Confidence float64 `json:"confidence"`
}

// Task represents an asynchronous ASR transcription task.
type Task struct {
	ID               string          `json:"task_id"`
	Status           string          `json:"status"` // queued | running | succeeded | failed | cancelled
	LanguageHint     string          `json:"language_hint,omitempty"`
	DetectedLanguage string          `json:"detected_language,omitempty"`
	Words            []WordTimestamp `json:"words,omitempty"`
	Error            string          `json:"error,omitempty"`
	CreatedAt        time.Time       `json:"created_at"`
	FinishedAt       *time.Time      `json:"finished_at,omitempty"`
	cancel           context.CancelFunc
}

// Engine transcribes an audio file on disk into word timestamps.
type Engine interface {
	Transcribe(ctx context.Context, audioPath, languageHint string) (string, []WordTimestamp, error)
}

// MockEngine returns deterministic word timestamps for local dev & tests.
type MockEngine struct{}

func (MockEngine) Transcribe(_ context.Context, audioPath, languageHint string) (string, []WordTimestamp, error) {
	if _, err := os.Stat(audioPath); err != nil {
		return "", nil, err
	}
	lang := languageHint
	if lang == "" || lang == "auto" {
		lang = "zh"
	}
	var tokens []string
	if lang == "zh" {
		tokens = []string{"欢迎", "使用", "网页版", "视频", "语音", "转换器", "。", "视频", "画面", "永不", "上传", "服务器", "。"}
	} else {
		tokens = []string{"Welcome", "to", "VoiceClone", "Studio.", "Your", "video", "never", "leaves", "the", "browser."}
	}
	words := make([]WordTimestamp, 0, len(tokens))
	cursor := 150
	for _, tok := range tokens {
		dur := 280
		words = append(words, WordTimestamp{
			Text:       tok,
			StartMS:    cursor,
			EndMS:      cursor + dur,
			Confidence: 0.96,
		})
		cursor += dur + 45
	}
	return lang, words, nil
}

// HTTPEngine forwards transcription requests to asr_worker over local HTTP.
type HTTPEngine struct {
	Endpoint string
	Client   *http.Client
}

func (e *HTTPEngine) Transcribe(ctx context.Context, audioPath, languageHint string) (string, []WordTimestamp, error) {
	body, _ := json.Marshal(map[string]string{
		"audio_path":    audioPath,
		"language_hint": languageHint,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.Endpoint+"/transcribe", bytes.NewReader(body))
	if err != nil {
		return "", nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	client := e.Client
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Minute}
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", nil, fmt.Errorf("asr worker returned %d", resp.StatusCode)
	}
	var out struct {
		DetectedLanguage string          `json:"detected_language"`
		Words            []WordTimestamp `json:"words"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return "", nil, err
	}
	return out.DetectedLanguage, out.Words, nil
}

// Service manages async ASR tasks with immediate input-file disposal.
type Service struct {
	blobs  *blobs.Store
	engine Engine
	now    func() time.Time

	mu    sync.RWMutex
	tasks map[string]*Task
}

// NewService constructs an ASR task service.
func NewService(files *blobs.Store, engine Engine, now func() time.Time) *Service {
	if engine == nil {
		engine = MockEngine{}
	}
	if now == nil {
		now = time.Now
	}
	return &Service{
		blobs:  files,
		engine: engine,
		now:    now,
		tasks:  make(map[string]*Task),
	}
}

// Submit registers a task for an uploaded audio file and processes it asynchronously.
// The uploaded audio file is ALWAYS deleted in defer once processing completes or fails.
func (s *Service) Submit(taskID, audioPath, languageHint string) *Task {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	t := &Task{
		ID:           taskID,
		Status:       "queued",
		LanguageHint: languageHint,
		CreatedAt:    s.now().UTC(),
		cancel:       cancel,
	}
	s.mu.Lock()
	s.tasks[taskID] = t
	cp := *t
	s.mu.Unlock()

	go func() {
		defer cancel()
		// Zero-residue guarantee: delete input audio immediately after ASR finishes.
		defer func() {
			_ = os.Remove(audioPath)
			_ = s.blobs.RemoveASR(taskID)
		}()

		s.mu.Lock()
		if t.Status == "cancelled" {
			s.mu.Unlock()
			return
		}
		t.Status = "running"
		s.mu.Unlock()

		lang, words, err := s.engine.Transcribe(ctx, audioPath, languageHint)
		doneAt := s.now().UTC()

		s.mu.Lock()
		defer s.mu.Unlock()
		if t.Status == "cancelled" {
			return
		}
		t.FinishedAt = &doneAt
		if err != nil {
			t.Status = "failed"
			t.Error = err.Error()
			return
		}
		t.Status = "succeeded"
		t.DetectedLanguage = lang
		t.Words = words
	}()

	return &cp
}

// Get returns a snapshot of a task.
func (s *Service) Get(taskID string) (*Task, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	t, ok := s.tasks[taskID]
	if !ok {
		return nil, domain.NewError(domain.CodeNotFound, "asr task %s not found", taskID)
	}
	cp := *t
	return &cp, nil
}

// Cancel aborts a task and cleans up its directory immediately.
func (s *Service) Cancel(taskID string) error {
	s.mu.Lock()
	t, ok := s.tasks[taskID]
	if !ok {
		s.mu.Unlock()
		return domain.NewError(domain.CodeNotFound, "asr task %s not found", taskID)
	}
	t.Status = "cancelled"
	now := s.now().UTC()
	t.FinishedAt = &now
	cancel := t.cancel
	delete(s.tasks, taskID)
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	_ = s.blobs.RemoveASR(taskID)
	return nil
}

// Purge removes completed or expired tasks older than ttl.
func (s *Service) Purge(now time.Time, ttl time.Duration) int {
	cutoff := now.Add(-ttl)
	removed := 0
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, t := range s.tasks {
		ref := t.CreatedAt
		if t.FinishedAt != nil {
			ref = *t.FinishedAt
		}
		if ref.Before(cutoff) {
			if t.cancel != nil {
				t.cancel()
			}
			delete(s.tasks, id)
			_ = s.blobs.RemoveASR(id)
			removed++
		}
	}
	return removed
}

// ActiveIDs returns currently active ASR task IDs for the orphan reaper.
func (s *Service) ActiveIDs() map[string]struct{} {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make(map[string]struct{}, len(s.tasks))
	for id := range s.tasks {
		out[id] = struct{}{}
	}
	return out
}
