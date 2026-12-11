package domain

import "time"

// Voice is a cloned voice: the reference sample plus the optional transcript.
// Qwen3-TTS is a zero-shot model, so no embedding or per-engine artifact is
// stored: the reference audio is used on every synthesis.
type Voice struct {
	ID           string     `json:"voice_id"`
	Name         string     `json:"name,omitempty"`
	Transcript   string     `json:"-"`
	SamplePath   string     `json:"-"`
	SampleSHA256 string     `json:"-"`
	DurationMS   int        `json:"duration_ms"`
	SampleRate   int        `json:"sample_rate"`
	CreatedAt    time.Time  `json:"created_at"`
	DeletedAt    *time.Time `json:"-"`
}

// Deleted reports whether the voice was soft deleted.
func (v *Voice) Deleted() bool { return v.DeletedAt != nil }
