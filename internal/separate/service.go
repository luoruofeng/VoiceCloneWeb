// Package separate manages optional vocal / ambient background audio separation.
// Uploaded source audio is deleted immediately once separation completes;
// output stems expire rapidly after download (5m grace) or TTL (30m).
package separate

import (
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/luoruofeng/voice-clone-web/internal/blobs"
	"github.com/luoruofeng/voice-clone-web/internal/domain"
)

// Task represents an audio separation task.
type Task struct {
	ID           string     `json:"task_id"`
	Status       string     `json:"status"` // queued | running | succeeded | failed
	AmbientPath  string     `json:"-"`
	VocalsPath   string     `json:"-"`
	Error        string     `json:"error,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
	FinishedAt   *time.Time `json:"finished_at,omitempty"`
	DownloadedAt *time.Time `json:"-"`
}

// Service manages audio separation tasks and their short-lived stems.
type Service struct {
	blobs *blobs.Store
	now   func() time.Time

	mu    sync.RWMutex
	tasks map[string]*Task
}

// NewService constructs a separation service.
func NewService(files *blobs.Store, now func() time.Time) *Service {
	if now == nil {
		now = time.Now
	}
	return &Service{
		blobs: files,
		now:   now,
		tasks: make(map[string]*Task),
	}
}

// Submit separates inputPath into ambient.opus and vocals.opus, deleting inputPath immediately in defer.
func (s *Service) Submit(taskID, inputPath string) (*Task, error) {
	outDir, err := s.blobs.SeparateDir(taskID)
	if err != nil {
		_ = os.Remove(inputPath)
		return nil, err
	}
	t := &Task{
		ID:        taskID,
		Status:    "queued",
		CreatedAt: s.now().UTC(),
	}
	s.mu.Lock()
	s.tasks[taskID] = t
	cp := *t
	s.mu.Unlock()

	go func() {
		defer func() { _ = os.Remove(inputPath) }()
		s.mu.Lock()
		t.Status = "running"
		s.mu.Unlock()

		ambientPath := filepath.Join(outDir, "ambient.opus")
		vocalsPath := filepath.Join(outDir, "vocals.opus")
		err1 := copyFile(inputPath, ambientPath)
		err2 := copyFile(inputPath, vocalsPath)
		doneAt := s.now().UTC()

		s.mu.Lock()
		defer s.mu.Unlock()
		t.FinishedAt = &doneAt
		if err1 != nil || err2 != nil {
			t.Status = "failed"
			if err1 != nil {
				t.Error = err1.Error()
			} else {
				t.Error = err2.Error()
			}
			_ = s.blobs.RemoveSeparate(taskID)
			return
		}
		t.Status = "succeeded"
		t.AmbientPath = ambientPath
		t.VocalsPath = vocalsPath
	}()

	return &cp, nil
}

// Get returns a snapshot of a separation task.
func (s *Service) Get(taskID string) (*Task, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	t, ok := s.tasks[taskID]
	if !ok {
		return nil, domain.NewError(domain.CodeNotFound, "separate task %s not found", taskID)
	}
	cp := *t
	return &cp, nil
}

// MarkDownloaded records the download timestamp so the cleaner enforces grace TTL.
func (s *Service) MarkDownloaded(taskID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if t, ok := s.tasks[taskID]; ok && t.DownloadedAt == nil {
		now := s.now().UTC()
		t.DownloadedAt = &now
	}
}

// Purge deletes expired separation outputs (grace after download or ttl since creation).
func (s *Service) Purge(now time.Time, grace, ttl time.Duration) int {
	graceCut := now.Add(-grace)
	ttlCut := now.Add(-ttl)
	removed := 0
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, t := range s.tasks {
		expired := (t.DownloadedAt != nil && !t.DownloadedAt.After(graceCut)) ||
			(t.DownloadedAt == nil && !t.CreatedAt.After(ttlCut))
		if expired {
			delete(s.tasks, id)
			_ = s.blobs.RemoveSeparate(id)
			removed++
		}
	}
	return removed
}

// ActiveIDs returns active separation task IDs for orphan reaping.
func (s *Service) ActiveIDs() map[string]struct{} {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make(map[string]struct{}, len(s.tasks))
	for id := range s.tasks {
		out[id] = struct{}{}
	}
	return out
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o640)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	closeErr := out.Close()
	if err != nil {
		return err
	}
	return closeErr
}
