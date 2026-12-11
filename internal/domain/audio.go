package domain

// AudioProbe is the server side truth about a reference audio file. Client
// claims are advisory only: the container and stream metadata come from ffprobe.
type AudioProbe struct {
	Codec        string   `json:"codec"`
	Container    string   `json:"container"`
	SampleRate   int      `json:"sample_rate"`
	Channels     int      `json:"channels"`
	DurationMS   int      `json:"duration_ms"`
	SizeBytes    int64    `json:"size_bytes"`
	SilenceRatio float64  `json:"silence_ratio"`
	Clipping     float64  `json:"clipping_ratio"`
	Warnings     []string `json:"warnings,omitempty"`
}

// Duration returns the probe duration as seconds.
func (p AudioProbe) Duration() float64 { return float64(p.DurationMS) / 1000 }

// QualityThresholds are the reference audio gates applied before a voice can be
// used for cloning.
type QualityThresholds struct {
	MinSeconds    float64
	MaxSeconds    float64
	MinSampleRate int
	MaxChannels   int
	MaxSilence    float64
	MaxClipping   float64
}

// DefaultQualityThresholds are deliberately conservative: a rejected sample is
// cheap to fix, a bad cloned voice is not.
func DefaultQualityThresholds() QualityThresholds {
	return QualityThresholds{
		MinSeconds:    3,
		MaxSeconds:    30,
		MinSampleRate: 16000,
		MaxChannels:   2,
		MaxSilence:    0.7,
		MaxClipping:   0.05,
	}
}

// Evaluate applies the thresholds and returns a score, the notes explaining a
// rejection and whether the sample may be used.
func (t QualityThresholds) Evaluate(p AudioProbe) (float64, []string, bool) {
	notes := make([]string, 0, 4)
	ok := true
	if p.Duration() < t.MinSeconds {
		notes = append(notes, "audio_too_short")
		ok = false
	}
	if p.Duration() > t.MaxSeconds {
		notes = append(notes, "audio_too_long")
		ok = false
	}
	if p.SampleRate < t.MinSampleRate {
		notes = append(notes, "sample_rate_too_low")
		ok = false
	}
	if p.Channels > t.MaxChannels {
		notes = append(notes, "too_many_channels")
		ok = false
	}
	if p.SilenceRatio > t.MaxSilence {
		notes = append(notes, "too_much_silence")
		ok = false
	}
	if p.Clipping > t.MaxClipping {
		notes = append(notes, "clipping_detected")
		ok = false
	}
	score := 1.0
	if p.Duration() < t.MinSeconds*1.5 {
		score -= 0.2
	}
	score -= p.SilenceRatio * 0.5
	score -= p.Clipping * 2
	if score < 0 {
		score = 0
	}
	return score, notes, ok
}
