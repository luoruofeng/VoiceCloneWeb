package config

import (
	"strings"
	"testing"
	"time"
)

func TestDevelopmentDefaultsAreValid(t *testing.T) {
	cfg := Default()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("development defaults must validate: %v", err)
	}
	if cfg.Inference.Mode != "mock" {
		t.Fatalf("development default should use mock inference, got %q", cfg.Inference.Mode)
	}
}

func TestProductionRejectsPlaceholderKey(t *testing.T) {
	cfg := Default()
	cfg.Env = EnvProduction
	cfg.Inference.Mode = "grpc"
	cfg.Inference.Addr = "127.0.0.1:50051"

	if err := cfg.Validate(); err == nil {
		t.Fatal("production must reject the development placeholder key")
	}

	cfg.Auth.APIKey = strings.Repeat("k", 16)
	if err := cfg.Validate(); err == nil {
		t.Fatal("production must reject a short key")
	}

	cfg.Auth.APIKey = strings.Repeat("k", 32)
	if err := cfg.Validate(); err != nil {
		t.Fatalf("production with a strong key should validate: %v", err)
	}
}

func TestProductionRejectsMockInference(t *testing.T) {
	cfg := Default()
	cfg.Env = EnvProduction
	cfg.Auth.APIKey = strings.Repeat("k", 32)
	if err := cfg.Validate(); err == nil {
		t.Fatal("production must not run with mock inference")
	}
}

func TestInvalidLimitsAreRejected(t *testing.T) {
	cases := map[string]func(*Config){
		"no texts":        func(c *Config) { c.Limits.MaxTexts = 0 },
		"no chars":        func(c *Config) { c.Limits.MaxCharsPerText = 0 },
		"audio unordered": func(c *Config) { c.Audio.MaxSeconds = c.Audio.MinSeconds },
		"bad retention":   func(c *Config) { c.Limits.OutputTTL = 0 },
		"bad download":    func(c *Config) { c.Limits.DownloadTTL = 2 * time.Hour },
		"no queue":        func(c *Config) { c.Worker.QueueSize = 0 },
		"bad inference":   func(c *Config) { c.Inference.Mode = "magic" },
		"no address":      func(c *Config) { c.Inference.Mode = "grpc"; c.Inference.Addr = "" },
		"no data dir":     func(c *Config) { c.Storage.DataDir = "" },
		"bad env":         func(c *Config) { c.Env = "staging-ish" },
	}
	for name, mutate := range cases {
		cfg := Default()
		mutate(cfg)
		if err := cfg.Validate(); err == nil {
			t.Errorf("%s: expected a validation error", name)
		}
	}
}
