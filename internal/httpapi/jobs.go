package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"

	"github.com/luoruofeng/voice-clone-web/internal/domain"
)

type createJobRequest struct {
	VoiceID       string   `json:"voice_id"`
	VoiceType     string   `json:"voice_type"`
	PresetVoiceID string   `json:"preset_voice_id"`
	Language      string   `json:"language"`
	Texts         []string `json:"texts"`
	Format        string   `json:"format"`
	SampleRate    int      `json:"sample_rate"`
}

var supportedCloneLanguages = map[string]bool{
	"auto": true, "zh": true, "en": true, "ja": true, "ko": true,
	"de": true, "fr": true, "ru": true, "pt": true, "es": true, "it": true,
}

var builtinPresetVoices = []domain.PresetVoice{
	{ID: "preset_zh_female_warm", Name: "知性女声 (晓悦)", Language: "zh", Gender: "female", Style: "warm", Description: "自然流畅的普通话女声，适合讲解与纪录片"},
	{ID: "preset_zh_male_steady", Name: "沉稳男声 (云泽)", Language: "zh", Gender: "male", Style: "steady", Description: "富有磁性的普通话男声，适合科技与新闻"},
	{ID: "preset_en_female_clear", Name: "Aria (Studio Clear)", Language: "en", Gender: "female", Style: "clear", Description: "Crisp American English female voice"},
	{ID: "preset_en_male_narrator", Name: "Marcus (Narrator)", Language: "en", Gender: "male", Style: "narrator", Description: "Warm deep English narrator voice"},
	{ID: "preset_ja_female_soft", Name: "美咲 (Misaki)", Language: "ja", Gender: "female", Style: "soft", Description: "自然で聞き取りやすい日本語女性の声"},
	{ID: "preset_ko_female_bright", Name: "지민 (Jimin)", Language: "ko", Gender: "female", Style: "bright", Description: "자연스럽고 또렷한 한국어 여성 음성"},
	{ID: "preset_es_male_natural", Name: "Mateo (Natural)", Language: "es", Gender: "male", Style: "natural", Description: "Voz masculina natural en español"},
	{ID: "preset_fr_female_elegant", Name: "Camille (Élégante)", Language: "fr", Gender: "female", Style: "elegant", Description: "Voix féminine française claire et naturelle"},
	{ID: "preset_de_male_clear", Name: "Lukas (Klar)", Language: "de", Gender: "male", Style: "clear", Description: "Klare deutsche Männerstimme"},
	{ID: "preset_pt_female_warm", Name: "Sofia (Natural)", Language: "pt", Gender: "female", Style: "warm", Description: "Voz feminina brasileira natural"},
	{ID: "preset_ru_male_deep", Name: "Dmitry (Deep)", Language: "ru", Gender: "male", Style: "deep", Description: "Чёткий мужской голос на русском"},
	{ID: "preset_it_female_expressive", Name: "Giulia (Espressiva)", Language: "it", Gender: "female", Style: "expressive", Description: "Voce femminile italiana espressiva"},
}

