// Package cleaner implements a 3-layer zero-residue garbage collector:
//  1. Real-time disposal happens in handlers/services via defer.
//  2. Periodic sweeps expire staging files, ASR/separate tasks, outputs, unused
//     voices, finished job rows, SQLite pages, and on-disk orphan directories.
//  3. BootSweep clears crash leftovers on startup, and EmergencyReclaim frees
//     space proactively when free disk drops below the high-watermark threshold.
package cleaner

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/luoruofeng/voice-clone-web/internal/domain"
)

// Store is the subset of the metadata store the cleaner needs.
type Store interface {
	PurgeOutputs(ctx context.Context, now time.Time, grace, ttl time.Duration) ([]domain.OutputRef, error)
	PurgeJobs(ctx context.Context, cutoff time.Time) ([]string, error)
	PurgeVoices(ctx context.Context, cutoff time.Time) ([]string, error)
	ActiveVoiceIDs(ctx context.Context) (map[string]struct{}, error)
	ActiveJobIDs(ctx context.Context) (map[string]struct{}, error)
	Vacuum(ctx context.Context) error
}

// Files deletes blobs and scans directories for orphan/staging residue.
type Files interface {
	RemoveOutput(jobID string, index int) error
	RemoveJobDir(jobID string) error
	RemoveVoice(voiceID string) error
	ReapStaging(cutoff time.Time) (int, int64)
	ReapOrphans(subdir string, activeIDs map[string]struct{}, cutoff time.Time) (int, int64)
	FreeBytes() (uint64, error)
}

// TaskPurger is an optional in-memory task service (ASR / Separate) managed by the cleaner.
type TaskPurger interface {
	ActiveIDs() map[string]struct{}
}

// ASRPurger purges expired ASR tasks.
type ASRPurger interface {
	TaskPurger
	Purge(now time.Time, ttl time.Duration) int
}

// SeparatePurger purges expired audio separation tasks.
type SeparatePurger interface {
	TaskPurger
	Purge(now time.Time, grace, ttl time.Duration) int
}

// Options configures a Cleaner.
type Options struct {
	Store          Store
	Files          Files
	ASR            ASRPurger
	Separate       SeparatePurger
	Logger         *slog.Logger
	Grace          time.Duration // downloaded output survival grace (default 5m)
	OutputTTL      time.Duration // undownloaded output survival TTL (default 30m)
	JobTTL         time.Duration // finished job row survival TTL (default 24h)
	VoiceTTL       time.Duration // unused voice survival TTL (default 24h)
	StagingTTL     time.Duration // abandoned staging file TTL (default 10m)
	TaskTTL        time.Duration // ASR/separate task TTL (default 30m)
	OrphanGrace    time.Duration // min age before an unreferenced dir is reaped (default 15m)
	MinFreeDisk    int64         // high-watermark emergency trigger = 2 * MinFreeDisk
	Interval       time.Duration // sweep cadence (default 2m)
	OrphanInterval time.Duration // orphan scan cadence (default 15m)
	Now            func() time.Time
}

// Result reports what one pass removed.
type Result struct {
	StagingRemoved int
	Outputs        int
	Jobs           int
	Voices         int
	ASRRemoved     int
	SepRemoved     int
	OrphansRemoved int
	BytesReclaimed int64
	DiskFreeMB     uint64
}

// Cleaner sweeps expired state on a fixed interval.
type Cleaner struct {
	opts           Options
	lastOrphanScan time.Time
}

