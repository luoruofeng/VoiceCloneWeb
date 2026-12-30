package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/luoruofeng/voice-clone-web/internal/blobs"
	"github.com/luoruofeng/voice-clone-web/internal/diarize"
	"github.com/luoruofeng/voice-clone-web/internal/domain"
	"github.com/luoruofeng/voice-clone-web/internal/translate"
)

const maxASRUPloadBytes = 50 << 20 // 50 MiB (~2 hours of 16kHz Opus)

// handleCreateASR accepts a compressed audio upload, stages it safely with
// defer cleanup on abort, and enqueues an async word-level ASR task.
func (s *Server) handleCreateASR(w http.ResponseWriter, r *http.Request) {
	if s.opts.ASR == nil {
		writeError(w, r, s.opts.Logger, domain.NewError(domain.CodeModelUnavailable, "asr service not configured"))
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxASRUPloadBytes+(1<<20))
	reader, err := r.MultipartReader()
	if err != nil {
		writeError(w, r, s.opts.Logger, domain.NewError(domain.CodeInvalidArgument, "expected multipart/form-data body"))
		return
	}

	taskID := "asr_" + domain.NewID()
	langHint := "auto"
	stagingPath := ""
	submitted := false
	defer func() {
		if !submitted && stagingPath != "" {
			_ = s.opts.Blobs.Discard(stagingPath)
		}
	}()

	for {
		part, partErr := reader.NextPart()
		if errors.Is(partErr, io.EOF) {
			break
		}
		if partErr != nil {
			var tooLarge *http.MaxBytesError
			if errors.As(partErr, &tooLarge) {
				writeError(w, r, s.opts.Logger, domain.NewError(domain.CodePayloadTooLarge, "audio upload exceeds 50 MiB"))
				return
			}
			writeError(w, r, s.opts.Logger, domain.WrapError(domain.CodeInvalidArgument, partErr, "malformed multipart body"))
			return
		}
		switch part.FormName() {
		case "file":
			p, _, err := s.opts.Blobs.SaveStaging(taskID, part, maxASRUPloadBytes)
			if err != nil {
				part.Close()
				if errors.Is(err, blobs.ErrTooLarge) {
					writeError(w, r, s.opts.Logger, domain.NewError(domain.CodePayloadTooLarge, "audio upload exceeds 50 MiB"))
					return
				}
				writeError(w, r, s.opts.Logger, domain.WrapError(domain.CodeInvalidArgument, err, "could not store audio"))
				return
			}
			stagingPath = p
		case "language_hint":
			if v, err := readLimitedString(part, 32); err == nil && v != "" {
				langHint = v
			}
		}
		part.Close()
	}

	if stagingPath == "" {
		writeError(w, r, s.opts.Logger, domain.NewError(domain.CodeInvalidArgument, "file part is required"))
		return
	}
	if r.Context().Err() != nil {
		return
	}

	task := s.opts.ASR.Submit(taskID, stagingPath, langHint)
	submitted = true
	writeJSON(w, http.StatusAccepted, map[string]any{
		"task_id":    task.ID,
		"status":     task.Status,
		"poll_url":   "/v1/asr/" + task.ID,
		"created_at": task.CreatedAt.UTC().Format(time.RFC3339),
	})
}

func (s *Server) handleGetASR(w http.ResponseWriter, r *http.Request) {
	if s.opts.ASR == nil {
		writeError(w, r, s.opts.Logger, domain.NewError(domain.CodeModelUnavailable, "asr service not configured"))
		return
	}
	taskID := chi.URLParam(r, "taskID")
	task, err := s.opts.ASR.Get(taskID)
	if err != nil {
		writeError(w, r, s.opts.Logger, err)
		return
	}
	writeJSON(w, http.StatusOK, task)
}

