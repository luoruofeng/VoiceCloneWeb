package domain

import "time"

// JobStatus is the lifecycle of a batch of texts submitted with one voice.
type JobStatus string

const (
	JobQueued    JobStatus = "queued"
	JobRunning   JobStatus = "running"
	JobSucceeded JobStatus = "succeeded"
	JobPartial   JobStatus = "partial"
	JobFailed    JobStatus = "failed"
	JobExpired   JobStatus = "expired"
)

// ItemStatus is the lifecycle of one text inside a job.
type ItemStatus string

const (
	ItemQueued    ItemStatus = "queued"
	ItemRunning   ItemStatus = "running"
	ItemSucceeded ItemStatus = "succeeded"
	ItemFailed    ItemStatus = "failed"
	ItemExpired   ItemStatus = "expired"
)

// ItemError describes why one text failed. It is stable and client facing.
type ItemError struct {
	Code    string
	Message string
}

// Item is one text of a job. Index preserves the position in the submitted
// array so clients can map results back without relying on response order.
type Item struct {
	JobID        string
	Index        int
	Text         string
	Status       ItemStatus
	OutputPath   string
	DurationMS   int
	ErrorCode    string
	ErrorMessage string
	DownloadedAt *time.Time
}

// Job is a submitted array of texts. Its items are loaded together with it.
type Job struct {
	ID            string     `json:"job_id"`
	VoiceID       string     `json:"voice_id"`
	VoiceType     string     `json:"voice_type,omitempty"`
	PresetVoiceID string     `json:"preset_voice_id,omitempty"`
	Language      string     `json:"language,omitempty"`
	Format        string     `json:"format,omitempty"`
	Status        JobStatus  `json:"status"`
	Total         int        `json:"total"`
	Done          int        `json:"done"`
	CreatedAt     time.Time  `json:"created_at"`
	FinishedAt    *time.Time `json:"finished_at,omitempty"`
	Items         []*Item    `json:"-"`
}

// Settle recomputes Done and Status from the item states. It returns the job
// status after the update; a job with mixed outcomes is partial.
func (j *Job) Settle(now time.Time) JobStatus {
	done, ok, failed, expired, running := 0, 0, 0, 0, 0
	for _, it := range j.Items {
		switch it.Status {
		case ItemSucceeded:
			ok++
			done++
		case ItemFailed:
			failed++
			done++
		case ItemExpired:
			expired++
			done++
		case ItemRunning:
			running++
		}
	}
	j.Done = done
	switch {
	case running > 0:
		j.Status = JobRunning
	case done < j.Total:
		if done == 0 && j.Status == JobQueued {
			j.Status = JobQueued
		} else {
			j.Status = JobRunning
		}
	case ok == j.Total:
		j.Status = JobSucceeded
	case expired == j.Total:
		j.Status = JobExpired
	case ok == 0 && expired == 0:
		j.Status = JobFailed
	default:
		j.Status = JobPartial
	}
	if done == j.Total {
		finished := now.UTC()
		j.FinishedAt = &finished
	}
	return j.Status
}

// OutputRef addresses one rendered file.
type OutputRef struct {
	JobID string
	Index int
}
