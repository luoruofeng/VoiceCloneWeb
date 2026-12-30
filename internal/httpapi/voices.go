package httpapi

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/luoruofeng/voice-clone-web/internal/blobs"
	"github.com/luoruofeng/voice-clone-web/internal/domain"
)

const (
	maxNameRunes       = 64
	maxTranscriptRunes = 500
)

type voiceResponse struct {
	VoiceID    string `json:"voice_id"`
	Name       string `json:"name,omitempty"`
	Status     string `json:"status"`
	DurationMS int    `json:"duration_ms"`
	SampleRate int    `json:"sample_rate"`
	CreatedAt  string `json:"created_at"`
}

func toVoiceResponse(v *domain.Voice) voiceResponse {
	return voiceResponse{
		VoiceID: v.ID, Name: v.Name, Status: "ready",
		DurationMS: v.DurationMS, SampleRate: v.SampleRate,
		CreatedAt: v.CreatedAt.UTC().Format(time.RFC3339),
	}
}

// handleCreateVoice accepts a multipart upload: the sample is streamed straight
// to disk (never buffered in memory), probed with ffprobe, quality gated and
// only then committed. A rejected upload leaves nothing behind.
func (s *Server) handleCreateVoice(w http.ResponseWriter, r *http.Request) {
	maxBytes := s.opts.Config.Storage.MaxUploadBytes
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes+(1<<20))

	reader, err := r.MultipartReader()
	if err != nil {
		writeError(w, r, s.opts.Logger, domain.NewError(domain.CodeInvalidArgument, "expected multipart/form-data body"))
		return
	}

	voiceID := "v_" + domain.NewID()
	committed := false
	defer func() {
		if !committed {
			s.abortUpload(voiceID)
		}
	}()
	name, transcript := "", ""
	staging := ""
	var size int64

	for {
		part, partErr := reader.NextPart()
		if errors.Is(partErr, io.EOF) {
			break
		}
		if partErr != nil {
			s.abortUpload(voiceID)
			var tooLarge *http.MaxBytesError
			if errors.As(partErr, &tooLarge) {
				writeError(w, r, s.opts.Logger, domain.NewError(domain.CodePayloadTooLarge,
					"upload exceeds %d bytes", maxBytes))
				return
			}
			writeError(w, r, s.opts.Logger, domain.WrapError(domain.CodeInvalidArgument, partErr, "malformed multipart body"))
			return
		}
		switch part.FormName() {
		case "file":
			if staging != "" {
				part.Close()
				s.abortUpload(voiceID)
				writeError(w, r, s.opts.Logger, domain.NewError(domain.CodeInvalidArgument, "only one file part is allowed"))
				return
			}
			staging, size, _, err = s.opts.Blobs.SaveVoiceSample(voiceID, part, maxBytes)
			if err != nil {
				part.Close()
				s.abortUpload(voiceID)
				// Too many bytes is 413; anything else is a malformed request.
				if errors.Is(err, blobs.ErrTooLarge) {
					writeError(w, r, s.opts.Logger, domain.NewError(domain.CodePayloadTooLarge,
						"upload exceeds %d bytes", maxBytes))
					return
				}
				writeError(w, r, s.opts.Logger, domain.WrapError(domain.CodeInvalidArgument, err, "could not store sample"))
				return
			}
		case "name":
			if name, err = readLimitedString(part, maxNameRunes*4); err != nil {
				part.Close()
				s.abortUpload(voiceID)
				writeError(w, r, s.opts.Logger, domain.NewError(domain.CodeInvalidArgument, "name exceeds %d characters", maxNameRunes))
				return
			}
		case "transcript":
			if transcript, err = readLimitedString(part, maxTranscriptRunes*4); err != nil {
				part.Close()
				s.abortUpload(voiceID)
				writeError(w, r, s.opts.Logger, domain.NewError(domain.CodeInvalidArgument, "transcript exceeds %d characters", maxTranscriptRunes))
				return
			}
		}
		part.Close()
	}

	if staging == "" {
		s.abortUpload(voiceID)
		writeError(w, r, s.opts.Logger, domain.NewError(domain.CodeInvalidArgument, "file part is required"))
		return
	}
	if len([]rune(name)) > maxNameRunes {
		s.abortUpload(voiceID)
		writeError(w, r, s.opts.Logger, domain.NewError(domain.CodeInvalidArgument, "name exceeds %d characters", maxNameRunes))
		return
	}
	if len([]rune(transcript)) > maxTranscriptRunes {
		s.abortUpload(voiceID)
		writeError(w, r, s.opts.Logger, domain.NewError(domain.CodeInvalidArgument, "transcript exceeds %d characters", maxTranscriptRunes))
		return
	}

	probe, err := s.opts.Prober.ProbeFile(r.Context(), staging)
	if err != nil {
		s.abortUpload(voiceID)
		writeError(w, r, s.opts.Logger, domain.NewError(domain.CodeUnprocessableAudio,
			"unsupported_format: %s", err))
		return
	}
	if extForCodec(probe.Codec) == "" {
		s.abortUpload(voiceID)
		writeError(w, r, s.opts.Logger, domain.NewError(domain.CodeUnprocessableAudio,
			"unsupported_format: codec %q", probe.Codec))
		return
	}
	audioCfg := s.opts.Config.Audio
	thresholds := domain.DefaultQualityThresholds()
	thresholds.MinSeconds = audioCfg.MinSeconds
	thresholds.MaxSeconds = audioCfg.MaxSeconds
	thresholds.MinSampleRate = audioCfg.MinSampleRate
	thresholds.MaxChannels = audioCfg.MaxChannels
	thresholds.MaxSilence = audioCfg.MaxSilenceRatio
	thresholds.MaxClipping = audioCfg.MaxClippingRatio
	if _, notes, ok := thresholds.Evaluate(probe); !ok {
		s.abortUpload(voiceID)
		writeError(w, r, s.opts.Logger, domain.NewError(domain.CodeUnprocessableAudio,
			"audio rejected: %s", strings.Join(notes, ",")))
		return
	}

	// Normalize before committing: the model always sees 24 kHz mono WAV with
	// the head and tail silence trimmed, whatever the client uploaded.
	normalizedPath, err := s.opts.Blobs.NormalizeTarget(voiceID)
	if err != nil {
		s.abortUpload(voiceID)
		writeError(w, r, s.opts.Logger, domain.WrapError(domain.CodeInternal, err, "could not allocate normalized sample"))
		return
	}
	finalProbe, err := s.opts.Prober.Normalize(r.Context(), staging, normalizedPath)
	if err != nil {
		s.abortUpload(voiceID)
		writeError(w, r, s.opts.Logger, domain.WrapError(domain.CodeInternal, err, "could not normalize audio"))
		return
	}
	sha, err := blobs.HashFile(normalizedPath)
	if err != nil {
		s.abortUpload(voiceID)
		writeError(w, r, s.opts.Logger, domain.WrapError(domain.CodeInternal, err, "could not hash sample"))
		return
	}
	finalPath, err := s.opts.Blobs.CommitVoiceSample(voiceID, normalizedPath, "wav")
	if err != nil {
		s.abortUpload(voiceID)
		writeError(w, r, s.opts.Logger, domain.WrapError(domain.CodeInternal, err, "could not commit sample"))
		return
	}
	if err := s.opts.Blobs.Discard(staging); err != nil {
		s.opts.Logger.Warn("discard raw upload", "voice_id", voiceID, "error", err)
	}
	voice := &domain.Voice{
		ID: voiceID, Name: name, Transcript: transcript,
		SamplePath: finalPath, SampleSHA256: sha,
		DurationMS: finalProbe.DurationMS, SampleRate: finalProbe.SampleRate,
		CreatedAt: s.now().UTC(),
	}
	if err := s.opts.Store.CreateVoice(r.Context(), voice); err != nil {
		s.abortUpload(voiceID)
		writeError(w, r, s.opts.Logger, err)
		return
	}
	committed = true
	s.opts.Logger.Info("voice created", "voice_id", voiceID, "bytes", size,
		"duration_ms", probe.DurationMS, "sha256", sha)
	writeJSON(w, http.StatusCreated, toVoiceResponse(voice))
}

