// Command server runs the whole minimal service: HTTP API, job queue and the
// single GPU consumer all live in this process.
package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/luoruofeng/voice-clone-web/internal/asr"
	"github.com/luoruofeng/voice-clone-web/internal/audio"
	"github.com/luoruofeng/voice-clone-web/internal/blobs"
	"github.com/luoruofeng/voice-clone-web/internal/cleaner"
	"github.com/luoruofeng/voice-clone-web/internal/config"
	"github.com/luoruofeng/voice-clone-web/internal/httpapi"
	"github.com/luoruofeng/voice-clone-web/internal/observability"
	"github.com/luoruofeng/voice-clone-web/internal/ratelimit"
	"github.com/luoruofeng/voice-clone-web/internal/security"
	"github.com/luoruofeng/voice-clone-web/internal/separate"
	"github.com/luoruofeng/voice-clone-web/internal/store"
	"github.com/luoruofeng/voice-clone-web/internal/translate"
	"github.com/luoruofeng/voice-clone-web/internal/tts"
	"github.com/luoruofeng/voice-clone-web/internal/worker"
)

func main() {
	os.Exit(run())
}

func run() int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cfg, err := config.Load()
	if err != nil {
		slog.Error("load config", "error", err)
		return 1
	}
	logger := observability.NewLogger(cfg.Telemetry.Level, cfg.Telemetry.ServiceName, cfg.Env)
	slog.SetDefault(logger)

	dbPath := filepath.Join(cfg.Storage.DataDir, "app.db")
	if err := os.MkdirAll(cfg.Storage.DataDir, 0o750); err != nil {
		logger.Error("create data dir", "error", err)
		return 1
	}
	db, err := store.Open(dbPath)
	if err != nil {
		logger.Error("open database", "error", err)
		return 1
	}
	defer db.Close()

	// The download token key is derived from the API key so one secret is
	// enough for the whole deployment.
	secret := sha256.Sum256([]byte("download:" + cfg.Auth.APIKey))
	files, err := blobs.New(cfg.Storage.DataDir, secret[:])
	if err != nil {
		logger.Error("open data directory", "error", err)
		return 1
	}

	engine, closeEngine, err := buildEngine(cfg, logger)
	if err != nil {
		logger.Error("build inference client", "error", err)
		return 1
	}
	defer closeEngine()

	workerOpts := worker.Options{
		Store: db, Blobs: files, TTS: engine, Logger: logger,
		// One GPU is one pipeline: extra consumers only add contention.
		Concurrency:      1,
		QueueSize:        cfg.Worker.QueueSize,
		ItemTimeout:      cfg.Inference.RequestTimeout,
		MaxOutputSeconds: int(cfg.Audio.MaxSeconds),
		SampleRate:       24000,
		Format:           "wav",
	}
	queue, err := worker.New(workerOpts)
	if err != nil {
		logger.Error("build worker", "error", err)
		return 1
	}
	queue.Start(ctx)

	// Recover jobs that were in flight when the process stopped. Because the
	// process is the only owner of the queue, this is the whole crash recovery.
	recovered, err := db.ResetRunning(ctx)
	if err != nil {
		logger.Error("reset running jobs", "error", err)
		return 1
	}
	queue.Enqueue(ctx, recovered)
	if len(recovered) > 0 {
		logger.Warn("recovered jobs after restart", "jobs", len(recovered))
	}

	asrSvc := asr.NewService(files, nil, time.Now)
	sepSvc := separate.NewService(files, time.Now)
	transProvider := translate.NewFromEnv()

	c, err := cleaner.New(cleaner.Options{
		Store:       db,
		Files:       files,
		ASR:         asrSvc,
		Separate:    sepSvc,
		Logger:      logger,
		Grace:       cfg.Limits.OutputGrace,
		OutputTTL:   cfg.Limits.OutputTTL,
		JobTTL:      cfg.Limits.JobTTL,
		VoiceTTL:    cfg.Limits.VoiceTTL,
		StagingTTL:  cfg.Limits.StagingTTL,
		TaskTTL:     cfg.Limits.TaskTTL,
		OrphanGrace: cfg.Limits.OrphanGrace,
		MinFreeDisk: cfg.Limits.MinFreeDisk,
		Interval:    cfg.Limits.CleanerInterval,
	})
	if err != nil {
		logger.Error("build cleaner", "error", err)
		return 1
	}
	if _, err := c.BootSweep(ctx); err != nil {
		logger.Warn("boot sweep warning", "error", err)
	}
	go c.Run(ctx)

	prober := audio.NewProber()
	if !prober.Available() {
		logger.Warn("ffprobe not found: voice uploads will be rejected; install ffmpeg")
	}
	api := httpapi.New(httpapi.Options{
		Config: cfg, Logger: logger,
		Auth:      security.NewAPIKeyValidator(cfg.Auth.APIKey),
		Limiter:   ratelimit.NewMemory(),
		Store:     db, Blobs: files, Worker: queue,
		Prober:    prober,
		TTS:       engine,
		ASR:       asrSvc,
		Translate: transProvider,
		Separate:  sepSvc,
	})
	server := &http.Server{
		Addr:              cfg.HTTP.Addr,
		Handler:           api.Handler(),
		ReadHeaderTimeout: cfg.HTTP.ReadHeaderTimeout,
		ReadTimeout:       cfg.HTTP.ReadTimeout,
		WriteTimeout:      cfg.HTTP.WriteTimeout,
		IdleTimeout:       cfg.HTTP.IdleTimeout,
		MaxHeaderBytes:    cfg.HTTP.MaxHeaderBytes,
	}

	errCh := make(chan error, 1)
	go func() {
		logger.Info("listening", "addr", cfg.HTTP.Addr, "env", cfg.Env, "db", dbPath,
			"inference", cfg.Inference.Mode)
		if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	select {
	case <-ctx.Done():
		logger.Info("shutdown signal received")
	case err := <-errCh:
		logger.Error("http server failed", "error", err)
		return 1
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.HTTP.ShutdownTimeout)
	defer cancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		logger.Error("graceful shutdown failed", "error", err)
	}
	if err := queue.WaitContext(shutdownCtx); err != nil {
		logger.Warn("worker drain timed out", "error", err)
	}
	logger.Info("stopped")
	return 0
}

func buildEngine(cfg *config.Config, logger *slog.Logger) (tts.Client, func(), error) {
	if cfg.Inference.Mode == "mock" {
		logger.Warn("mock inference: audio is a generated tone, not speech")
		return tts.NewMock(), func() {}, nil
	}
	client, err := tts.NewGRPC(tts.GRPCOptions{
		Addr:             cfg.Inference.Addr,
		ModelVersion:     cfg.Inference.ModelVersion,
		DialTimeout:      cfg.Inference.DialTimeout,
		RequestTimeout:   cfg.Inference.RequestTimeout,
		FailureThreshold: cfg.Inference.FailureThreshold,
		Cooldown:         cfg.Inference.Cooldown,
		CAFile:           cfg.Inference.CAFile,
		CertFile:         cfg.Inference.CertFile,
		KeyFile:          cfg.Inference.KeyFile,
	})
	if err != nil {
		return nil, nil, err
	}
	return client, func() { _ = client.Close() }, nil
}
