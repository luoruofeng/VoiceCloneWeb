package cleaner_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/luoruofeng/voice-clone-web/internal/asr"
	"github.com/luoruofeng/voice-clone-web/internal/blobs"
	"github.com/luoruofeng/voice-clone-web/internal/cleaner"
	"github.com/luoruofeng/voice-clone-web/internal/domain"
	"github.com/luoruofeng/voice-clone-web/internal/separate"
	"github.com/luoruofeng/voice-clone-web/internal/store"
)

func TestThreeLayerZeroResidueCleanup(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "app.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()

	files, err := blobs.New(dir, []byte("test-secret-key"))
	if err != nil {
		t.Fatalf("blobs: %v", err)
	}

	now := time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	asrSvc := asr.NewService(files, nil, clock)
	sepSvc := separate.NewService(files, clock)

	c, err := cleaner.New(cleaner.Options{
		Store:          db,
		Files:          files,
		ASR:            asrSvc,
		Separate:       sepSvc,
		Grace:          5 * time.Minute,
		OutputTTL:      30 * time.Minute,
		JobTTL:         24 * time.Hour,
		VoiceTTL:       24 * time.Hour,
		StagingTTL:     10 * time.Minute,
		TaskTTL:        30 * time.Minute,
		OrphanGrace:    15 * time.Minute,
		Interval:       time.Minute,
		OrphanInterval: time.Minute,
		Now:            clock,
	})
	if err != nil {
		t.Fatalf("new cleaner: %v", err)
	}

	// 1. Create crash leftover staging file + orphan voice dir + orphan job dir -> BootSweep clears all.
	stagingFile := filepath.Join(dir, "staging", "aborted_upload.staging")
	if err := os.WriteFile(stagingFile, []byte("partial"), 0o640); err != nil {
		t.Fatal(err)
	}
	orphanVoice := filepath.Join(dir, "voices", "v_orphan")
	if err := os.MkdirAll(orphanVoice, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(orphanVoice, "reference.wav"), []byte("wav"), 0o640); err != nil {
		t.Fatal(err)
	}
	orphanJob := filepath.Join(dir, "out", "j_orphan")
	if err := os.MkdirAll(orphanJob, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(orphanJob, "0.opus"), []byte("opus"), 0o640); err != nil {
		t.Fatal(err)
	}

	bootRes, err := c.BootSweep(ctx)
	if err != nil {
		t.Fatalf("boot sweep: %v", err)
	}
	if bootRes.StagingRemoved != 1 || bootRes.OrphansRemoved != 2 {
		t.Fatalf("unexpected boot sweep result: %+v", bootRes)
	}

	// 2. Create an active voice, job, output, and downloaded item; advance clock past grace & voice TTL.
	voicePath, _ := files.VoiceSamplePath("v_old", "wav")
	_ = os.MkdirAll(filepath.Dir(voicePath), 0o750)
	_ = os.WriteFile(voicePath, []byte("reference-wav-bytes"), 0o640)
	v := &domain.Voice{
		ID: "v_old", Name: "old", SamplePath: voicePath, SampleSHA256: "abc",
		DurationMS: 4000, SampleRate: 24000, CreatedAt: now, LastUsedAt: now,
	}
	if err := db.CreateVoice(ctx, v); err != nil {
		t.Fatalf("create voice: %v", err)
	}

	outPath, _ := files.PrepareOutputWithFormat("j_done", 0, "opus")
	_ = os.WriteFile(outPath, []byte("opus-data"), 0o640)
	job := &domain.Job{
		ID: "j_done", VoiceID: "v_old", Status: domain.JobQueued, Total: 1, CreatedAt: now,
		Items: []*domain.Item{{JobID: "j_done", Index: 0, Text: "hello", Status: domain.ItemQueued}},
	}
	if err := db.CreateJob(ctx, job); err != nil {
		t.Fatalf("create job: %v", err)
	}
	_, _ = db.ClaimItem(ctx, "j_done", 0)
	_, _ = db.FinishItem(ctx, "j_done", 0, outPath, 1000, nil)
	_, _ = db.SettleJob(ctx, "j_done", now)
	_, _ = db.MarkDownloaded(ctx, "j_done", 0, now)

	// Advance 6 minutes (> 5m grace): output must be purged while voice stays alive.
	now = now.Add(6 * time.Minute)
	res1, err := c.Sweep(ctx)
	if err != nil {
		t.Fatalf("sweep 1: %v", err)
	}
	if res1.Outputs != 1 || res1.Voices != 0 {
		t.Fatalf("expected 1 output purged and 0 voices, got %+v", res1)
	}
	if _, err := os.Stat(outPath); !os.IsNotExist(err) {
		t.Fatalf("expected output file removed")
	}

	// Advance 25 hours (> 24h VoiceTTL and JobTTL): voice and job dir must be purged.
	now = now.Add(25 * time.Hour)
	res2, err := c.Sweep(ctx)
	if err != nil {
		t.Fatalf("sweep 2: %v", err)
	}
	if res2.Voices != 1 || res2.Jobs != 1 {
		t.Fatalf("expected 1 voice and 1 job purged, got %+v", res2)
	}
	if _, err := os.Stat(filepath.Dir(voicePath)); !os.IsNotExist(err) {
		t.Fatalf("expected voice dir removed")
	}
}
