// Package store implements the persistence port on SQLite. A single process
// owns the file, so the connection pool is deliberately limited to one writer
// and every state change is guarded by a status predicate.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	_ "modernc.org/sqlite" // pure Go driver, no cgo

	"github.com/luoruofeng/voice-clone-web/internal/domain"
)

// SQLite is the only store implementation.
type SQLite struct {
	db *sql.DB
}

const schema = `
CREATE TABLE IF NOT EXISTS voices (
  id            TEXT PRIMARY KEY,
  name          TEXT NOT NULL DEFAULT '',
  transcript    TEXT NOT NULL DEFAULT '',
  sample_path   TEXT NOT NULL,
  sample_sha256 TEXT NOT NULL,
  duration_ms   INTEGER NOT NULL,
  sample_rate   INTEGER NOT NULL,
  created_at    TEXT NOT NULL,
  last_used_at  TEXT NOT NULL DEFAULT '',
  deleted_at    TEXT
);

CREATE TABLE IF NOT EXISTS jobs (
  id              TEXT PRIMARY KEY,
  voice_id        TEXT NOT NULL,
  voice_type      TEXT NOT NULL DEFAULT 'clone',
  preset_voice_id TEXT NOT NULL DEFAULT '',
  language        TEXT NOT NULL DEFAULT 'auto',
  format          TEXT NOT NULL DEFAULT 'wav',
  status          TEXT NOT NULL,
  total           INTEGER NOT NULL,
  done            INTEGER NOT NULL DEFAULT 0,
  created_at      TEXT NOT NULL,
  finished_at     TEXT
);
CREATE INDEX IF NOT EXISTS idx_jobs_status ON jobs(status, created_at);

CREATE TABLE IF NOT EXISTS job_items (
  job_id        TEXT NOT NULL,
  idx           INTEGER NOT NULL,
  text          TEXT NOT NULL,
  status        TEXT NOT NULL,
  output_path   TEXT NOT NULL DEFAULT '',
  duration_ms   INTEGER NOT NULL DEFAULT 0,
  error_code    TEXT NOT NULL DEFAULT '',
  error_message TEXT NOT NULL DEFAULT '',
  downloaded_at TEXT,
  PRIMARY KEY (job_id, idx)
);
CREATE INDEX IF NOT EXISTS idx_items_status ON job_items(status, job_id);
`

// Open creates the database file, applies the schema and returns the store.
func Open(path string) (*SQLite, error) {
	dsn := "file:" + path + "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_pragma=auto_vacuum(INCREMENTAL)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("store: open %s: %w", path, err)
	}
	// One connection keeps SQLite out of SQLITE_BUSY territory: the GPU, not
	// the database, is the bottleneck of this service.
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("store: apply schema: %w", err)
	}
	migrateColumns(db)
	return &SQLite{db: db}, nil
}

func migrateColumns(db *sql.DB) {
	alters := []string{
		`ALTER TABLE voices ADD COLUMN last_used_at TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE jobs ADD COLUMN voice_type TEXT NOT NULL DEFAULT 'clone'`,
		`ALTER TABLE jobs ADD COLUMN preset_voice_id TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE jobs ADD COLUMN language TEXT NOT NULL DEFAULT 'auto'`,
		`ALTER TABLE jobs ADD COLUMN format TEXT NOT NULL DEFAULT 'wav'`,
	}
	for _, stmt := range alters {
		_, _ = db.Exec(stmt)
	}
}

// Ping implements domain.Store.
func (s *SQLite) Ping(ctx context.Context) error { return s.db.PingContext(ctx) }

// Close implements domain.Store.
func (s *SQLite) Close() error { return s.db.Close() }

// CreateVoice implements domain.Store.
func (s *SQLite) CreateVoice(ctx context.Context, v *domain.Voice) error {
	lastUsed := v.LastUsedAt
	if lastUsed.IsZero() {
		lastUsed = v.CreatedAt
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO voices (id, name, transcript, sample_path, sample_sha256, duration_ms, sample_rate, created_at, last_used_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		v.ID, v.Name, v.Transcript, v.SamplePath, v.SampleSHA256, v.DurationMS, v.SampleRate, ts(v.CreatedAt), ts(lastUsed))
	return err
}

// GetVoice implements domain.Store.
func (s *SQLite) GetVoice(ctx context.Context, id string) (*domain.Voice, error) {
	var v domain.Voice
	var created string
	var deleted sql.NullString
	err := s.db.QueryRowContext(ctx,
		`SELECT id, name, transcript, sample_path, sample_sha256, duration_ms, sample_rate, created_at, deleted_at
		 FROM voices WHERE id = ?`, id).
		Scan(&v.ID, &v.Name, &v.Transcript, &v.SamplePath, &v.SampleSHA256, &v.DurationMS, &v.SampleRate, &created, &deleted)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, domain.NewError(domain.CodeNotFound, "voice %s not found", id)
	}
	if err != nil {
		return nil, err
	}
	v.CreatedAt = parseTime(created)
	if deleted.Valid {
		at := parseTime(deleted.String)
		v.DeletedAt = &at
	}
	if v.Deleted() {
		return nil, domain.NewError(domain.CodeNotFound, "voice %s not found", id)
	}
	return &v, nil
}