func (s *Server) handleDeleteASR(w http.ResponseWriter, r *http.Request) {
	if s.opts.ASR == nil {
		writeError(w, r, s.opts.Logger, domain.NewError(domain.CodeModelUnavailable, "asr service not configured"))
		return
	}
	taskID := chi.URLParam(r, "taskID")
	if err := s.opts.ASR.Cancel(taskID); err != nil {
		writeError(w, r, s.opts.Logger, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleTranslate performs stateless batch subtitle translation + optional grammar normalization.
func (s *Server) handleTranslate(w http.ResponseWriter, r *http.Request) {
	if s.opts.Translate == nil {
		writeError(w, r, s.opts.Logger, domain.NewError(domain.CodeModelUnavailable, "translate provider not configured"))
		return
	}
	var req translate.Request
	if err := decodeJSON(w, r, &req, s.opts.Config.HTTP.MaxBodyBytes); err != nil {
		writeError(w, r, s.opts.Logger, err)
		return
	}
	if len(req.TargetLangs) == 0 {
		writeError(w, r, s.opts.Logger, domain.NewError(domain.CodeInvalidArgument, "target_langs must not be empty"))
		return
	}
	if len(req.Lines) == 0 {
		writeError(w, r, s.opts.Logger, domain.NewError(domain.CodeInvalidArgument, "lines must not be empty"))
		return
	}
	if req.Mode == "" {
		req.Mode = "fast"
	}
	if req.Mode != "fast" && req.Mode != "llm" {
		writeError(w, r, s.opts.Logger, domain.NewError(domain.CodeInvalidArgument, "mode must be fast or llm"))
		return
	}
	resp, err := s.opts.Translate.Translate(r.Context(), req)
	if err != nil {
		writeError(w, r, s.opts.Logger, domain.WrapError(domain.CodeInternal, err, "translation failed"))
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// handleCreateSeparate uploads compressed audio for vocal/ambient stem separation.
func (s *Server) handleCreateSeparate(w http.ResponseWriter, r *http.Request) {
	if s.opts.Separate == nil {
		writeError(w, r, s.opts.Logger, domain.NewError(domain.CodeModelUnavailable, "separate service not configured"))
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxASRUPloadBytes+(1<<20))
	reader, err := r.MultipartReader()
	if err != nil {
		writeError(w, r, s.opts.Logger, domain.NewError(domain.CodeInvalidArgument, "expected multipart/form-data body"))
		return
	}
	taskID := "sep_" + domain.NewID()
	stagingPath := ""
	submitted := false
	defer func() {
		if !submitted && stagingPath != "" {
			_ = s.opts.Blobs.Discard(stagingPath)
		}
	}()

	for {
		part, partErr := reader.NextPart()
		if errors.Is(partErr, io.EOF) {
			break
		}
		if partErr != nil {
			writeError(w, r, s.opts.Logger, domain.WrapError(domain.CodeInvalidArgument, partErr, "malformed multipart body"))
			return
		}
		if part.FormName() == "file" {
			p, _, err := s.opts.Blobs.SaveStaging(taskID, part, maxASRUPloadBytes)
			part.Close()
			if err != nil {
				writeError(w, r, s.opts.Logger, domain.WrapError(domain.CodeInvalidArgument, err, "could not store audio"))
				return
			}
			stagingPath = p
		} else {
			part.Close()
		}
	}
	if stagingPath == "" {
		writeError(w, r, s.opts.Logger, domain.NewError(domain.CodeInvalidArgument, "file part is required"))
		return
	}
	task, err := s.opts.Separate.Submit(taskID, stagingPath)
	if err != nil {
		writeError(w, r, s.opts.Logger, domain.WrapError(domain.CodeInternal, err, "could not start separation"))
		return
	}
	submitted = true
	writeJSON(w, http.StatusAccepted, map[string]any{
		"task_id":     task.ID,
		"status":      task.Status,
		"poll_url":    "/v1/audio/separate/" + task.ID,
		"ambient_url": "/v1/audio/separate/" + task.ID + "/ambient",
		"created_at":  task.CreatedAt.UTC().Format(time.RFC3339),
	})
}

func (s *Server) handleGetSeparate(w http.ResponseWriter, r *http.Request) {
	if s.opts.Separate == nil {
		writeError(w, r, s.opts.Logger, domain.NewError(domain.CodeModelUnavailable, "separate service not configured"))
		return
	}
	taskID := chi.URLParam(r, "taskID")
	task, err := s.opts.Separate.Get(taskID)
	if err != nil {
		writeError(w, r, s.opts.Logger, err)
		return
	}
	resp := map[string]any{
		"task_id":    task.ID,
		"status":     task.Status,
		"created_at": task.CreatedAt.UTC().Format(time.RFC3339),
	}
	if task.Status == "succeeded" {
		resp["ambient_url"] = "/v1/audio/separate/" + task.ID + "/ambient"
	}
	if task.Error != "" {
		resp["error"] = task.Error
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleDownloadAmbient(w http.ResponseWriter, r *http.Request) {
	if s.opts.Separate == nil {
		writeError(w, r, s.opts.Logger, domain.NewError(domain.CodeModelUnavailable, "separate service not configured"))
		return
	}
	taskID := chi.URLParam(r, "taskID")
	task, err := s.opts.Separate.Get(taskID)
	if err != nil || task.Status != "succeeded" || task.AmbientPath == "" {
		writeError(w, r, s.opts.Logger, domain.NewError(domain.CodeGone, "ambient stem is not available"))
		return
	}
	f, err := os.Open(task.AmbientPath)
	if err != nil {
		writeError(w, r, s.opts.Logger, domain.NewError(domain.CodeGone, "ambient stem has expired"))
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		writeError(w, r, s.opts.Logger, domain.NewError(domain.CodeGone, "ambient stem has expired"))
		return
	}
	w.Header().Set("Content-Type", "audio/ogg")
	w.Header().Set("Content-Length", strconv.FormatInt(info.Size(), 10))
	w.Header().Set("Content-Disposition", `attachment; filename="ambient-`+taskID+`.opus"`)
	w.WriteHeader(http.StatusOK)
	if _, err := io.Copy(w, f); err == nil {
		s.opts.Separate.MarkDownloaded(taskID)
	}
}

type diarizeRequest struct {
	MaxSpeakers int                    `json:"max_speakers"`
	Segments    []diarize.SegmentInput `json:"segments"`
}

// handleDiarize assigns speaker IDs (S1..S4) to subtitle segments.
// Supports both pure JSON ({max_speakers, segments}) and multipart (file + metadata).
func (s *Server) handleDiarize(w http.ResponseWriter, r *http.Request) {
	var req diarizeRequest
	ct := strings.ToLower(r.Header.Get("Content-Type"))
	if strings.HasPrefix(ct, "multipart/form-data") {
		reader, err := r.MultipartReader()
		if err != nil {
			writeError(w, r, s.opts.Logger, domain.NewError(domain.CodeInvalidArgument, "malformed multipart body"))
			return
		}
		tmpID := "dia_" + domain.NewID()
		staging := ""
		defer func() {
			if staging != "" {
				_ = s.opts.Blobs.Discard(staging)
			}
		}()
		for {
			part, partErr := reader.NextPart()
			if errors.Is(partErr, io.EOF) {
				break
			}
			if partErr != nil {
				writeError(w, r, s.opts.Logger, domain.NewError(domain.CodeInvalidArgument, "malformed multipart body"))
				return
			}
			switch part.FormName() {
			case "file":
				if p, _, err := s.opts.Blobs.SaveStaging(tmpID, part, maxASRUPloadBytes); err == nil {
					staging = p
				}
			case "payload":
				_ = json.NewDecoder(part).Decode(&req)
			}
			part.Close()
		}
	} else {
		if err := decodeJSON(w, r, &req, s.opts.Config.HTTP.MaxBodyBytes); err != nil {
			writeError(w, r, s.opts.Logger, err)
			return
		}
	}
	res := diarize.Assign(req.Segments, req.MaxSpeakers)
	writeJSON(w, http.StatusOK, res)
}
