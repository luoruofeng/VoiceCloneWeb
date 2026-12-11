package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/luoruofeng/voice-clone-web/internal/domain"
)

func newStore(t *testing.T) *SQLite {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func seedVoice(t *testing.T, s *SQLite) *domain.Voice {
	t.Helper()
	voice := &domain.Voice{
		ID: "v_test", SamplePath: "/tmp/ref.wav", SampleSHA256: "abc",
		DurationMS: 5000, SampleRate: 24000, CreatedAt: time.Now().UTC(),
	}
	if err := s.CreateVoice(context.Background(), voice); err != nil {
		t.Fatalf("create voice: %v", err)
	}
	return voice
}

func seedJob(t *testing.T, s *SQLite, texts ...string) *domain.Job {
	t.Helper()
	seedVoice(t, s)
	job := &domain.Job{
		ID: "j_test", VoiceID: "v_test", Status: domain.JobQueued,
		Total: len(texts), CreatedAt: time.Now().UTC(),
	}
	for i, text := range texts {
		job.Items = append(job.Items, &domain.Item{JobID: job.ID, Index: i, Text: text, Status: domain.ItemQueued})
	}
	if err := s.CreateJob(context.Background(), job); err != nil {
		t.Fatalf("create job: %v", err)
	}
	return job
}

func TestClaimItemIsIdempotent(t *testing.T) {
	s := newStore(t)
	seedJob(t, s, "a", "b")
	ctx := context.Background()

	ok, err := s.ClaimItem(ctx, "j_test", 0)
	if err != nil || !ok {
		t.Fatalf("first claim = %v %v, want true", ok, err)
	}
	ok, err = s.ClaimItem(ctx, "j_test", 0)
	if err != nil {
		t.Fatalf("second claim: %v", err)
	}
	if ok {
		t.Fatal("second claim must not succeed")
	}
}

func TestSettleJobStatuses(t *testing.T) {
	cases := []struct {
		name  string
		fails []bool
		want  domain.JobStatus
	}{
		{"all succeeded", []bool{false, false}, domain.JobSucceeded},
		{"all failed", []bool{true, true}, domain.JobFailed},
		{"partial", []bool{false, true}, domain.JobPartial},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := newStore(t)
			seedJob(t, s, "a", "b")
			ctx := context.Background()
			for i, failed := range tc.fails {
				if _, err := s.ClaimItem(ctx, "j_test", i); err != nil {
					t.Fatalf("claim: %v", err)
				}
				var itemErr *domain.ItemError
				if failed {
					itemErr = &domain.ItemError{Code: domain.ItemErrorModel, Message: "boom"}
				}
				if _, err := s.FinishItem(ctx, "j_test", i, "/tmp/out.wav", 1000, itemErr); err != nil {
					t.Fatalf("finish: %v", err)
				}
			}
			job, err := s.SettleJob(ctx, "j_test", time.Now().UTC())
			if err != nil {
				t.Fatalf("settle: %v", err)
			}
			if job.Status != tc.want {
				t.Fatalf("status = %s, want %s", job.Status, tc.want)
			}
			if job.Done != 2 {
				t.Fatalf("done = %d, want 2", job.Done)
			}
			if job.FinishedAt == nil {
				t.Fatal("finished_at must be set")
			}
		})
	}
}

func TestResetRunningRequeuesCrashedWork(t *testing.T) {
	s := newStore(t)
	seedJob(t, s, "a")
	ctx := context.Background()
	if _, err := s.ClaimItem(ctx, "j_test", 0); err != nil {
		t.Fatalf("claim: %v", err)
	}

	jobs, err := s.ResetRunning(ctx)
	if err != nil {
		t.Fatalf("reset: %v", err)
	}
	if len(jobs) != 1 || jobs[0] != "j_test" {
		t.Fatalf("recovered = %v, want [j_test]", jobs)
	}
	job, err := s.GetJob(ctx, "j_test")
	if err != nil {
		t.Fatalf("get job: %v", err)
	}
	if job.Items[0].Status != domain.ItemQueued {
		t.Fatalf("item status = %s, want queued", job.Items[0].Status)
	}
	if job.Status != domain.JobQueued {
		t.Fatalf("job status = %s, want queued", job.Status)
	}
}

func TestPurgeOutputsHonoursGraceAndTTL(t *testing.T) {
	s := newStore(t)
	seedJob(t, s, "a")
	ctx := context.Background()
	if _, err := s.ClaimItem(ctx, "j_test", 0); err != nil {
		t.Fatalf("claim: %v", err)
	}
	if _, err := s.FinishItem(ctx, "j_test", 0, "/tmp/a.wav", 1000, nil); err != nil {
		t.Fatalf("finish: %v", err)
	}
	now := time.Now().UTC()

	// Not downloaded, TTL not elapsed: keep it.
	refs, err := s.PurgeOutputs(ctx, now, 10*time.Minute, time.Hour)
	if err != nil {
		t.Fatalf("purge: %v", err)
	}
	if len(refs) != 0 {
		t.Fatalf("purged %d outputs too early", len(refs))
	}

	// Downloaded long ago: eligible.
	if _, err := s.MarkDownloaded(ctx, "j_test", 0, now.Add(-time.Hour)); err != nil {
		t.Fatalf("mark downloaded: %v", err)
	}
	refs, err = s.PurgeOutputs(ctx, now, 10*time.Minute, time.Hour)
	if err != nil {
		t.Fatalf("purge: %v", err)
	}
	if len(refs) != 1 || refs[0].JobID != "j_test" || refs[0].Index != 0 {
		t.Fatalf("refs = %+v, want one entry", refs)
	}
	job, err := s.GetJob(ctx, "j_test")
	if err != nil {
		t.Fatalf("get job: %v", err)
	}
	if job.Items[0].Status != domain.ItemExpired {
		t.Fatalf("item status = %s, want expired", job.Items[0].Status)
	}
	if job.Items[0].OutputPath != "" {
		t.Fatalf("output path must be cleared, got %q", job.Items[0].OutputPath)
	}
}

func TestDeletedVoiceIsHidden(t *testing.T) {
	s := newStore(t)
	seedVoice(t, s)
	ctx := context.Background()
	if err := s.DeleteVoice(ctx, "v_test", time.Now().UTC()); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := s.GetVoice(ctx, "v_test"); !domain.IsCode(err, domain.CodeNotFound) {
		t.Fatalf("err = %v, want NOT_FOUND", err)
	}
}
