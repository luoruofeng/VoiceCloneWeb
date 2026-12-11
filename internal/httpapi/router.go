package httpapi

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/luoruofeng/voice-clone-web/internal/blobs"
	"github.com/luoruofeng/voice-clone-web/internal/config"
	"github.com/luoruofeng/voice-clone-web/internal/domain"
	"github.com/luoruofeng/voice-clone-web/internal/ratelimit"
	"github.com/luoruofeng/voice-clone-web/internal/security"
	"github.com/luoruofeng/voice-clone-web/internal/tts"
	"github.com/luoruofeng/voice-clone-web/internal/worker"
)

// AudioProcessor inspects reference audio and normalizes it for the model. The
// concrete implementation shells out to ffprobe/ffmpeg; tests inject a
// deterministic fake.
type AudioProcessor interface {
	ProbeFile(ctx context.Context, path string) (domain.AudioProbe, error)
	Normalize(ctx context.Context, srcPath, dstPath string) (domain.AudioProbe, error)
}

// Options configures the HTTP server.
type Options struct {
	Config  *config.Config
	Logger  *slog.Logger
	Auth    security.TokenValidator
	Limiter ratelimit.Limiter
	Store   domain.Store
	Blobs   *blobs.Store
	Worker  *worker.Worker
	Prober  AudioProcessor
	// TTS is optional: when it reports an open breaker, submissions are refused
	// with 503 MODEL_UNAVAILABLE instead of being queued to fail.
	TTS tts.Client
	Now func() time.Time
}

// Server wires routes and middleware.
type Server struct {
	opts Options
	mw   *middleware
	now  func() time.Time
}

// New builds the API server.
func New(opts Options) *Server {
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	return &Server{
		opts: opts,
		now:  now,
		mw: &middleware{
			logger:  opts.Logger,
			auth:    opts.Auth,
			limiter: opts.Limiter,
		},
	}
}

// Handler returns the HTTP handler tree.
func (s *Server) Handler() http.Handler {
	r := chi.NewRouter()
	// Order matters: panic recovery is outermost so every later middleware and
	// handler is covered, then request id, then access logging.
	r.Use(s.mw.recover, s.mw.requestID, s.mw.logging)

	r.Get("/health/live", s.handleLive)

	voiceBodyLimit := s.opts.Config.Storage.MaxUploadBytes + (1 << 20)
	r.Route("/v1", func(r chi.Router) {
		r.Use(s.mw.authenticate)

		r.With(s.mw.rateLimit(30, time.Minute), s.mw.bodyLimit(voiceBodyLimit)).Post("/voices", s.handleCreateVoice)
		r.Get("/voices", s.handleListVoices)
		r.Delete("/voices/{voiceID}", s.handleDeleteVoice)

		r.With(s.mw.rateLimit(30, time.Minute), s.mw.bodyLimit(s.opts.Config.HTTP.MaxBodyBytes)).Post("/jobs", s.handleCreateJob)
		r.Get("/jobs/{jobID}", s.handleGetJob)
		r.Get("/audio/{token}", s.handleDownload)
	})

	r.NotFound(func(w http.ResponseWriter, r *http.Request) {
		writeError(w, r, s.opts.Logger, domain.NewError(domain.CodeNotFound, "route not found"))
	})
	r.MethodNotAllowed(func(w http.ResponseWriter, r *http.Request) {
		writeError(w, r, s.opts.Logger, domain.NewError(domain.CodeInvalidArgument, "method not allowed"))
	})
	return r
}

func (s *Server) handleLive(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}
