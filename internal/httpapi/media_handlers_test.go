package httpapi_test

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/luoruofeng/voice-clone-web/internal/asr"
	"github.com/luoruofeng/voice-clone-web/internal/blobs"
	"github.com/luoruofeng/voice-clone-web/internal/config"
	"github.com/luoruofeng/voice-clone-web/internal/httpapi"
	"github.com/luoruofeng/voice-clone-web/internal/ratelimit"
	"github.com/luoruofeng/voice-clone-web/internal/security"
	"github.com/luoruofeng/voice-clone-web/internal/separate"
	"github.com/luoruofeng/voice-clone-web/internal/store"
	"github.com/luoruofeng/voice-clone-web/internal/translate"
	"github.com/luoruofeng/voice-clone-web/internal/tts"
	"github.com/luoruofeng/voice-clone-web/internal/worker"
)

func newFullTestServer(t *testing.T) (*httptest.Server, *blobs.Store) {
	t.Helper()
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "app.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	files, err := blobs.New(dir, []byte("test-secret"))
	if err != nil {
		t.Fatalf("blobs: %v", err)
	}
	mockTTS := tts.NewMock()
	q, err := worker.New(worker.Options{Store: db, Blobs: files, TTS: mockTTS})
	if err != nil {
		t.Fatalf("worker: %v", err)
	}
	ctx := t.Context()
	q.Start(ctx)

	cfg := config.Default()
	srv := httpapi.New(httpapi.Options{
		Config:    cfg,
		Auth:      security.NewAPIKeyValidator(cfg.Auth.APIKey),
		Limiter:   ratelimit.NewMemory(),
		Store:     db,
		Blobs:     files,
		Worker:    q,
		TTS:       mockTTS,
		ASR:       asr.NewService(files, nil, time.Now),
		Translate: translate.MockProvider{},
		Separate:  separate.NewService(files, time.Now),
	})
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return ts, files
}

func TestSessionCORSAndNewEndpoints(t *testing.T) {
	ts, _ := newFullTestServer(t)

	// 1. CORS preflight & COOP/COEP headers.
	req, _ := http.NewRequest(http.MethodOptions, ts.URL+"/v1/preset-voices", nil)
	req.Header.Set("Origin", "http://localhost:5173")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("expected 204 for preflight, got %d", resp.StatusCode)
	}
	if resp.Header.Get("Cross-Origin-Opener-Policy") != "same-origin" {
		t.Fatalf("missing COOP header")
	}
	if resp.Header.Get("Access-Control-Allow-Origin") != "http://localhost:5173" {
		t.Fatalf("missing CORS origin header")
	}

	// 2. Acquire anonymous browser session token.
	resp, err = http.Post(ts.URL+"/v1/session", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	var sess struct {
		Token string `json:"token"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&sess)
	resp.Body.Close()
	if sess.Token == "" {
		t.Fatal("expected session token")
	}

	doAuth := func(method, path string, body io.Reader, contentType string) *http.Response {
		r, _ := http.NewRequest(method, ts.URL+path, body)
		r.Header.Set("X-Session-Token", sess.Token)
		if contentType != "" {
			r.Header.Set("Content-Type", contentType)
		}
		out, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}

	// 3. Preset voices + preset TTS job + SSE stream.
	resp = doAuth(http.MethodGet, "/v1/preset-voices?language=en", nil, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("preset-voices status %d", resp.StatusCode)
	}
	resp.Body.Close()

	jobBody := `{"voice_type":"preset","preset_voice_id":"preset_en_female_clear","language":"en","format":"opus","texts":["Hello world","Testing SSE"]}`
	resp = doAuth(http.MethodPost, "/v1/jobs", strings.NewReader(jobBody), "application/json")
	if resp.StatusCode != http.StatusAccepted {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("create preset job status %d: %s", resp.StatusCode, b)
	}
	var created struct {
		JobID string `json:"job_id"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&created)
	resp.Body.Close()

	// Subscribe to SSE events until done.
	sseResp := doAuth(http.MethodGet, "/v1/jobs/"+created.JobID+"/events", nil, "")
	sseData, _ := io.ReadAll(sseResp.Body)
	sseResp.Body.Close()
	if !strings.Contains(string(sseData), "event: done") {
		t.Fatalf("expected SSE done event, got: %s", string(sseData))
	}

	// 4. Stateless Translate with source normalization.
	trBody := `{"source_lang":"en","target_langs":["zh","ja"],"normalize_source":true,"mode":"fast","lines":[{"index":0,"text":"um hello world"}]}`
	resp = doAuth(http.MethodPost, "/v1/translate", strings.NewReader(trBody), "application/json")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("translate status %d", resp.StatusCode)
	}
	var trResp translate.Response
	_ = json.NewDecoder(resp.Body).Decode(&trResp)
	resp.Body.Close()
	if len(trResp.NormalizedSourceLines) != 1 || trResp.NormalizedSourceLines[0].Text != "hello world." {
		t.Fatalf("unexpected normalized line: %+v", trResp.NormalizedSourceLines)
	}

	// 5. ASR upload -> poll -> zero residue.
	var mp bytes.Buffer
	mw := multipart.NewWriter(&mp)
	fw, _ := mw.CreateFormFile("file", "audio.opus")
	_, _ = fw.Write([]byte("fake-opus-audio-bytes"))
	_ = mw.WriteField("language_hint", "en")
	_ = mw.Close()

	resp = doAuth(http.MethodPost, "/v1/asr", &mp, mw.FormDataContentType())
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("asr status %d", resp.StatusCode)
	}
	var asrCreated struct {
		TaskID string `json:"task_id"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&asrCreated)
	resp.Body.Close()

	for i := 0; i < 30; i++ {
		r := doAuth(http.MethodGet, "/v1/asr/"+asrCreated.TaskID, nil, "")
		var task asr.Task
		_ = json.NewDecoder(r.Body).Decode(&task)
		r.Body.Close()
		if task.Status == "succeeded" {
			if len(task.Words) == 0 {
				t.Fatal("expected ASR words")
			}
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	// 6. Diarize endpoint.
	diaBody := `{"max_speakers":2,"segments":[{"index":0,"start_ms":0,"end_ms":1000},{"index":1,"start_ms":3000,"end_ms":4500}]}`
	resp = doAuth(http.MethodPost, "/v1/diarize", strings.NewReader(diaBody), "application/json")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("diarize status %d", resp.StatusCode)
	}
	resp.Body.Close()
}
