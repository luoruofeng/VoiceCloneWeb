package domain

import (
	"context"
	"time"
)

// Store is the persistence port. The only implementation is SQLite: a single
// process owns the database, so there is no need for leases or optimistic
// locking beyond a status guard on each update.
type Store interface {
	// Voices
	CreateVoice(ctx context.Context, v *Voice) error
	GetVoice(ctx context.Context, id string) (*Voice, error)
	ListVoices(ctx context.Context) ([]*Voice, error)
	DeleteVoice(ctx context.Context, id string, at time.Time) error
	TouchVoice(ctx context.Context, id string, at time.Time) error
	PurgeVoices(ctx context.Context, cutoff time.Time) ([]string, error)
	ActiveVoiceIDs(ctx context.Context) (map[string]struct{}, error)

	// Jobs
	CreateJob(ctx context.Context, j *Job) error
	GetJob(ctx context.Context, id string) (*Job, error)
	ActiveJobIDs(ctx context.Context) (map[string]struct{}, error)
	CancelJob(ctx context.Context, jobID string, now time.Time) (*Job, error)
	// ClaimItem moves an item from queued to running. It returns false when the
	// item was already claimed, which makes processing idempotent after a
	// restart or a duplicate queue entry.
	ClaimItem(ctx context.Context, jobID string, index int) (bool, error)
	// FinishItem records the outcome of one text and bumps the job counter.
	FinishItem(ctx context.Context, jobID string, index int, outputPath string, durationMS int, itemErr *ItemError) (bool, error)
	// SettleJob recomputes and stores the job status from its items.
	SettleJob(ctx context.Context, jobID string, now time.Time) (*Job, error)
	// AbandonJob fails every item that never started and settles the job. It is
	// used when admission passed but the queue rejected the job, so a rejected
	// submission does not linger as queued forever.
	AbandonJob(ctx context.Context, jobID string, itemErr *ItemError, now time.Time) (*Job, error)
	// ResetRunning clears in-flight state after a restart and returns the jobs
	// that must be queued again.
	ResetRunning(ctx context.Context) ([]string, error)
	// QueuedJobs returns jobs that still have pending items, oldest first.
	QueuedJobs(ctx context.Context) ([]string, error)
	// MarkDownloaded records that the client finished fetching an output.
	MarkDownloaded(ctx context.Context, jobID string, index int, at time.Time) (bool, error)

	// PurgeOutputs returns the files that should be deleted and marks their
	// items expired. Files are eligible once downloaded and past the grace
	// period, or when they were never downloaded and the TTL elapsed.
	PurgeOutputs(ctx context.Context, now time.Time, grace, ttl time.Duration) ([]OutputRef, error)
	// PurgeJobs removes finished jobs older than cutoff and returns their ids.
	PurgeJobs(ctx context.Context, cutoff time.Time) ([]string, error)
	// Vacuum reclaims unused SQLite pages via incremental vacuum.
	Vacuum(ctx context.Context) error

	Ping(ctx context.Context) error
	Close() error
}
