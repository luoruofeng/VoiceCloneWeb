package httpapi

import (
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"

	"github.com/luoruofeng/voice-clone-web/internal/domain"
)

type createJobRequest struct {
	VoiceID    string   `json:"voice_id"`
	Texts      []string `json:"texts"`
	Format     string   `json:"format"`
	SampleRate int      `json:"sample_rate"`
}

type createJobResponse struct {
	JobID     string `json:"job_id"`
	Status    string `json:"status"`
	Total     int    `json:"total"`
	PollURL   string `json:"poll_url"`
	CreatedAt string `json:"created_at"`
}

type itemResponse struct {
	Index        int    `json:"index"`
	Status       string `json:"status"`
	DurationMS   int    `json:"duration_ms,omitempty"`
	AudioURL     string `json:"audio_url,omitempty"`
	ExpiresAt    string `json:"expires_at,omitempty"`
	ErrorCode    string `json:"error_code,omitempty"`
	ErrorMessage string `json:"error_message,omitempty"`
}

type jobResponse struct {
	JobID      string         `json:"job_id"`
	Status     string         `json:"status"`
	Total      int            `json:"total"`
	Done       int            `json:"done"`
	CreatedAt  string         `json:"created_at"`
	FinishedAt string         `json:"finished_at,omitempty"`
	Items      []itemResponse `json:"items"`
}

// handleCreateJob accepts the array of texts and returns immediately. The whole
// validation happens before anything is written, so a rejected request never
// leaves a queued job behind.
func (s *Server) handleCreateJob(w http.ResponseWriter, r *http.Request) {
	var req createJobRequest
	if err := decodeJSON(w, r, &req, s.opts.Config.HTTP.MaxBodyBytes); err != nil {
		writeError(w, r, s.opts.Logger, err)
		return
	}
	if req.VoiceID == "" {
		writeError(w, r, s.opts.Logger, domain.NewError(domain.CodeInvalidArgument, "voice_id is required"))
		return
	}
	limits := s.opts.Config.Limits
	if len(req.Texts) == 0 {
		writeError(w, r, s.opts.Logger, domain.NewError(domain.CodeInvalidArgument, "texts must not be empty"))
		return
	}
	if len(req.Texts) > limits.MaxTexts {
		writeError(w, r, s.opts.Logger, domain.NewError(domain.CodeInvalidArgument,
			"texts exceeds the limit of %d", limits.MaxTexts))
		return
	}
	total := 0
	for i, text := range req.Texts {
		if strings.TrimSpace(text) == "" {
			writeError(w, r, s.opts.Logger, domain.NewError(domain.CodeInvalidArgument, "texts[%d] is empty", i))
			return
		}
		chars := utf8.RuneCountInString(text)
		if chars > limits.MaxCharsPerText {
			writeError(w, r, s.opts.Logger, domain.NewError(domain.CodeInvalidArgument,
				"texts[%d] exceeds %d characters", i, limits.MaxCharsPerText))
			return
		}
		total += chars
	}
	if total > limits.MaxTotalChars {
		writeError(w, r, s.opts.Logger, domain.NewError(domain.CodeInvalidArgument,
			"total characters exceed %d", limits.MaxTotalChars))
		return
	}
	format := strings.ToLower(strings.TrimSpace(req.Format))
	if format == "" {
		format = "wav"
	}
	if format != "wav" {
		writeError(w, r, s.opts.Logger, domain.NewError(domain.CodeInvalidArgument, "only wav output is supported"))
		return
	}
	if req.SampleRate != 0 && req.SampleRate != 24000 {
		writeError(w, r, s.opts.Logger, domain.NewError(domain.CodeInvalidArgument, "sample_rate must be 24000"))
		return
	}

	if _, err := s.opts.Store.GetVoice(r.Context(), req.VoiceID); err != nil {
		writeError(w, r, s.opts.Logger, err)
		return
	}

	// Fail fast while the worker is known to be down: queueing a job that can
	// only fail wastes the client's poll loop.
	if s.opts.TTS != nil {
		if err := s.opts.TTS.Available(); err != nil {
			writeError(w, r, s.opts.Logger, domain.NewError(domain.CodeModelUnavailable,
				"model is unavailable, retry later").WithRetryAfter(30*time.Second))
			return
		}
	}

	// Admission: refuse before touching the database so the queue never grows
	// without bound and the disk never fills up with results nobody reads.
	if s.opts.Worker.Depth() >= s.opts.Worker.Capacity() {
		writeError(w, r, s.opts.Logger, domain.NewError(domain.CodeQueueFull, "queue is full, retry later").
			WithRetryAfter(5*time.Second))
		return
	}
	if free, err := s.opts.Blobs.FreeBytes(); err == nil && free < uint64(limits.MinFreeDisk) {
		writeError(w, r, s.opts.Logger, domain.NewError(domain.CodeQueueFull, "server storage is full, retry later").
			WithRetryAfter(30*time.Second))
		return
	}

	now := s.now().UTC()
	job := &domain.Job{
		ID: "j_" + domain.NewID(), VoiceID: req.VoiceID,
		Status: domain.JobQueued, Total: len(req.Texts), CreatedAt: now,
	}
	for i, text := range req.Texts {
		job.Items = append(job.Items, &domain.Item{JobID: job.ID, Index: i, Text: text, Status: domain.ItemQueued})
	}
	if err := s.opts.Store.CreateJob(r.Context(), job); err != nil {
		writeError(w, r, s.opts.Logger, err)
		return
	}
	if !s.opts.Worker.TryEnqueue(job.ID) {
		// A concurrent submission took the last slot after admission. Fail the
		// job we just wrote instead of leaving it queued forever, and tell the
		// client to retry: no item was synthesised, so nothing is wasted.
		s.opts.Logger.Warn("queue full after admission", "job_id", job.ID)
		if _, err := s.opts.Store.AbandonJob(r.Context(), job.ID,
			&domain.ItemError{Code: domain.ItemErrorInternal, Message: "queue was full, submit the texts again"}, now); err != nil {
			s.opts.Logger.Error("abandon rejected job", "job_id", job.ID, "error", err)
		}
		writeError(w, r, s.opts.Logger, domain.NewError(domain.CodeQueueFull, "queue is full, retry later").
			WithRetryAfter(5*time.Second))
		return
	}
	s.opts.Logger.Info("job submitted", "job_id", job.ID, "voice_id", job.VoiceID,
		"texts", len(req.Texts), "chars", total)
	writeJSON(w, http.StatusAccepted, createJobResponse{
		JobID: job.ID, Status: string(job.Status), Total: job.Total,
		PollURL: "/v1/jobs/" + job.ID, CreatedAt: now.Format(time.RFC3339),
	})
}