func (s *Server) handleListVoices(w http.ResponseWriter, r *http.Request) {
	voices, err := s.opts.Store.ListVoices(r.Context())
	if err != nil {
		writeError(w, r, s.opts.Logger, err)
		return
	}
	items := make([]voiceResponse, 0, len(voices))
	for _, v := range voices {
		items = append(items, toVoiceResponse(v))
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) handleDeleteVoice(w http.ResponseWriter, r *http.Request) {
	voiceID := chi.URLParam(r, "voiceID")
	if err := s.opts.Store.DeleteVoice(r.Context(), voiceID, s.now().UTC()); err != nil {
		writeError(w, r, s.opts.Logger, err)
		return
	}
	if err := s.opts.Blobs.RemoveVoice(voiceID); err != nil {
		s.opts.Logger.Warn("remove voice sample", "voice_id", voiceID, "error", err)
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) abortUpload(voiceID string) {
	if err := s.opts.Blobs.RemoveVoice(voiceID); err != nil {
		s.opts.Logger.Warn("cleanup rejected upload", "voice_id", voiceID, "error", err)
	}
}

func readLimitedString(r io.Reader, max int) (string, error) {
	buf, err := io.ReadAll(io.LimitReader(r, int64(max)+1))
	if err != nil {
		return "", err
	}
	if len(buf) > max {
		return "", domain.NewError(domain.CodeInvalidArgument, "field exceeds %d bytes", max)
	}
	return strings.TrimSpace(string(buf)), nil
}

// extForCodec maps an ffprobe codec name to a file extension. The extension is
// derived from the probed stream, never from the client filename.
func extForCodec(codec string) string {
	switch strings.ToLower(codec) {
	case "pcm_s16le", "pcm_s24le", "pcm_s32le", "pcm_f32le", "pcm_u8", "pcm_s16be":
		return "wav"
	case "mp3":
		return "mp3"
	case "aac":
		return "m4a"
	case "flac":
		return "flac"
	case "opus":
		return "opus"
	case "vorbis":
		return "ogg"
	default:
		return ""
	}
}