// New validates the options and returns a cleaner.
func New(opts Options) (*Cleaner, error) {
	if opts.Store == nil || opts.Files == nil {
		return nil, errors.New("cleaner: store and files are required")
	}
	if opts.Interval <= 0 {
		opts.Interval = 2 * time.Minute
	}
	if opts.OrphanInterval <= 0 {
		opts.OrphanInterval = 15 * time.Minute
	}
	if opts.StagingTTL <= 0 {
		opts.StagingTTL = 10 * time.Minute
	}
	if opts.VoiceTTL <= 0 {
		opts.VoiceTTL = 24 * time.Hour
	}
	if opts.TaskTTL <= 0 {
		opts.TaskTTL = 30 * time.Minute
	}
	if opts.OrphanGrace <= 0 {
		opts.OrphanGrace = 15 * time.Minute
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	return &Cleaner{opts: opts}, nil
}

// BootSweep runs once on startup before the HTTP server listens, immediately
// clearing any staging leftovers and unreferenced orphan directories left behind
// by a previous crash or SIGKILL.
func (c *Cleaner) BootSweep(ctx context.Context) (Result, error) {
	res := Result{}
	stRemoved, stBytes := c.opts.Files.ReapStaging(time.Time{})
	res.StagingRemoved = stRemoved
	res.BytesReclaimed += stBytes

	orphans, orphBytes, err := c.reapOrphans(ctx, time.Time{})
	if err != nil {
		return res, err
	}
	res.OrphansRemoved = orphans
	res.BytesReclaimed += orphBytes
	if free, err := c.opts.Files.FreeBytes(); err == nil {
		res.DiskFreeMB = free / (1024 * 1024)
	}
	c.lastOrphanScan = c.opts.Now().UTC()
	c.opts.Logger.Info("boot sweep completed",
		"staging_removed", res.StagingRemoved,
		"orphans_removed", res.OrphansRemoved,
		"bytes_reclaimed", res.BytesReclaimed,
		"disk_free_mb", res.DiskFreeMB,
	)
	return res, nil
}

// Run sweeps until ctx is cancelled.
func (c *Cleaner) Run(ctx context.Context) {
	ticker := time.NewTicker(c.opts.Interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			res, err := c.Sweep(ctx)
			if err != nil {
				c.opts.Logger.Error("cleanup failed", "error", err)
				continue
			}
			if res.StagingRemoved > 0 || res.Outputs > 0 || res.Jobs > 0 || res.Voices > 0 ||
				res.ASRRemoved > 0 || res.SepRemoved > 0 || res.OrphansRemoved > 0 {
				c.opts.Logger.Info("cleanup",
					"staging_removed", res.StagingRemoved,
					"outputs_removed", res.Outputs,
					"jobs_removed", res.Jobs,
					"voices_removed", res.Voices,
					"asr_removed", res.ASRRemoved,
					"separate_removed", res.SepRemoved,
					"orphans_removed", res.OrphansRemoved,
					"bytes_reclaimed", res.BytesReclaimed,
					"disk_free_mb", res.DiskFreeMB,
				)
			}
		}
	}
}

// Sweep performs one cleanup pass across all managed storage categories.
func (c *Cleaner) Sweep(ctx context.Context) (Result, error) {
	now := c.opts.Now().UTC()
	var res Result

	// 1. Reap abandoned staging uploads older than StagingTTL.
	stRemoved, stBytes := c.opts.Files.ReapStaging(now.Add(-c.opts.StagingTTL))
	res.StagingRemoved = stRemoved
	res.BytesReclaimed += stBytes

	// 2. Purge expired job outputs (post-download grace or undownloaded TTL).
	refs, err := c.opts.Store.PurgeOutputs(ctx, now, c.opts.Grace, c.opts.OutputTTL)
	if err != nil {
		return res, fmt.Errorf("cleaner: purge outputs: %w", err)
	}
	for _, ref := range refs {
		if err := c.opts.Files.RemoveOutput(ref.JobID, ref.Index); err != nil {
			c.opts.Logger.Warn("remove output", "job_id", ref.JobID, "index", ref.Index, "error", err)
		}
	}
	res.Outputs = len(refs)

	// 3. Purge finished job rows older than JobTTL.
	jobs, err := c.opts.Store.PurgeJobs(ctx, now.Add(-c.opts.JobTTL))
	if err != nil {
		return res, fmt.Errorf("cleaner: purge jobs: %w", err)
	}
	for _, id := range jobs {
		if err := c.opts.Files.RemoveJobDir(id); err != nil {
			c.opts.Logger.Warn("remove job dir", "job_id", id, "error", err)
		}
	}
	res.Jobs = len(jobs)

	// 4. Purge unused voices older than VoiceTTL.
	voices, err := c.opts.Store.PurgeVoices(ctx, now.Add(-c.opts.VoiceTTL))
	if err != nil {
		return res, fmt.Errorf("cleaner: purge voices: %w", err)
	}
	for _, id := range voices {
		if err := c.opts.Files.RemoveVoice(id); err != nil {
			c.opts.Logger.Warn("remove voice", "voice_id", id, "error", err)
		}
	}
	res.Voices = len(voices)

	// 5. Purge expired ASR & audio separation tasks.
	if c.opts.ASR != nil {
		res.ASRRemoved = c.opts.ASR.Purge(now, c.opts.TaskTTL)
	}
	if c.opts.Separate != nil {
		res.SepRemoved = c.opts.Separate.Purge(now, c.opts.Grace, c.opts.TaskTTL)
	}

	// 6. Periodic orphan directory scan.
	if now.Sub(c.lastOrphanScan) >= c.opts.OrphanInterval {
		orphans, orphBytes, err := c.reapOrphans(ctx, now.Add(-c.opts.OrphanGrace))
		if err != nil {
			c.opts.Logger.Warn("orphan reap failed", "error", err)
		} else {
			res.OrphansRemoved = orphans
			res.BytesReclaimed += orphBytes
			c.lastOrphanScan = now
		}
	}

	// 7. Reclaim freed SQLite pages when rows were deleted.
	if res.Jobs > 0 || res.Voices > 0 {
		_ = c.opts.Store.Vacuum(ctx)
	}

	// 8. High-watermark emergency reclaim when free disk < 2 * MinFreeDisk.
	if free, err := c.opts.Files.FreeBytes(); err == nil {
		res.DiskFreeMB = free / (1024 * 1024)
		if c.opts.MinFreeDisk > 0 && free < uint64(c.opts.MinFreeDisk)*2 {
			emRes := c.EmergencyReclaim(ctx)
			res.Outputs += emRes.Outputs
			res.Voices += emRes.Voices
			res.OrphansRemoved += emRes.OrphansRemoved
			res.BytesReclaimed += emRes.BytesReclaimed
			if after, err := c.opts.Files.FreeBytes(); err == nil {
				res.DiskFreeMB = after / (1024 * 1024)
			}
		}
	}

	return res, nil
}