func isKnownPresetVoice(id string) bool {
	for _, pv := range builtinPresetVoices {
		if pv.ID == id {
			return true
		}
	}
	return false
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
	voiceType := strings.ToLower(strings.TrimSpace(req.VoiceType))
	if voiceType == "" {
		if req.PresetVoiceID != "" && req.VoiceID == "" {
			voiceType = "preset"
		} else {
			voiceType = "clone"
		}
	}
	if voiceType != "clone" && voiceType != "preset" {
		writeError(w, r, s.opts.Logger, domain.NewError(domain.CodeInvalidArgument, "voice_type must be clone or preset"))
		return
	}
	if voiceType == "clone" && req.VoiceID == "" {
		writeError(w, r, s.opts.Logger, domain.NewError(domain.CodeInvalidArgument, "voice_id is required"))
		return
	}
	if voiceType == "preset" {
		if req.PresetVoiceID == "" || !isKnownPresetVoice(req.PresetVoiceID) {
			writeError(w, r, s.opts.Logger, domain.NewError(domain.CodeInvalidArgument, "unknown preset_voice_id"))
			return
		}
	}
	lang := strings.ToLower(strings.TrimSpace(req.Language))
	if lang == "" {
		lang = "auto"
	}
	if !supportedCloneLanguages[lang] {
		writeError(w, r, s.opts.Logger, domain.NewError(domain.CodeInvalidArgument, "unsupported language %q", lang))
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
	if format != "wav" && format != "opus" && format != "m4a" {
		writeError(w, r, s.opts.Logger, domain.NewError(domain.CodeInvalidArgument, "format must be wav, opus, or m4a"))
		return
	}
	if req.SampleRate != 0 && req.SampleRate != 24000 {
		writeError(w, r, s.opts.Logger, domain.NewError(domain.CodeInvalidArgument, "sample_rate must be 24000"))
		return
	}

	if voiceType == "clone" {
		if _, err := s.opts.Store.GetVoice(r.Context(), req.VoiceID); err != nil {
			writeError(w, r, s.opts.Logger, err)
			return
		}
		_ = s.opts.Store.TouchVoice(r.Context(), req.VoiceID, s.now().UTC())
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
	voiceID := req.VoiceID
	if voiceType == "preset" {
		voiceID = req.PresetVoiceID
	}
	job := &domain.Job{
		ID: "j_" + domain.NewID(), VoiceID: voiceID,
		VoiceType: voiceType, PresetVoiceID: req.PresetVoiceID,
		Language: lang, Format: format,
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

// handleListPresetVoices returns built-in non-cloned voices, optionally filtered by language.
func (s *Server) handleListPresetVoices(w http.ResponseWriter, r *http.Request) {
	lang := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("language")))
	items := make([]domain.PresetVoice, 0, len(builtinPresetVoices))
	for _, pv := range builtinPresetVoices {
		if lang == "" || lang == "auto" || pv.Language == lang {
			items = append(items, pv)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

// handleCancelJob cancels a job, aborts active worker synthesis, and deletes partial outputs.
func (s *Server) handleCancelJob(w http.ResponseWriter, r *http.Request) {
	jobID := chi.URLParam(r, "jobID")
	s.opts.Worker.Cancel(jobID)
	if _, err := s.opts.Store.CancelJob(r.Context(), jobID, s.now().UTC()); err != nil {
		writeError(w, r, s.opts.Logger, err)
		return
	}
	_ = s.opts.Blobs.RemoveJobDir(jobID)
	w.WriteHeader(http.StatusNoContent)
}

// handleJobEvents streams per-item synthesis updates over Server-Sent Events (SSE).
func (s *Server) handleJobEvents(w http.ResponseWriter, r *http.Request) {
	jobID := chi.URLParam(r, "jobID")
	job, err := s.opts.Store.GetJob(r.Context(), jobID)
	if err != nil {
		writeError(w, r, s.opts.Logger, err)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, r, s.opts.Logger, domain.NewError(domain.CodeInternal, "streaming unsupported"))
		return
	}

	ch, unsub := s.opts.Worker.Subscribe(jobID)
	defer unsub()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	writeSSE := func(event string, payload any) bool {
		b, err := json.Marshal(payload)
		if err != nil {
			return false
		}
		if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, b); err != nil {
			return false
		}
		flusher.Flush()
		return true
	}

	// Emit already-completed items first so late subscribers never miss results.
	expiry := s.now().UTC().Add(s.opts.Config.Limits.DownloadTTL)
	for _, it := range job.Items {
		if it.Status == domain.ItemSucceeded || it.Status == domain.ItemFailed {
			msg := itemResponse{
				Index: it.Index, Status: string(it.Status), DurationMS: it.DurationMS,
				ErrorCode: it.ErrorCode, ErrorMessage: it.ErrorMessage,
			}
			if it.Status == domain.ItemSucceeded {
				msg.AudioURL = "/v1/audio/" + s.opts.Blobs.Sign(job.ID, it.Index, expiry)
				msg.ExpiresAt = expiry.Format(time.RFC3339)
			}
			if !writeSSE("item", msg) {
				return
			}
		}
	}
	if job.FinishedAt != nil {
		_ = writeSSE("done", map[string]any{"job_id": job.ID, "status": job.Status, "done": job.Done, "total": job.Total})
		return
	}

	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-heartbeat.C:
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
				return
			}
			flusher.Flush()
		case evt := <-ch:
			if evt.Type == "item" {
				exp := s.now().UTC().Add(s.opts.Config.Limits.DownloadTTL)
				msg := itemResponse{
					Index: evt.Index, Status: evt.Status, DurationMS: evt.DurationMS,
					ErrorCode: evt.ErrorCode, ErrorMessage: evt.ErrorMessage,
				}
				if evt.Status == string(domain.ItemSucceeded) {
					msg.AudioURL = "/v1/audio/" + s.opts.Blobs.Sign(jobID, evt.Index, exp)
					msg.ExpiresAt = exp.Format(time.RFC3339)
				}
				if !writeSSE("item", msg) {
					return
				}
			} else if evt.Type == "done" {
				_ = writeSSE("done", map[string]any{
					"job_id": jobID, "status": evt.JobStatus, "done": evt.Done, "total": evt.Total,
				})
				return
			}
		}
	}
}
