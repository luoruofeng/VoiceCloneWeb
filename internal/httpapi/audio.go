package httpapi

import (
	"context"
	"io"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/luoruofeng/voice-clone-web/internal/domain"
)

// handleDownload streams one rendered file. The file is only marked as
// downloaded after the bytes were handed to the client without a write error,
// so an interrupted transfer can still be retried inside the grace window.
func (s *Server) handleDownload(w http.ResponseWriter, r *http.Request) {
	token := chi.URLParam(r, "token")
	jobID, index, err := s.opts.Blobs.Verify(token)
	if err != nil {
		writeError(w, r, s.opts.Logger, domain.NewError(domain.CodeGone, "download link is invalid or expired"))
		return
	}
	job, err := s.opts.Store.GetJob(r.Context(), jobID)
	if err != nil {
		writeError(w, r, s.opts.Logger, domain.NewError(domain.CodeGone, "result is no longer available"))
		return
	}
	if index < 0 || index >= len(job.Items) {
		writeError(w, r, s.opts.Logger, domain.NewError(domain.CodeGone, "result is no longer available"))
		return
	}
	item := job.Items[index]
	if item.Status != domain.ItemSucceeded {
		writeError(w, r, s.opts.Logger, domain.NewError(domain.CodeGone, "result has expired, submit the text again"))
		return
	}
	file, err := s.opts.Blobs.OpenOutput(jobID, index)
	if err != nil {
		writeError(w, r, s.opts.Logger, domain.NewError(domain.CodeGone, "result has expired, submit the text again"))
		return
	}
	defer file.Close()

	info, err := file.Stat()
	if err != nil || info.Size() == 0 {
		writeError(w, r, s.opts.Logger, domain.NewError(domain.CodeGone, "result has expired, submit the text again"))
		return
	}

	ext := strings.TrimPrefix(strings.ToLower(filepath.Ext(file.Name())), ".")
	contentType := "audio/wav"
	switch ext {
	case "opus":
		contentType = "audio/ogg"
	case "m4a":
		contentType = "audio/mp4"
	default:
		ext = "wav"
	}

	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Length", strconv.FormatInt(info.Size(), 10))
	w.Header().Set("Content-Disposition", `attachment; filename="`+jobID+`-`+strconv.Itoa(index)+`.`+ext+`"`)
	w.WriteHeader(http.StatusOK)
	if _, err := io.Copy(w, file); err != nil {
		// The client went away mid transfer: keep the file for a retry.
		s.opts.Logger.Warn("download interrupted", "job_id", jobID, "index", index, "error", err)
		return
	}
	if _, err := s.opts.Store.MarkDownloaded(context.WithoutCancel(r.Context()), jobID, index, s.now().UTC()); err != nil {
		s.opts.Logger.Warn("mark downloaded", "job_id", jobID, "index", index, "error", err)
	}
}