// handleGetJob returns the full result array. The slice always has one entry
// per submitted text so clients can index straight into their own array.
func (s *Server) handleGetJob(w http.ResponseWriter, r *http.Request) {
	jobID := chi.URLParam(r, "jobID")
	job, err := s.opts.Store.GetJob(r.Context(), jobID)
	if err != nil {
		writeError(w, r, s.opts.Logger, err)
		return
	}
	resp := jobResponse{
		JobID: job.ID, Status: string(job.Status), Total: job.Total, Done: job.Done,
		CreatedAt: job.CreatedAt.UTC().Format(time.RFC3339),
	}
	if job.FinishedAt != nil {
		resp.FinishedAt = job.FinishedAt.UTC().Format(time.RFC3339)
	}
	expiry := s.now().UTC().Add(s.opts.Config.Limits.DownloadTTL)
	resp.Items = make([]itemResponse, 0, len(job.Items))
	for _, it := range job.Items {
		item := itemResponse{
			Index: it.Index, Status: string(it.Status), DurationMS: it.DurationMS,
			ErrorCode: it.ErrorCode, ErrorMessage: it.ErrorMessage,
		}
		if it.Status == domain.ItemSucceeded {
			item.AudioURL = "/v1/audio/" + s.opts.Blobs.Sign(job.ID, it.Index, expiry)
			item.ExpiresAt = expiry.Format(time.RFC3339)
		}
		resp.Items = append(resp.Items, item)
	}
	writeJSON(w, http.StatusOK, resp)
}
