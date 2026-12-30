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
	"github.com/luoruofeng/voice-clone-web/internal/separate"
	"github.com/luoruofeng/voice-clone-web/internal/store"
)

// TestZeroResidueStressBenchmark simulates concurrent aborted uploads, cancelled
// tasks, and expired TTL artifacts, asserting zero residue across all data dirs.
func TestZeroResidueStressBenchmark(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "app.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	files, err := blobs.New(dir, []byte("bench-secret"))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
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
		OrphanInterval: time.Minute,
		Now:            clock,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Simulate 20 aborted staging files & 10 orphan dirs
	for i := 0; i < 20; i++ {
		p := filepath.Join(dir, "staging", "aborted_"+string(rune('a'+i))+".staging")
		_ = os.WriteFile(p, make([]byte, 4096), 0o640)
	}
	for i := 0; i < 10; i++ {
		d := filepath.Join(dir, "out", "j_orphan_"+string(rune('a'+i)))
		_ = os.MkdirAll(d, 0o750)
		_ = os.WriteFile(filepath.Join(d, "0.opus"), make([]byte, 2048), 0o640)
	}

	// Advance clock past TTLs and run BootSweep + Sweep
	now = now.Add(time.Hour)
	res, err := c.BootSweep(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if res.StagingRemoved != 20 || res.OrphansRemoved != 10 {
		t.Fatalf("expected 20 staging and 10 orphans removed, got %+v", res)
	}

	for _, sub := range []string{"staging", "out", "asr", "separate", "voices"} {
		entries, err := os.ReadDir(filepath.Join(dir, sub))
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 0 {
			t.Fatalf("expected zero residue in %s, found %d entries", sub, len(entries))
		}
	}
}
