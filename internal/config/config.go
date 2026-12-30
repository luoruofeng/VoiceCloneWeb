// Package config loads and validates runtime configuration from environment
// variables. Everything has a development default so `go run ./cmd/server`
// works with no setup.
package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// Environment names.
const (
	EnvDevelopment = "development"
	EnvProduction  = "production"
)

// DefaultAPIKey is the development placeholder. It must never be used in
// production, where a real secret is required.
const DefaultAPIKey = "dev-only-insecure-key-change-me"

// Config is the fully resolved configuration.
type Config struct {
	Env       string
	HTTP      HTTP
	Auth      Auth
	Storage   Storage
	Audio     Audio
	Inference Inference
	Limits    Limits
	Worker    Worker
	Telemetry Telemetry
}

// HTTP holds server hardening parameters.
type HTTP struct {
	Addr               string
	ReadHeaderTimeout  time.Duration
	ReadTimeout        time.Duration
	WriteTimeout       time.Duration
	IdleTimeout        time.Duration
	ShutdownTimeout    time.Duration
	MaxHeaderBytes     int
	MaxBodyBytes       int64
	CORSAllowedOrigins []string
	EnableCOOPCOEP     bool
	StaticDir          string
}

// Auth holds the single shared API key and browser session settings.
type Auth struct {
	APIKey              string
	AllowBrowserSession bool
	SessionTTL          time.Duration
}

// Storage holds the local data directory settings.
type Storage struct {
	DataDir        string
	MaxUploadBytes int64
}

// Audio holds the reference sample gates. Every gate is configurable so a
// deployment can trade strictness without a rebuild.
type Audio struct {
	MinSeconds       float64
	MaxSeconds       float64
	MinSampleRate    int
	MaxChannels      int
	MaxSilenceRatio  float64
	MaxClippingRatio float64
}

// Inference describes the single model worker.
type Inference struct {
	Mode             string // grpc | mock
	Addr             string
	ModelVersion     string
	DialTimeout      time.Duration
	RequestTimeout   time.Duration
	FailureThreshold int
	Cooldown         time.Duration
	CAFile           string
	CertFile         string
	KeyFile          string
}

// Limits holds the request and retention limits.
type Limits struct {
	MaxTexts        int
	MaxCharsPerText int
	MaxTotalChars   int
	JobTTL          time.Duration
	OutputTTL       time.Duration
	OutputGrace     time.Duration
	VoiceTTL        time.Duration
	StagingTTL      time.Duration
	TaskTTL         time.Duration
	OrphanGrace     time.Duration
	CleanerInterval time.Duration
	DownloadTTL     time.Duration
	MinFreeDisk     int64
}

// Worker holds the queue size.
type Worker struct {
	QueueSize int
}

// Telemetry holds logging settings.
type Telemetry struct {
	Level       string
	ServiceName string
}