// ListVoices implements domain.Store.
func (s *SQLite) ListVoices(ctx context.Context) ([]*domain.Voice, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, name, transcript, sample_path, sample_sha256, duration_ms, sample_rate, created_at
		 FROM voices WHERE deleted_at IS NULL ORDER BY created_at DESC LIMIT 100`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*domain.Voice
	for rows.Next() {
		var v domain.Voice
		var created string
		if err := rows.Scan(&v.ID, &v.Name, &v.Transcript, &v.SamplePath, &v.SampleSHA256,
			&v.DurationMS, &v.SampleRate, &created); err != nil {
			return nil, err
		}
		v.CreatedAt = parseTime(created)
		out = append(out, &v)
	}
	return out, rows.Err()
}

// DeleteVoice implements domain.Store.
func (s *SQLite) DeleteVoice(ctx context.Context, id string, at time.Time) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE voices SET deleted_at = ? WHERE id = ? AND deleted_at IS NULL`, ts(at), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return domain.NewError(domain.CodeNotFound, "voice %s not found", id)
	}
	return nil
}

// TouchVoice updates last_used_at when a voice is referenced by a job.
func (s *SQLite) TouchVoice(ctx context.Context, id string, at time.Time) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE voices SET last_used_at = ? WHERE id = ? AND deleted_at IS NULL`, ts(at), id)
	return err
}

// PurgeVoices soft-deletes voices unused since cutoff and returns their IDs.
func (s *SQLite) PurgeVoices(ctx context.Context, cutoff time.Time) ([]string, error) {
	cut := ts(cutoff)
	rows, err := s.db.QueryContext(ctx,
		`SELECT id FROM voices WHERE deleted_at IS NULL
		 AND ((last_used_at <> '' AND last_used_at <= ?) OR (last_used_at = '' AND created_at <= ?))`,
		cut, cut)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	now := ts(time.Now().UTC())
	for _, id := range ids {
		if _, err := s.db.ExecContext(ctx, `UPDATE voices SET deleted_at = ? WHERE id = ? AND deleted_at IS NULL`, now, id); err != nil {
			return nil, err
		}
	}
	return ids, nil
}

// ActiveVoiceIDs returns all non-deleted voice IDs.
func (s *SQLite) ActiveVoiceIDs(ctx context.Context) (map[string]struct{}, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM voices WHERE deleted_at IS NULL`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]struct{})
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = struct{}{}
	}
	return out, rows.Err()
}

