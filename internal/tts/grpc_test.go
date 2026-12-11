package tts

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	inferencev1 "github.com/luoruofeng/voice-clone-web/gen/inference/v1"
)

// fakeWorker records the request and writes the output where the control plane
// asked for it, exactly like the Python worker.
type fakeWorker struct {
	inferencev1.UnimplementedInferenceServer
	got   *inferencev1.SynthesizeRequest
	reply inferencev1.SynthesizeResponse
	err   error
}

func (f *fakeWorker) Synthesize(_ context.Context, req *inferencev1.SynthesizeRequest) (*inferencev1.SynthesizeResponse, error) {
	f.got = req
	if f.err != nil {
		return nil, f.err
	}
	if err := os.WriteFile(req.OutputPath, []byte("RIFF0000WAVEfmt "), 0o600); err != nil {
		return nil, err
	}
	resp := &inferencev1.SynthesizeResponse{
		OutputPath: req.OutputPath,
		DurationMs: f.reply.DurationMs,
		SampleRate: f.reply.SampleRate,
		Format:     f.reply.Format,
	}
	return resp, nil
}

func (f *fakeWorker) Health(context.Context, *inferencev1.HealthRequest) (*inferencev1.HealthResponse, error) {
	return &inferencev1.HealthResponse{Ready: true, ModelVersion: "Qwen3-TTS-12Hz-0.6B-Base"}, nil
}

func newTestClient(t *testing.T, worker *fakeWorker) *GRPC {
	t.Helper()
	lis := bufconn.Listen(1 << 20)
	server := grpc.NewServer()
	inferencev1.RegisterInferenceServer(server, worker)
	go func() { _ = server.Serve(lis) }()
	t.Cleanup(server.Stop)

	conn, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			return lis.DialContext(ctx)
		}),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return &GRPC{
		client: inferencev1.NewInferenceClient(conn), conn: conn,
		modelVersion: "Qwen3-TTS-12Hz-0.6B-Base", timeout: 5 * time.Second,
		threshold: 3, cooldown: time.Minute,
	}
}

func TestSynthesizePassesPathsAndMetadata(t *testing.T) {
	worker := &fakeWorker{reply: inferencev1.SynthesizeResponse{DurationMs: 1500, SampleRate: 24000, Format: "wav"}}
	client := newTestClient(t, worker)
	out := filepath.Join(t.TempDir(), "0.wav")

	result, err := client.Synthesize(context.Background(), Request{
		VoiceID: "v_1", ReferencePath: "/data/voices/v_1/reference.wav",
		ReferenceSHA256: "abc", Transcript: "参考文本", Text: "你好。",
		Format: "wav", SampleRate: 24000, OutputPath: out, MaxOutputSeconds: 30,
	})
	if err != nil {
		t.Fatalf("synthesize: %v", err)
	}
	if result.DurationMS != 1500 || result.SampleRate != 24000 {
		t.Fatalf("result = %+v", result)
	}
	got := worker.got
	if got.VoiceId != "v_1" || got.Reference.Path != "/data/voices/v_1/reference.wav" ||
		got.Reference.Sha256 != "abc" || got.Transcript != "参考文本" ||
		got.Text != "你好。" || got.OutputPath != out || got.MaxOutputSeconds != 30 {
		t.Fatalf("request = %+v", got)
	}
	if _, err := os.Stat(out); err != nil {
		t.Fatalf("worker did not write the output: %v", err)
	}
}

func TestHealthChecksModelVersion(t *testing.T) {
	client := newTestClient(t, &fakeWorker{})
	if err := client.Health(context.Background()); err != nil {
		t.Fatalf("health: %v", err)
	}
	client.modelVersion = "some-other-checkpoint"
	if err := client.Health(context.Background()); err == nil {
		t.Fatal("health must reject a different checkpoint")
	}
}

func TestInvalidOutputIsReportedAsSuch(t *testing.T) {
	worker := &fakeWorker{err: status.Error(codes.FailedPrecondition, "invalid output: silent")}
	client := newTestClient(t, worker)
	_, err := client.Synthesize(context.Background(), Request{
		Text: "你好。", OutputPath: filepath.Join(t.TempDir(), "0.wav"),
	})
	if !errors.Is(err, ErrOutputInvalid) {
		t.Fatalf("err = %v, want ErrOutputInvalid", err)
	}
}

func TestBreakerOpensAfterConsecutiveFailures(t *testing.T) {
	client := &GRPC{threshold: 3, cooldown: time.Minute}
	for i := 0; i < 2; i++ {
		client.failure()
	}
	if err := client.allow(); err != nil {
		t.Fatalf("breaker opened too early: %v", err)
	}
	client.failure()
	if err := client.allow(); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("allow = %v, want ErrUnavailable", err)
	}
}

func TestSuccessResetsTheFailureCount(t *testing.T) {
	client := &GRPC{threshold: 3, cooldown: time.Minute}
	client.failure()
	client.failure()
	client.success()
	client.failure()
	client.failure()
	if err := client.allow(); err != nil {
		t.Fatalf("breaker opened although a success reset the counter: %v", err)
	}
}