// Load reads configuration from the environment and validates it.
func Load() (*Config, error) {
	cfg := Default()
	cfg.Env = env("VC_ENV", cfg.Env)

	cfg.HTTP.Addr = env("VC_HTTP_ADDR", cfg.HTTP.Addr)
	cfg.HTTP.MaxBodyBytes = int64(envInt("VC_HTTP_MAX_BODY_BYTES", int(cfg.HTTP.MaxBodyBytes)))
	cfg.HTTP.ReadHeaderTimeout = envDuration("VC_HTTP_READ_HEADER_TIMEOUT", cfg.HTTP.ReadHeaderTimeout)
	cfg.HTTP.ReadTimeout = envDuration("VC_HTTP_READ_TIMEOUT", cfg.HTTP.ReadTimeout)
	cfg.HTTP.WriteTimeout = envDuration("VC_HTTP_WRITE_TIMEOUT", cfg.HTTP.WriteTimeout)
	cfg.HTTP.IdleTimeout = envDuration("VC_HTTP_IDLE_TIMEOUT", cfg.HTTP.IdleTimeout)
	cfg.HTTP.ShutdownTimeout = envDuration("VC_HTTP_SHUTDOWN_TIMEOUT", cfg.HTTP.ShutdownTimeout)
	cfg.HTTP.CORSAllowedOrigins = envList("VC_CORS_ORIGINS", cfg.HTTP.CORSAllowedOrigins)
	cfg.HTTP.EnableCOOPCOEP = envBool("VC_COOP_COEP", cfg.HTTP.EnableCOOPCOEP)
	cfg.HTTP.StaticDir = env("VC_STATIC_DIR", cfg.HTTP.StaticDir)

	cfg.Auth.APIKey = env("VC_API_KEY", cfg.Auth.APIKey)
	cfg.Auth.AllowBrowserSession = envBool("VC_ALLOW_BROWSER_SESSION", cfg.Auth.AllowBrowserSession)
	cfg.Auth.SessionTTL = envDuration("VC_SESSION_TTL", cfg.Auth.SessionTTL)

	cfg.Storage.DataDir = env("VC_DATA_DIR", cfg.Storage.DataDir)
	cfg.Storage.MaxUploadBytes = int64(envInt("VC_STORAGE_MAX_UPLOAD_MB", int(cfg.Storage.MaxUploadBytes/1e6))) * 1e6

	cfg.Audio.MinSeconds = envFloat("VC_AUDIO_MIN_SECONDS", cfg.Audio.MinSeconds)
	cfg.Audio.MaxSeconds = envFloat("VC_AUDIO_MAX_SECONDS", cfg.Audio.MaxSeconds)
	cfg.Audio.MinSampleRate = envInt("VC_AUDIO_MIN_SAMPLE_RATE", cfg.Audio.MinSampleRate)
	cfg.Audio.MaxChannels = envInt("VC_AUDIO_MAX_CHANNELS", cfg.Audio.MaxChannels)
	cfg.Audio.MaxSilenceRatio = envFloat("VC_AUDIO_MAX_SILENCE_RATIO", cfg.Audio.MaxSilenceRatio)
	cfg.Audio.MaxClippingRatio = envFloat("VC_AUDIO_MAX_CLIPPING_RATIO", cfg.Audio.MaxClippingRatio)

	cfg.Inference.Mode = env("VC_INFERENCE_MODE", cfg.Inference.Mode)
	cfg.Inference.Addr = env("VC_INFERENCE_QWEN3_ADDR", cfg.Inference.Addr)
	cfg.Inference.ModelVersion = env("VC_INFERENCE_MODEL_VERSION", cfg.Inference.ModelVersion)
	cfg.Inference.DialTimeout = envDuration("VC_INFERENCE_DIAL_TIMEOUT", cfg.Inference.DialTimeout)
	cfg.Inference.RequestTimeout = envDuration("VC_INFERENCE_REQUEST_TIMEOUT", cfg.Inference.RequestTimeout)
	cfg.Inference.FailureThreshold = envInt("VC_INFERENCE_FAILURE_THRESHOLD", cfg.Inference.FailureThreshold)
	cfg.Inference.Cooldown = envDuration("VC_INFERENCE_COOLDOWN", cfg.Inference.Cooldown)
	cfg.Inference.CAFile = env("VC_INFERENCE_CA_FILE", "")
	cfg.Inference.CertFile = env("VC_INFERENCE_CERT_FILE", "")
	cfg.Inference.KeyFile = env("VC_INFERENCE_KEY_FILE", "")

	cfg.Limits.MaxTexts = envInt("VC_MAX_TEXTS", cfg.Limits.MaxTexts)
	cfg.Limits.MaxCharsPerText = envInt("VC_MAX_CHARS_PER_TEXT", cfg.Limits.MaxCharsPerText)
	cfg.Limits.MaxTotalChars = envInt("VC_MAX_TOTAL_CHARS", cfg.Limits.MaxTotalChars)
	cfg.Limits.JobTTL = envDuration("VC_JOB_TTL", cfg.Limits.JobTTL)
	cfg.Limits.OutputTTL = envDuration("VC_OUTPUT_TTL", cfg.Limits.OutputTTL)
	cfg.Limits.OutputGrace = envDuration("VC_OUTPUT_GRACE", cfg.Limits.OutputGrace)
	cfg.Limits.VoiceTTL = envDuration("VC_VOICE_TTL", cfg.Limits.VoiceTTL)
	cfg.Limits.StagingTTL = envDuration("VC_STAGING_TTL", cfg.Limits.StagingTTL)
	cfg.Limits.TaskTTL = envDuration("VC_TASK_TTL", cfg.Limits.TaskTTL)
	cfg.Limits.OrphanGrace = envDuration("VC_ORPHAN_GRACE", cfg.Limits.OrphanGrace)
	cfg.Limits.CleanerInterval = envDuration("VC_CLEANER_INTERVAL", cfg.Limits.CleanerInterval)
	cfg.Limits.DownloadTTL = envDuration("VC_DOWNLOAD_TTL", cfg.Limits.DownloadTTL)
	cfg.Limits.MinFreeDisk = int64(envInt("VC_MIN_FREE_DISK_MB", int(cfg.Limits.MinFreeDisk/1e6))) * 1e6

	cfg.Worker.QueueSize = envInt("VC_QUEUE_SIZE", cfg.Worker.QueueSize)

	cfg.Telemetry.Level = env("VC_LOG_LEVEL", cfg.Telemetry.Level)

	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return cfg, nil
}

