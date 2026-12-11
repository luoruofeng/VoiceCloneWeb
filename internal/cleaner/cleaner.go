// Package cleaner removes expired output files and finished job rows. It is the
// only background loop of the service: one pass is a transaction-free "mark rows
// expired, then delete the bytes", so a crash between the two steps only leaks a
// file, never a row that points at nothing.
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
	// PurgeOutputs marks downloadable items as expired and returns the files
	// that must be removed: downloaded items older than grace, and undownloaded
	// items older than the output TTL.
	PurgeOutputs(ctx context.Context, now time.Time, grace, ttl time.Duration) ([]domain.OutputRef, error)
	// PurgeJobs deletes rows finished before cutoff and returns their ids.
	PurgeJobs(ctx context.Context, cutoff time.Time) ([]string, error)
}

// Files deletes the bytes that belonged to a purged row.
type Files interface {
	RemoveOutput(jobID string, index int) error
	RemoveJobDir(jobID string) error
}

// Options configures a Cleaner.
type Options struct {
	Store     Store
	Files     Files
	Logger    *slog.Logger
	Grace     time.Duration // how long a downloaded file survives
	OutputTTL time.Duration // how long an undownloaded file survives
	JobTTL    time.Duration // how long finished job rows survive
	Interval  time.Duration
	Now       func() time.Time
}

// Result reports what one pass removed.
type Result struct {
	Outputs int
	Jobs    int
}

// Cleaner sweeps expired state on a fixed interval.
type Cleaner struct {
	opts Options
}

// New validates the options and returns a cleaner.
func New(opts Options) (*Cleaner, error) {
	if opts.Store == nil || opts.Files == nil {
		return nil, errors.New("cleaner: store and files are required")
	}
	if opts.Interval <= 0 {
		opts.Interval = 5 * time.Minute
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	return &Cleaner{opts: opts}, nil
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
			if res.Outputs > 0 || res.Jobs > 0 {
				c.opts.Logger.Info("cleanup", "outputs", res.Outputs, "jobs", res.Jobs)
			}
		}
	}
}

// Sweep performs one cleanup pass. Rows are marked expired before the files are
// removed, so a download racing the sweep sees 410 instead of a truncated body.
func (c *Cleaner) Sweep(ctx context.Context) (Result, error) {
	now := c.opts.Now().UTC()

	refs, err := c.opts.Store.PurgeOutputs(ctx, now, c.opts.Grace, c.opts.OutputTTL)
	if err != nil {
		return Result{}, fmt.Errorf("cleaner: purge outputs: %w", err)
	}
	for _, ref := range refs {
		if err := c.opts.Files.RemoveOutput(ref.JobID, ref.Index); err != nil {
			c.opts.Logger.Warn("remove output", "job_id", ref.JobID, "index", ref.Index, "error", err)
		}
	}

	jobs, err := c.opts.Store.PurgeJobs(ctx, now.Add(-c.opts.JobTTL))
	if err != nil {
		return Result{Outputs: len(refs)}, fmt.Errorf("cleaner: purge jobs: %w", err)
	}
	for _, id := range jobs {
		if err := c.opts.Files.RemoveJobDir(id); err != nil {
			c.opts.Logger.Warn("remove job dir", "job_id", id, "error", err)
		}
	}

	return Result{Outputs: len(refs), Jobs: len(jobs)}, nil
}