// EmergencyReclaim aggressively frees downloaded outputs (zero grace) and older
// unused voices when disk space drops below the high-watermark threshold.
func (c *Cleaner) EmergencyReclaim(ctx context.Context) Result {
	now := c.opts.Now().UTC()
	var res Result
	// Immediately drop already-downloaded files regardless of grace period.
	if refs, err := c.opts.Store.PurgeOutputs(ctx, now, 0, c.opts.OutputTTL/2); err == nil {
		for _, ref := range refs {
			_ = c.opts.Files.RemoveOutput(ref.JobID, ref.Index)
		}
		res.Outputs = len(refs)
	}
	// Evict voices unused for > 1h under disk pressure.
	if voices, err := c.opts.Store.PurgeVoices(ctx, now.Add(-time.Hour)); err == nil {
		for _, id := range voices {
			_ = c.opts.Files.RemoveVoice(id)
		}
		res.Voices = len(voices)
	}
	if orphans, bytes, err := c.reapOrphans(ctx, now.Add(-time.Minute)); err == nil {
		res.OrphansRemoved = orphans
		res.BytesReclaimed += bytes
	}
	c.opts.Logger.Warn("emergency disk reclaim triggered",
		"outputs_removed", res.Outputs,
		"voices_removed", res.Voices,
		"orphans_removed", res.OrphansRemoved,
		"bytes_reclaimed", res.BytesReclaimed,
	)
	return res
}

func (c *Cleaner) reapOrphans(ctx context.Context, cutoff time.Time) (int, int64, error) {
	activeVoices, err := c.opts.Store.ActiveVoiceIDs(ctx)
	if err != nil {
		return 0, 0, err
	}
	activeJobs, err := c.opts.Store.ActiveJobIDs(ctx)
	if err != nil {
		return 0, 0, err
	}
	activeASR := map[string]struct{}{}
	if c.opts.ASR != nil {
		activeASR = c.opts.ASR.ActiveIDs()
	}
	activeSep := map[string]struct{}{}
	if c.opts.Separate != nil {
		activeSep = c.opts.Separate.ActiveIDs()
	}

	totalRemoved := 0
	var totalBytes int64
	for _, spec := range []struct {
		dir    string
		active map[string]struct{}
	}{
		{"voices", activeVoices},
		{"out", activeJobs},
		{"asr", activeASR},
		{"separate", activeSep},
	} {
		n, b := c.opts.Files.ReapOrphans(spec.dir, spec.active, cutoff)
		totalRemoved += n
		totalBytes += b
	}
	return totalRemoved, totalBytes, nil
}