// Default returns development defaults; tests use it directly.
func Default() *Config {
	return &Config{
		Env: EnvDevelopment,
		HTTP: HTTP{
			Addr:              ":8080",
			ReadHeaderTimeout: 5 * time.Second,
			ReadTimeout:       15 * time.Second,
			WriteTimeout:      30 * time.Second,
			IdleTimeout:       90 * time.Second,
			ShutdownTimeout:   25 * time.Second,
			MaxHeaderBytes:     1 << 20,
			MaxBodyBytes:       1 << 20,
			CORSAllowedOrigins: []string{"http://localhost:5173", "http://127.0.0.1:5173"},
			EnableCOOPCOEP:     true,
		},
		Auth: Auth{
			APIKey:              DefaultAPIKey,
			AllowBrowserSession: true,
			SessionTTL:          24 * time.Hour,
		},
		Storage: Storage{DataDir: "data", MaxUploadBytes: 20 << 20},
		Audio: Audio{
			MinSeconds: 3, MaxSeconds: 30,
			MinSampleRate: 16000, MaxChannels: 2,
			MaxSilenceRatio: 0.7, MaxClippingRatio: 0.05,
		},
		Inference: Inference{
			Mode:             "mock",
			Addr:             "127.0.0.1:50051",
			ModelVersion:     "Qwen3-TTS-12Hz-0.6B-Base",
			DialTimeout:      3 * time.Second,
			RequestTimeout:   120 * time.Second,
			FailureThreshold: 3,
			Cooldown:         30 * time.Second,
		},
		Limits: Limits{
			MaxTexts:        50,
			MaxCharsPerText: 500,
			MaxTotalChars:   15000,
			JobTTL:          24 * time.Hour,
			OutputTTL:       30 * time.Minute,
			OutputGrace:     5 * time.Minute,
			VoiceTTL:        24 * time.Hour,
			StagingTTL:      10 * time.Minute,
			TaskTTL:         30 * time.Minute,
			OrphanGrace:     15 * time.Minute,
			CleanerInterval: 2 * time.Minute,
			DownloadTTL:     15 * time.Minute,
			MinFreeDisk:     1 << 30,
		},
		Worker:    Worker{QueueSize: 200},
		Telemetry: Telemetry{Level: "info", ServiceName: "voice-clone"},
	}
}