// ActiveJobIDs returns all job IDs currently stored in SQLite.
func (s *SQLite) ActiveJobIDs(ctx context.Context) (map[string]struct{}, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM jobs`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]struct{})
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = struct{}{}
	}
	return out, rows.Err()
}

// CancelJob marks remaining queued/running items failed and settles the job.
func (s *SQLite) CancelJob(ctx context.Context, jobID string, now time.Time) (*domain.Job, error) {
	if _, err := s.GetJob(ctx, jobID); err != nil {
		return nil, err
	}
	if _, err := s.db.ExecContext(ctx,
		`UPDATE job_items SET status = ?, error_code = ?, error_message = ?
		 WHERE job_id = ? AND status IN (?, ?)`,
		string(domain.ItemFailed), domain.ItemErrorInternal, "job cancelled by client",
		jobID, string(domain.ItemQueued), string(domain.ItemRunning)); err != nil {
		return nil, err
	}
	return s.SettleJob(ctx, jobID, now)
}

// Vacuum runs SQLite incremental vacuum to reclaim freed pages.
func (s *SQLite) Vacuum(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `PRAGMA incremental_vacuum(100)`)
	return err
}

// CreateJob implements domain.Store.
func (s *SQLite) CreateJob(ctx context.Context, j *domain.Job) error {
	voiceType := j.VoiceType
	if voiceType == "" {
		voiceType = "clone"
	}
	lang := j.Language
	if lang == "" {
		lang = "auto"
	}
	format := j.Format
	if format == "" {
		format = "wav"
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO jobs (id, voice_id, voice_type, preset_voice_id, language, format, status, total, done, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		j.ID, j.VoiceID, voiceType, j.PresetVoiceID, lang, format, string(j.Status), j.Total, 0, ts(j.CreatedAt)); err != nil {
		return err
	}
	stmt, err := tx.PrepareContext(ctx,
		`INSERT INTO job_items (job_id, idx, text, status) VALUES (?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, it := range j.Items {
		if _, err := stmt.ExecContext(ctx, j.ID, it.Index, it.Text, string(domain.ItemQueued)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// GetJob implements domain.Store.
func (s *SQLite) GetJob(ctx context.Context, id string) (*domain.Job, error) {
	var j domain.Job
	var created string
	var finished sql.NullString
	err := s.db.QueryRowContext(ctx,
		`SELECT id, voice_id, voice_type, preset_voice_id, language, format, status, total, done, created_at, finished_at
		 FROM jobs WHERE id = ?`, id).
		Scan(&j.ID, &j.VoiceID, &j.VoiceType, &j.PresetVoiceID, &j.Language, &j.Format,
			&j.Status, &j.Total, &j.Done, &created, &finished)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, domain.NewError(domain.CodeNotFound, "job %s not found", id)
	}
	if err != nil {
		return nil, err
	}
	j.CreatedAt = parseTime(created)
	if finished.Valid {
		at := parseTime(finished.String)
		j.FinishedAt = &at
	}
	items, err := s.items(ctx, id)
	if err != nil {
		return nil, err
	}
	j.Items = items
	return &j, nil
}

func (s *SQLite) items(ctx context.Context, jobID string) ([]*domain.Item, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT job_id, idx, text, status, output_path, duration_ms, error_code, error_message, downloaded_at
		 FROM job_items WHERE job_id = ? ORDER BY idx`, jobID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*domain.Item
	for rows.Next() {
		var it domain.Item
		var downloaded sql.NullString
		if err := rows.Scan(&it.JobID, &it.Index, &it.Text, &it.Status, &it.OutputPath,
			&it.DurationMS, &it.ErrorCode, &it.ErrorMessage, &downloaded); err != nil {
			return nil, err
		}
		if downloaded.Valid {
			at := parseTime(downloaded.String)
			it.DownloadedAt = &at
		}
		out = append(out, &it)
	}
	return out, rows.Err()
}

// ClaimItem implements domain.Store.
func (s *SQLite) ClaimItem(ctx context.Context, jobID string, index int) (bool, error) {
	res, err := s.db.ExecContext(ctx,
		`UPDATE job_items SET status = ? WHERE job_id = ? AND idx = ? AND status = ?`,
		string(domain.ItemRunning), jobID, index, string(domain.ItemQueued))
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return false, nil
	}
	_, err = s.db.ExecContext(ctx,
		`UPDATE jobs SET status = ? WHERE id = ? AND status = ?`,
		string(domain.JobRunning), jobID, string(domain.JobQueued))
	return true, err
}

// FinishItem implements domain.Store.
func (s *SQLite) FinishItem(ctx context.Context, jobID string, index int, outputPath string, durationMS int, itemErr *domain.ItemError) (bool, error) {
	status := domain.ItemSucceeded
	code, message := "", ""
	if itemErr != nil {
		status = domain.ItemFailed
		code, message = itemErr.Code, itemErr.Message
		outputPath, durationMS = "", 0
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx,
		`UPDATE job_items SET status = ?, output_path = ?, duration_ms = ?, error_code = ?, error_message = ?
		 WHERE job_id = ? AND idx = ? AND status = ?`,
		string(status), outputPath, durationMS, code, message, jobID, index, string(domain.ItemRunning))
	if err != nil {
		return false, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return false, nil
	}
	if _, err := tx.ExecContext(ctx, `UPDATE jobs SET done = done + 1 WHERE id = ?`, jobID); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

// SettleJob implements domain.Store.
func (s *SQLite) SettleJob(ctx context.Context, jobID string, now time.Time) (*domain.Job, error) {
	job, err := s.GetJob(ctx, jobID)
	if err != nil {
		return nil, err
	}
	status := job.Settle(now)
	var finished any
	if job.FinishedAt != nil {
		finished = ts(*job.FinishedAt)
	}
	if _, err := s.db.ExecContext(ctx,
		`UPDATE jobs SET status = ?, done = ?, finished_at = ? WHERE id = ?`,
		string(status), job.Done, finished, jobID); err != nil {
		return nil, err
	}
	return job, nil
}

// AbandonJob implements domain.Store.
func (s *SQLite) AbandonJob(ctx context.Context, jobID string, itemErr *domain.ItemError, now time.Time) (*domain.Job, error) {
	if itemErr == nil {
		itemErr = &domain.ItemError{Code: domain.ItemErrorInternal, Message: "job was rejected"}
	}
	if _, err := s.db.ExecContext(ctx,
		`UPDATE job_items SET status = ?, error_code = ?, error_message = ?
		 WHERE job_id = ? AND status = ?`,
		string(domain.ItemFailed), itemErr.Code, itemErr.Message, jobID, string(domain.ItemQueued)); err != nil {
		return nil, err
	}
	return s.SettleJob(ctx, jobID, now)
}

// ResetRunning implements domain.Store.
func (s *SQLite) ResetRunning(ctx context.Context) ([]string, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx,
		`UPDATE job_items SET status = ?, error_code = '', error_message = '' WHERE status = ?`,
		string(domain.ItemQueued), string(domain.ItemRunning)); err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE jobs SET status = ?, finished_at = NULL WHERE status = ?`,
		string(domain.JobQueued), string(domain.JobRunning)); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.QueuedJobs(ctx)
}

// QueuedJobs implements domain.Store.
func (s *SQLite) QueuedJobs(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT DISTINCT j.id FROM jobs j
		 JOIN job_items i ON i.job_id = j.id
		 WHERE i.status = ?
		 ORDER BY j.created_at`, string(domain.ItemQueued))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// MarkDownloaded implements domain.Store.
func (s *SQLite) MarkDownloaded(ctx context.Context, jobID string, index int, at time.Time) (bool, error) {
	res, err := s.db.ExecContext(ctx,
		`UPDATE job_items SET downloaded_at = ? WHERE job_id = ? AND idx = ? AND status = ? AND downloaded_at IS NULL`,
		ts(at), jobID, index, string(domain.ItemSucceeded))
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// PurgeOutputs implements domain.Store.
func (s *SQLite) PurgeOutputs(ctx context.Context, now time.Time, grace, ttl time.Duration) ([]domain.OutputRef, error) {
	graceCutoff := ts(now.Add(-grace))
	ttlCutoff := ts(now.Add(-ttl))
	rows, err := s.db.QueryContext(ctx,
		`SELECT i.job_id, i.idx FROM job_items i
		 JOIN jobs j ON j.id = i.job_id
		 WHERE i.status = ? AND i.output_path <> ''
		   AND ((i.downloaded_at IS NOT NULL AND i.downloaded_at <= ?)
		        OR (i.downloaded_at IS NULL AND j.created_at <= ?))`,
		string(domain.ItemSucceeded), graceCutoff, ttlCutoff)
	if err != nil {
		return nil, err
	}
	var refs []domain.OutputRef
	for rows.Next() {
		var ref domain.OutputRef
		if err := rows.Scan(&ref.JobID, &ref.Index); err != nil {
			rows.Close()
			return nil, err
		}
		refs = append(refs, ref)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	for _, ref := range refs {
		if _, err := s.db.ExecContext(ctx,
			`UPDATE job_items SET status = ?, output_path = '' WHERE job_id = ? AND idx = ? AND status = ?`,
			string(domain.ItemExpired), ref.JobID, ref.Index, string(domain.ItemSucceeded)); err != nil {
			return nil, err
		}
		// Expiry changes the job level outcome.
		if _, err := s.SettleJob(ctx, ref.JobID, now); err != nil {
			return nil, err
		}
	}
	return refs, nil
}

// PurgeJobs implements domain.Store.
func (s *SQLite) PurgeJobs(ctx context.Context, cutoff time.Time) ([]string, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id FROM jobs WHERE finished_at IS NOT NULL AND finished_at <= ?`, ts(cutoff))
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	for _, id := range ids {
		if _, err := s.db.ExecContext(ctx, `DELETE FROM job_items WHERE job_id = ?`, id); err != nil {
			return nil, err
		}
		if _, err := s.db.ExecContext(ctx, `DELETE FROM jobs WHERE id = ?`, id); err != nil {
			return nil, err
		}
	}
	return ids, nil
}

func ts(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

func parseTime(v string) time.Time {
	t, err := time.Parse(time.RFC3339Nano, v)
	if err != nil {
		return time.Time{}
	}
	return t.UTC()
}
