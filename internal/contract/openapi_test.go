// Package contract keeps the published OpenAPI document and the router in sync.
// A documented path that does not exist, or a route nobody documented, is a
// client breaking change and fails the build.
package contract

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"go.yaml.in/yaml/v3"

	"github.com/luoruofeng/voice-clone-web/internal/blobs"
	"github.com/luoruofeng/voice-clone-web/internal/config"
	"github.com/luoruofeng/voice-clone-web/internal/domain"
	"github.com/luoruofeng/voice-clone-web/internal/httpapi"
	"github.com/luoruofeng/voice-clone-web/internal/ratelimit"
	"github.com/luoruofeng/voice-clone-web/internal/security"
	"github.com/luoruofeng/voice-clone-web/internal/store"
	"github.com/luoruofeng/voice-clone-web/internal/tts"
	"github.com/luoruofeng/voice-clone-web/internal/worker"
)

type openAPIDoc struct {
	Paths map[string]map[string]yaml.Node `yaml:"paths"`
}

func TestRouterMatchesOpenAPI(t *testing.T) {
	routes := servedRoutes(t)

	raw, err := os.ReadFile(filepath.Join("..", "..", "docs", "openapi.yaml"))
	if err != nil {
		t.Fatalf("read openapi.yaml: %v", err)
	}
	var doc openAPIDoc
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("parse openapi.yaml: %v", err)
	}
	if len(doc.Paths) == 0 {
		t.Fatal("openapi.yaml documents no paths")
	}

	documented := map[string]bool{}
	for path, ops := range doc.Paths {
		for method := range ops {
			switch strings.ToLower(method) {
			case "get", "post", "put", "patch", "delete":
			default:
				continue
			}
			key := strings.ToUpper(method) + " " + normalize(path)
			documented[key] = true
			if !routes[key] {
				t.Errorf("documented but not served: %s", key)
			}
		}
	}

	var undocumented []string
	for route := range routes {
		if !documented[route] {
			undocumented = append(undocumented, route)
		}
	}
	sort.Strings(undocumented)
	for _, route := range undocumented {
		t.Errorf("served but not documented: %s", route)
	}
}

func servedRoutes(t *testing.T) map[string]bool {
	t.Helper()
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "app.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	files, err := blobs.New(dir, []byte("contract-test-secret"))
	if err != nil {
		t.Fatalf("open blobs: %v", err)
	}
	queue, err := worker.New(worker.Options{Store: db, Blobs: files, TTS: tts.NewMock()})
	if err != nil {
		t.Fatalf("build worker: %v", err)
	}
	cfg := config.Default()
	server := httpapi.New(httpapi.Options{
		Config:  cfg,
		Auth:    security.NewAPIKeyValidator(cfg.Auth.APIKey),
		Limiter: ratelimit.NewMemory(),
		Store:   db,
		Blobs:   files,
		Worker:  queue,
		Prober:  stubProber{},
	})
	mux, ok := server.Handler().(*chi.Mux)
	if !ok {
		t.Fatalf("unexpected handler type %T", server.Handler())
	}
	routes := map[string]bool{}
	if err := chi.Walk(mux, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		routes[method+" "+normalize(route)] = true
		return nil
	}); err != nil {
		t.Fatalf("walk routes: %v", err)
	}
	return routes
}

// normalize drops parameter names so {voiceID} and {voiceId} compare equal.
func normalize(path string) string {
	var b strings.Builder
	depth := 0
	for _, ch := range path {
		switch ch {
		case '{':
			depth++
			b.WriteRune('{')
		case '}':
			depth--
			b.WriteRune('}')
		default:
			if depth == 0 {
				b.WriteRune(ch)
			}
		}
	}
	return b.String()
}

type stubProber struct{}

func (stubProber) ProbeFile(_ context.Context, _ string) (domain.AudioProbe, error) {
	return domain.AudioProbe{}, nil
}

func (stubProber) Normalize(_ context.Context, _, _ string) (domain.AudioProbe, error) {
	return domain.AudioProbe{SampleRate: 24000, Channels: 1, DurationMS: 1000}, nil
}