// Validate enforces the invariants that must hold in every environment.
func (c *Config) Validate() error {
	switch c.Env {
	case EnvDevelopment, EnvProduction:
	default:
		return fmt.Errorf("unknown VC_ENV %q", c.Env)
	}
	if c.HTTP.MaxBodyBytes <= 0 {
		return fmt.Errorf("VC_HTTP_MAX_BODY_BYTES must be positive")
	}
	if c.HTTP.WriteTimeout <= 0 || c.HTTP.ReadHeaderTimeout <= 0 {
		return fmt.Errorf("http timeouts must be positive")
	}
	if c.Storage.DataDir == "" {
		return fmt.Errorf("VC_DATA_DIR is required")
	}
	if c.Storage.MaxUploadBytes <= 0 {
		return fmt.Errorf("VC_STORAGE_MAX_UPLOAD_MB must be positive")
	}
	if c.Audio.MinSeconds <= 0 || c.Audio.MaxSeconds <= c.Audio.MinSeconds {
		return fmt.Errorf("audio duration bounds must be positive and ordered")
	}
	if c.Audio.MinSampleRate <= 0 || c.Audio.MaxChannels <= 0 || c.Audio.MaxChannels > 2 {
		return fmt.Errorf("audio sample rate and channel gates must be valid")
	}
	if c.Audio.MaxSilenceRatio < 0 || c.Audio.MaxSilenceRatio > 1 ||
		c.Audio.MaxClippingRatio < 0 || c.Audio.MaxClippingRatio > 1 {
		return fmt.Errorf("audio quality ratios must be within [0, 1]")
	}
	if c.Limits.MaxTexts <= 0 || c.Limits.MaxCharsPerText <= 0 || c.Limits.MaxTotalChars <= 0 {
		return fmt.Errorf("text limits must be positive")
	}
	if c.Limits.OutputTTL <= 0 || c.Limits.OutputGrace < 0 {
		return fmt.Errorf("output retention must be positive")
	}
	if c.Limits.DownloadTTL <= 0 || c.Limits.DownloadTTL > time.Hour {
		return fmt.Errorf("VC_DOWNLOAD_TTL must be within (0, 1h]")
	}
	if c.Worker.QueueSize <= 0 {
		return fmt.Errorf("VC_QUEUE_SIZE must be positive")
	}
	switch c.Inference.Mode {
	case "grpc":
		if strings.TrimSpace(c.Inference.Addr) == "" {
			return fmt.Errorf("VC_INFERENCE_QWEN3_ADDR is required in grpc mode")
		}
	case "mock":
	default:
		return fmt.Errorf("unknown VC_INFERENCE_MODE %q", c.Inference.Mode)
	}
	if c.Env == EnvProduction {
		if c.Auth.APIKey == "" {
			return fmt.Errorf("VC_API_KEY is required in production")
		}
		if len(c.Auth.APIKey) < 32 {
			return fmt.Errorf("VC_API_KEY must be at least 32 characters in production")
		}
		if c.Auth.APIKey == DefaultAPIKey {
			return fmt.Errorf("VC_API_KEY still holds the development placeholder")
		}
		if c.Inference.Mode == "mock" {
			return fmt.Errorf("VC_INFERENCE_MODE=mock must not be used in production")
		}
	}
	return nil
}

// IsProduction reports whether strict production rules apply.
func (c *Config) IsProduction() bool { return c.Env == EnvProduction }

func env(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func envInt(key string, def int) int {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return def
}

func envFloat(key string, def float64) float64 {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil {
			return f
		}
	}
	return def
}

func envDuration(key string, def time.Duration) time.Duration {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			return d
		}
	}
	return def
}

func envBool(key string, def bool) bool {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			return b
		}
	}
	return def
}

func envList(key string, def []string) []string {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return def
	}
	parts := strings.Split(v, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if s := strings.TrimSpace(p); s != "" {
			out = append(out, s)
		}
	}
	return out
}
