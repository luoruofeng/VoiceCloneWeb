package tts

import (
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestWorkerContractAgainstRunningWorker is a manual integration check: it only
// runs when VC_TEST_WORKER_ADDR points at a live Python worker.
func TestWorkerContractAgainstRunningWorker(t *testing.T) {
	addr := os.Getenv("VC_TEST_WORKER_ADDR")
	if addr == "" {
		t.Skip("VC_TEST_WORKER_ADDR not set")
	}
	dir := t.TempDir()
	ref := filepath.Join(dir, "reference.wav")
	writeTestWAV(t, ref)
	out := filepath.Join(dir, "out", "0.wav")
	if err := os.MkdirAll(filepath.Dir(out), 0o750); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	client, err := NewGRPC(GRPCOptions{Addr: addr, ModelVersion: "Qwen3-TTS-12Hz-0.6B-Base",
		RequestTimeout: 30 * time.Second})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer client.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := client.Health(ctx); err != nil {
		t.Fatalf("health: %v", err)
	}

	started := time.Now()
	res, err := client.Synthesize(ctx, Request{
		VoiceID: "v_test", ReferencePath: ref, Transcript: "参考音频。",
		Text: "第一段话。", Language: "zh", Format: "wav", SampleRate: 24000,
		OutputPath: out, MaxOutputSeconds: 30,
	})
	if err != nil {
		t.Fatalf("synthesize: %v", err)
	}
	info, err := os.Stat(out)
	if err != nil {
		t.Fatalf("output missing: %v", err)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatalf("read output: %v", err)
	}
	if len(data) < 44 || string(data[0:4]) != "RIFF" {
		t.Fatalf("output is not a wav: %d bytes", len(data))
	}
	rate := binary.LittleEndian.Uint32(data[24:28])
	t.Logf("worker ok: %d bytes, rate=%d, duration_ms=%d, elapsed=%s",
		info.Size(), rate, res.DurationMS, time.Since(started))
}

func writeTestWAV(t *testing.T, path string) {
	t.Helper()
	const rate, seconds = 24000, 4
	samples := rate * seconds
	data := make([]byte, 44+samples*2)
	copy(data[0:4], "RIFF")
	binary.LittleEndian.PutUint32(data[4:8], uint32(36+samples*2))
	copy(data[8:12], "WAVEfmt ")
	binary.LittleEndian.PutUint32(data[16:20], 16)
	binary.LittleEndian.PutUint16(data[20:22], 1)
	binary.LittleEndian.PutUint16(data[22:24], 1)
	binary.LittleEndian.PutUint32(data[24:28], rate)
	binary.LittleEndian.PutUint32(data[28:32], rate*2)
	binary.LittleEndian.PutUint16(data[32:34], 2)
	binary.LittleEndian.PutUint16(data[34:36], 16)
	copy(data[36:40], "data")
	binary.LittleEndian.PutUint32(data[40:44], uint32(samples*2))
	for i := 0; i < samples; i++ {
		v := int16(3000 * (i%97 - 48))
		binary.LittleEndian.PutUint16(data[44+i*2:], uint16(v))
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("write wav: %v", err)
	}
}
