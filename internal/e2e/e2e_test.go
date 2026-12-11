package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/luoruofeng/voice-clone-web/internal/blobs"
	"github.com/luoruofeng/voice-clone-web/internal/cleaner"
	"github.com/luoruofeng/voice-clone-web/internal/config"
	"github.com/luoruofeng/voice-clone-web/internal/domain"
	"github.com/luoruofeng/voice-clone-web/internal/httpapi"
	"github.com/luoruofeng/voice-clone-web/internal/ratelimit"
	"github.com/luoruofeng/voice-clone-web/internal/security"
	"github.com/luoruofeng/voice-clone-web/internal/store"
	"github.com/luoruofeng/voice-clone-web/internal/tts"
	"github.com/luoruofeng/voice-clone-web/internal/worker"
)

const apiKey = "e2e-test-key"

type testEnv struct {
	server *httptest.Server
	cancel context.CancelFunc
	worker *worker.Worker
	files  *blobs.Store
	store  *store.SQLite
	engine *tts.Mock
}

func newEnv(t *testing.T) *testEnv {
	t.Helper()
	return newEnvWith(t, 32, true)
}

// newEnvWith builds the full stack. A small queue and a stopped worker are used
// to exercise admission without racing the consumer.
func newEnvWith(t *testing.T, queueSize int, startWorker bool) *testEnv {
	t.Helper()
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "app.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	files, err := blobs.New(dir, []byte(apiKey))
	if err != nil {
		t.Fatalf("open blobs: %v", err)
	}
	engine := tts.NewMock()
	w, err := worker.New(worker.Options{
		Store: db, Blobs: files, TTS: engine,
		Concurrency: 1, QueueSize: queueSize, ItemTimeout: 5 * time.Second,
		SampleRate: 24000, Format: "wav",
	})
	if err != nil {
		t.Fatalf("build worker: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	if startWorker {
		w.Start(ctx)
	}

	cfg := config.Default()
	cfg.Auth.APIKey = apiKey
	server := httpapi.New(httpapi.Options{
		Config: cfg, Auth: security.NewAPIKeyValidator(apiKey),
		Limiter: ratelimit.NewMemory(),
		Store:   db, Blobs: files, Worker: w, Prober: fakeProber{},
	})
	ts := httptest.NewServer(server.Handler())
	t.Cleanup(func() {
		ts.Close()
		cancel()
		w.Wait()
		_ = db.Close()
	})
	return &testEnv{server: ts, cancel: cancel, worker: w, files: files, store: db, engine: engine}
}

// fakeProber reports a clean 8 second mono 24 kHz WAV so the upload path can be
// exercised without ffmpeg installed.
type fakeProber struct {
	codec string
}

func (p fakeProber) ProbeFile(_ context.Context, path string) (domain.AudioProbe, error) {
	codec := p.codec
	if codec == "" {
		codec = "pcm_s16le"
	}
	info, err := os.Stat(path)
	if err != nil {
		return domain.AudioProbe{}, err
	}
	return domain.AudioProbe{
		Codec: codec, Container: "wav", SampleRate: 24000, Channels: 1,
		DurationMS: 8000, SizeBytes: info.Size(),
	}, nil
}

// Normalize copies the sample instead of transcoding: the e2e suite must run
// without ffmpeg installed.
func (p fakeProber) Normalize(_ context.Context, src, dst string) (domain.AudioProbe, error) {
	data, err := os.ReadFile(src)
	if err != nil {
		return domain.AudioProbe{}, err
	}
	if err := os.WriteFile(dst, data, 0o600); err != nil {
		return domain.AudioProbe{}, err
	}
	return domain.AudioProbe{
		Codec: "pcm_s16le", Container: "wav", SampleRate: 24000, Channels: 1,
		DurationMS: 8000, SizeBytes: int64(len(data)),
	}, nil
}

func (e *testEnv) upload(t *testing.T, name string) map[string]any {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("file", "sample.wav")
	if err != nil {
		t.Fatalf("multipart: %v", err)
	}
	if _, err := part.Write([]byte("RIFF....WAVEfmt fake audio payload")); err != nil {
		t.Fatalf("write file part: %v", err)
	}
	if err := writer.WriteField("name", name); err != nil {
		t.Fatalf("write name field: %v", err)
	}
	writer.Close()

	req, err := http.NewRequest(http.MethodPost, e.server.URL+"/v1/voices", &body)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("X-Api-Key", apiKey)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	resp, err := e.server.Client().Do(req)
	if err != nil {
		t.Fatalf("upload: %v", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("upload status %d: %s", resp.StatusCode, raw)
	}
	out := map[string]any{}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode upload: %v", err)
	}
	return out
}

func TestCloneAndSynthesize(t *testing.T) {
	env := newEnv(t)
	voice := env.upload(t, "我的声音")
	voiceID, _ := voice["voice_id"].(string)
	if voiceID == "" {
		t.Fatalf("missing voice_id: %v", voice)
	}

	texts := []string{"第一段话。", "第二段话。", "第三段话。"}
	job := env.submit(t, map[string]any{"voice_id": voiceID, "texts": texts})
	jobID, _ := job["job_id"].(string)
	if jobID == "" {
		t.Fatalf("missing job_id: %v", job)
	}
	if total, _ := job["total"].(float64); int(total) != len(texts) {
		t.Fatalf("total = %v, want %d", job["total"], len(texts))
	}

	got := env.waitJob(t, jobID, time.Second)
	if got.Status != string(domain.JobSucceeded) {
		t.Fatalf("job status = %s, want succeeded", got.Status)
	}
	if len(got.Items) != len(texts) {
		t.Fatalf("items = %d, want %d", len(got.Items), len(texts))
	}
	for i, item := range got.Items {
		if item.Index != i {
			t.Errorf("item %d has index %d", i, item.Index)
		}
		if item.Status != string(domain.ItemSucceeded) {
			t.Errorf("item %d status = %s: %s", i, item.Status, item.ErrorMessage)
		}
		if item.AudioURL == "" {
			t.Fatalf("item %d has no audio_url", i)
		}
		audio := env.download(t, item.AudioURL)
		if len(audio) < 44 || string(audio[0:4]) != "RIFF" {
			t.Fatalf("item %d is not a wav (len=%d)", i, len(audio))
		}
	}
}

// TestFirstItemIsDownloadableBeforeJobFinishes proves the streaming promise: a
// slow model must not delay item 0 until the whole job is rendered.
func TestFirstItemIsDownloadableBeforeJobFinishes(t *testing.T) {
	env := newEnv(t)
	env.engine.SetLatency(150 * time.Millisecond)
	voice := env.upload(t, "")
	voiceID, _ := voice["voice_id"].(string)
	job := env.submit(t, map[string]any{
		"voice_id": voiceID,
		"texts":    []string{"第一段话。", "第二段话。", "第三段话。"},
	})
	jobID, _ := job["job_id"].(string)

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		view := env.getJob(t, jobID)
		if view.Items[0].Status == string(domain.ItemSucceeded) && view.Items[0].AudioURL != "" {
			if view.Items[1].Status == string(domain.ItemSucceeded) &&
				view.Items[2].Status == string(domain.ItemSucceeded) {
				t.Fatalf("all three items finished before item 0 could be observed")
			}
			audio := env.download(t, view.Items[0].AudioURL)
			if len(audio) < 44 || string(audio[0:4]) != "RIFF" {
				t.Fatalf("first item is not a wav (len=%d)", len(audio))
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("item 0 never became downloadable while the job was running")
}

func TestAuthIsRequired(t *testing.T) {
	env := newEnv(t)
	resp, err := env.server.Client().Get(env.server.URL + "/v1/voices")
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", resp.StatusCode)
	}
}

func TestRejectsInvalidSubmission(t *testing.T) {
	env := newEnv(t)
	voice := env.upload(t, "")
	voiceID, _ := voice["voice_id"].(string)

	cases := []struct {
		name string
		body map[string]any
		want int
	}{
		{"empty texts", map[string]any{"voice_id": voiceID, "texts": []string{}}, http.StatusBadRequest},
		{"too many texts", map[string]any{"voice_id": voiceID, "texts": repeat("a", 21)}, http.StatusBadRequest},
		{"text too long", map[string]any{"voice_id": voiceID, "texts": []string{strings.Repeat("a", 501)}}, http.StatusBadRequest},
		{"unknown voice", map[string]any{"voice_id": "v_missing", "texts": []string{"hi"}}, http.StatusNotFound},
		{"bad format", map[string]any{"voice_id": voiceID, "texts": []string{"hi"}, "format": "mp3"}, http.StatusBadRequest},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := env.submitStatus(t, tc.body); got != tc.want {
				t.Fatalf("status = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestAudioExpiresAfterPurge(t *testing.T) {
	env := newEnv(t)
	voice := env.upload(t, "")
	voiceID, _ := voice["voice_id"].(string)
	job := env.submit(t, map[string]any{"voice_id": voiceID, "texts": []string{"短句。"}})
	jobID, _ := job["job_id"].(string)
	got := env.waitJob(t, jobID, time.Second)
	url := got.Items[0].AudioURL
	env.download(t, url)

	// Pretend the download happened an hour ago, then sweep with no grace.
	if _, err := env.store.MarkDownloaded(context.Background(), jobID, 0, time.Now().Add(-time.Hour)); err != nil {
		t.Fatalf("mark downloaded: %v", err)
	}
	if _, err := env.cleanerAt(t, time.Now(), 0, time.Hour).Sweep(context.Background()); err != nil {
		t.Fatalf("sweep: %v", err)
	}

	resp, err := env.server.Client().Do(env.authedRequest(t, http.MethodGet, url))
	if err != nil {
		t.Fatalf("download after purge: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusGone {
		t.Fatalf("status = %d, want 410", resp.StatusCode)
	}
}

// TestDownloadedOutputIsDeletedAfterGrace covers the retention promise end to
// end: the file survives the grace period after a download, then the cleaner
// removes it and the same link answers 410.
func TestDownloadedOutputIsDeletedAfterGrace(t *testing.T) {
	env := newEnv(t)
	voice := env.upload(t, "")
	voiceID, _ := voice["voice_id"].(string)
	job := env.submit(t, map[string]any{"voice_id": voiceID, "texts": []string{"只有一句。"}})
	jobID, _ := job["job_id"].(string)
	got := env.waitJob(t, jobID, time.Second)
	url := got.Items[0].AudioURL

	path, err := env.files.OutputPath(jobID, 0)
	if err != nil {
		t.Fatalf("output path: %v", err)
	}
	env.download(t, url)
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("output gone right after download: %v", err)
	}

	// Inside the grace window nothing is removed, so a retried download works.
	res, err := env.cleanerAt(t, time.Now().Add(30*time.Second), time.Minute, time.Hour).Sweep(context.Background())
	if err != nil {
		t.Fatalf("sweep inside grace: %v", err)
	}
	if res.Outputs != 0 {
		t.Fatalf("swept %d outputs inside grace, want 0", res.Outputs)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("output removed inside grace: %v", err)
	}

	// Past the grace window the bytes are gone and the row is expired.
	res, err = env.cleanerAt(t, time.Now().Add(2*time.Minute), time.Minute, time.Hour).Sweep(context.Background())
	if err != nil {
		t.Fatalf("sweep after grace: %v", err)
	}
	if res.Outputs != 1 {
		t.Fatalf("swept %d outputs after grace, want 1", res.Outputs)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("output still on disk after grace: %v", err)
	}

	resp, err := env.server.Client().Do(env.authedRequest(t, http.MethodGet, url))
	if err != nil {
		t.Fatalf("download after grace: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusGone {
		t.Fatalf("status = %d, want 410", resp.StatusCode)
	}
}

func TestDeletedVoiceCannotSynthesize(t *testing.T) {
	env := newEnv(t)
	voice := env.upload(t, "")
	voiceID, _ := voice["voice_id"].(string)

	req := env.authedRequest(t, http.MethodDelete, "/v1/voices/"+voiceID)
	resp, err := env.server.Client().Do(req)
	if err != nil {
		t.Fatalf("delete voice: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete status = %d, want 204", resp.StatusCode)
	}

	if got := env.submitStatus(t, map[string]any{"voice_id": voiceID, "texts": []string{"hi"}}); got != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", got)
	}
}

// TestConcurrentSubmissionsRenderEachItemOnce submits 20 jobs at the same time.
// Every text must be rendered exactly once even though the queue is shared and
// admission happens concurrently.
func TestConcurrentSubmissionsRenderEachItemOnce(t *testing.T) {
	env := newEnv(t)
	voice := env.upload(t, "")
	voiceID, _ := voice["voice_id"].(string)

	const jobCount, perJob = 20, 3
	type result struct {
		jobID string
		err   error
	}
	results := make([]result, jobCount)
	var wg sync.WaitGroup
	for j := 0; j < jobCount; j++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			body := map[string]any{"voice_id": voiceID}
			texts := make([]string, 0, perJob)
			for i := 0; i < perJob; i++ {
				texts = append(texts, fmt.Sprintf("并发任务 %02d 第 %d 段。", index, i))
			}
			body["texts"] = texts
			jobID, err := env.submitRaw(body)
			results[index] = result{jobID: jobID, err: err}
		}(j)
	}
	wg.Wait()

	ids := make([]string, 0, jobCount)
	for _, r := range results {
		if r.err != nil {
			t.Fatalf("submit: %v", r.err)
		}
		ids = append(ids, r.jobID)
	}
	for _, id := range ids {
		got := env.waitJob(t, id, time.Second)
		if got.Status != string(domain.JobSucceeded) {
			t.Fatalf("job %s = %s, want succeeded", id, got.Status)
		}
		if len(got.Items) != perJob {
			t.Fatalf("job %s has %d items, want %d", id, len(got.Items), perJob)
		}
		for i, item := range got.Items {
			if item.Index != i || item.Status != string(domain.ItemSucceeded) {
				t.Fatalf("job %s item %d = index %d status %s", id, i, item.Index, item.Status)
			}
		}
	}
	if calls := env.engine.Calls(); calls != jobCount*perJob {
		t.Fatalf("synthesis calls = %d, want %d (each text once)", calls, jobCount*perJob)
	}
}

// TestQueueFullReturns503 fills the single queue slot and checks that the next
// submission is rejected with a retry hint instead of growing the queue, and
// that the rejected job does not linger as queued.
func TestQueueFullReturns503(t *testing.T) {
	env := newEnvWith(t, 1, false)
	voice := env.upload(t, "")
	voiceID, _ := voice["voice_id"].(string)

	env.submit(t, map[string]any{"voice_id": voiceID, "texts": []string{"第一句。"}})

	body, _ := json.Marshal(map[string]any{"voice_id": voiceID, "texts": []string{"第二句。"}})
	req, err := http.NewRequest(http.MethodPost, env.server.URL+"/v1/jobs", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("X-Api-Key", apiKey)
	req.Header.Set("Content-Type", "application/json")
	resp, err := env.server.Client().Do(req)
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503: %s", resp.StatusCode, raw)
	}
	if got := resp.Header.Get("Retry-After"); got != "5" {
		t.Fatalf("Retry-After = %q, want 5", got)
	}
	if !strings.Contains(string(raw), "QUEUE_FULL") {
		t.Fatalf("body = %s, want QUEUE_FULL", raw)
	}
	queued, err := env.store.QueuedJobs(context.Background())
	if err != nil {
		t.Fatalf("queued jobs: %v", err)
	}
	if len(queued) != 1 {
		t.Fatalf("queued = %v, want only the first job", queued)
	}
}

// cleanerAt builds the production cleaner with a pinned clock, so grace and TTL
// expiry can be exercised without sleeping.
func (e *testEnv) cleanerAt(t *testing.T, now time.Time, grace, outputTTL time.Duration) *cleaner.Cleaner {
	t.Helper()
	c, err := cleaner.New(cleaner.Options{
		Store: e.store, Files: e.files,
		Grace: grace, OutputTTL: outputTTL, JobTTL: time.Hour,
		Now: func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("build cleaner: %v", err)
	}
	return c
}

func (e *testEnv) authedRequest(t *testing.T, method, path string) *http.Request {
	t.Helper()
	if strings.HasPrefix(path, "/") {
		path = e.server.URL + path
	}
	req, err := http.NewRequest(method, path, nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("X-Api-Key", apiKey)
	return req
}

func (e *testEnv) submit(t *testing.T, body map[string]any) map[string]any {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	req, err := http.NewRequest(http.MethodPost, e.server.URL+"/v1/jobs", bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("X-Api-Key", apiKey)
	req.Header.Set("Content-Type", "application/json")
	resp, err := e.server.Client().Do(req)
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("submit status %d: %s", resp.StatusCode, out)
	}
	decoded := map[string]any{}
	if err := json.Unmarshal(out, &decoded); err != nil {
		t.Fatalf("decode submit: %v", err)
	}
	return decoded
}

func (e *testEnv) submitStatus(t *testing.T, body map[string]any) int {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	req, err := http.NewRequest(http.MethodPost, e.server.URL+"/v1/jobs", bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("X-Api-Key", apiKey)
	req.Header.Set("Content-Type", "application/json")
	resp, err := e.server.Client().Do(req)
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	defer resp.Body.Close()
	return resp.StatusCode
}

// submitRaw posts a job and returns its id. It never calls t.Fatalf so it can
// run inside a goroutine.
func (e *testEnv) submitRaw(body map[string]any) (string, error) {
	raw, err := json.Marshal(body)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequest(http.MethodPost, e.server.URL+"/v1/jobs", bytes.NewReader(raw))
	if err != nil {
		return "", err
	}
	req.Header.Set("X-Api-Key", apiKey)
	req.Header.Set("Content-Type", "application/json")
	resp, err := e.server.Client().Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	payload, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusAccepted {
		return "", fmt.Errorf("status %d: %s", resp.StatusCode, payload)
	}
	var out struct {
		JobID string `json:"job_id"`
	}
	if err := json.Unmarshal(payload, &out); err != nil {
		return "", err
	}
	return out.JobID, nil
}

type jobView struct {
	JobID  string `json:"job_id"`
	Status string `json:"status"`
	Total  int    `json:"total"`
	Done   int    `json:"done"`
	Items  []struct {
		Index        int    `json:"index"`
		Status       string `json:"status"`
		AudioURL     string `json:"audio_url"`
		ErrorCode    string `json:"error_code"`
		ErrorMessage string `json:"error_message"`
	} `json:"items"`
}

func (e *testEnv) waitJob(t *testing.T, jobID string, timeout time.Duration) jobView {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		view := e.getJob(t, jobID)
		switch view.Status {
		case "succeeded", "partial", "failed", "expired":
			return view
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("job %s did not finish within %s", jobID, timeout)
	return jobView{}
}

// getJob performs a single poll, so a test can observe intermediate states.
func (e *testEnv) getJob(t *testing.T, jobID string) jobView {
	t.Helper()
	req := e.authedRequest(t, http.MethodGet, "/v1/jobs/"+jobID)
	resp, err := e.server.Client().Do(req)
	if err != nil {
		t.Fatalf("poll: %v", err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("poll status %d: %s", resp.StatusCode, raw)
	}
	var view jobView
	if err := json.Unmarshal(raw, &view); err != nil {
		t.Fatalf("decode job: %v", err)
	}
	return view
}

func (e *testEnv) download(t *testing.T, path string) []byte {
	t.Helper()
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	req := e.authedRequest(t, http.MethodGet, path)
	resp, err := e.server.Client().Do(req)
	if err != nil {
		t.Fatalf("download: %v", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("download status %d: %s", resp.StatusCode, raw)
	}
	return raw
}

func repeat(value string, n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = value
	}
	return out
}
