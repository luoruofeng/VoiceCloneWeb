// Package blobs stores reference samples and rendered audio on the local disk
// and signs short lived download tokens.
package blobs

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Store owns the data directory. All paths are generated server side from ids
// that were themselves generated server side, so user input never reaches the
// filesystem.
type Store struct {
	root   string
	secret []byte
	now    func() time.Time
}

var safeID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// ErrBadToken is returned when a download token is malformed or tampered with.
var ErrBadToken = errors.New("invalid download token")

// ErrTooLarge is returned when a sample exceeds the configured size limit. It
// is distinct from a generic write error so the API can answer 413 instead of
// 400: the client sent too many bytes, the payload was not malformed.
var ErrTooLarge = errors.New("sample exceeds the size limit")

// New creates the directory layout and returns the store.
//
// The root is resolved to an absolute path: sample paths are handed to the
// model worker, which runs in another working directory (or container) and
// must not have to guess what a relative path was relative to.
func New(root string, secret []byte) (*Store, error) {
	if root == "" {
		return nil, errors.New("blobs: empty data directory")
	}
	if len(secret) == 0 {
		return nil, errors.New("blobs: empty signing secret")
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("blobs: resolve %s: %w", root, err)
	}
	root = filepath.Clean(abs)
	for _, dir := range []string{root, filepath.Join(root, "voices"), filepath.Join(root, "out")} {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			return nil, fmt.Errorf("blobs: create %s: %w", dir, err)
		}
	}
	return &Store{root: root, secret: secret, now: time.Now}, nil
}

// SetClock overrides the clock in tests.
func (s *Store) SetClock(now func() time.Time) { s.now = now }

// Root returns the data directory.
func (s *Store) Root() string { return s.root }

// VoiceSamplePath is where a reference sample lives. Committed samples are
// always normalized WAV; the extension stays a parameter so the path is built
// from server-side data only, never from the client filename.
func (s *Store) VoiceSamplePath(voiceID, ext string) (string, error) {
	if !safeID.MatchString(voiceID) {
		return "", fmt.Errorf("blobs: unsafe voice id %q", voiceID)
	}
	if !safeID.MatchString(ext) || len(ext) > 8 {
		return "", fmt.Errorf("blobs: unsafe extension %q", ext)
	}
	return filepath.Join(s.root, "voices", voiceID, "reference."+ext), nil
}

// SaveVoiceSample streams r into a staging file and returns its path, size and
// hex encoded SHA-256. The extension is decided after probing, so the file is
// only renamed by CommitVoiceSample once the codec is known.
func (s *Store) SaveVoiceSample(voiceID string, r io.Reader, maxBytes int64) (string, int64, string, error) {
	if !safeID.MatchString(voiceID) {
		return "", 0, "", fmt.Errorf("blobs: unsafe voice id %q", voiceID)
	}
	dir := filepath.Join(s.root, "voices", voiceID)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return "", 0, "", fmt.Errorf("blobs: create voice dir: %w", err)
	}
	tmp := filepath.Join(dir, "reference.staging")
	file, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o640)
	if err != nil {
		return "", 0, "", fmt.Errorf("blobs: create sample: %w", err)
	}
	hasher := sha256.New()
	limited := &limitReader{r: r, remaining: maxBytes + 1}
	written, copyErr := io.Copy(io.MultiWriter(file, hasher), limited)
	closeErr := file.Close()
	if copyErr == nil && written > maxBytes {
		copyErr = fmt.Errorf("%w: %d bytes", ErrTooLarge, maxBytes)
	}
	if copyErr != nil || closeErr != nil {
		_ = os.Remove(tmp)
		if copyErr != nil {
			return "", 0, "", copyErr
		}
		return "", 0, "", closeErr
	}
	if written == 0 {
		_ = os.Remove(tmp)
		return "", 0, "", errors.New("blobs: empty sample")
	}
	return tmp, written, hex.EncodeToString(hasher.Sum(nil)), nil
}

// CommitVoiceSample renames the staging file to its final codec specific name.
func (s *Store) CommitVoiceSample(voiceID, stagingPath, ext string) (string, error) {
	final, err := s.VoiceSamplePath(voiceID, ext)
	if err != nil {
		return "", err
	}
	if err := os.Rename(stagingPath, final); err != nil {
		return "", fmt.Errorf("blobs: commit sample: %w", err)
	}
	return final, nil
}

// NormalizeTarget is the intermediate path where ffmpeg writes the transcoded
// reference sample before it is committed as reference.wav.
func (s *Store) NormalizeTarget(voiceID string) (string, error) {
	if !safeID.MatchString(voiceID) {
		return "", fmt.Errorf("blobs: unsafe voice id %q", voiceID)
	}
	return filepath.Join(s.root, "voices", voiceID, "reference.normalized"), nil
}

// HashFile returns the hex encoded SHA-256 of an existing file.
func HashFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Discard removes an intermediate file. It refuses paths outside the data
// directory, so a caller can never turn cleanup into an arbitrary delete.
func (s *Store) Discard(path string) error {
	clean := filepath.Clean(path)
	rel, err := filepath.Rel(s.root, clean)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("blobs: path %q is outside the data directory", path)
	}
	if err := os.Remove(clean); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// OutputPath is where one rendered text is written.
func (s *Store) OutputPath(jobID string, index int) (string, error) {
	if !safeID.MatchString(jobID) {
		return "", fmt.Errorf("blobs: unsafe job id %q", jobID)
	}
	if index < 0 || index > 10_000 {
		return "", fmt.Errorf("blobs: unsafe index %d", index)
	}
	return filepath.Join(s.root, "out", jobID, strconv.Itoa(index)+".wav"), nil
}

// PrepareOutput creates the job directory and returns the target path.
func (s *Store) PrepareOutput(jobID string, index int) (string, error) {
	path, err := s.OutputPath(jobID, index)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return "", fmt.Errorf("blobs: create job dir: %w", err)
	}
	return path, nil
}

// OpenOutput opens a rendered file for streaming.
func (s *Store) OpenOutput(jobID string, index int) (*os.File, error) {
	path, err := s.OutputPath(jobID, index)
	if err != nil {
		return nil, err
	}
	return os.Open(path)
}

// RemoveOutput deletes one rendered file. Missing files are not an error.
func (s *Store) RemoveOutput(jobID string, index int) error {
	path, err := s.OutputPath(jobID, index)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// RemoveJobDir deletes every rendered file of a job.
func (s *Store) RemoveJobDir(jobID string) error {
	if !safeID.MatchString(jobID) {
		return fmt.Errorf("blobs: unsafe job id %q", jobID)
	}
	if err := os.RemoveAll(filepath.Join(s.root, "out", jobID)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// RemoveVoice deletes the reference sample of a voice.
func (s *Store) RemoveVoice(voiceID string) error {
	if !safeID.MatchString(voiceID) {
		return fmt.Errorf("blobs: unsafe voice id %q", voiceID)
	}
	if err := os.RemoveAll(filepath.Join(s.root, "voices", voiceID)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// FreeBytes reports the free space of the filesystem holding the data dir.
func (s *Store) FreeBytes() (uint64, error) {
	var stat syscallStatfs
	if err := statfs(s.root, &stat); err != nil {
		return 0, err
	}
	return stat.freeBytes(), nil
}

// Sign builds a download token bound to a job, an item and an expiry. The token
// carries no filesystem path, so a forged token cannot be turned into an
// arbitrary file read.
func (s *Store) Sign(jobID string, index int, exp time.Time) string {
	payload := fmt.Sprintf("%s|%d|%d", jobID, index, exp.UTC().Unix())
	mac := hmac.New(sha256.New, s.secret)
	mac.Write([]byte(payload))
	return base64.RawURLEncoding.EncodeToString([]byte(payload)) + "." +
		base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// Verify checks the signature and the expiry of a download token.
func (s *Store) Verify(token string) (string, int, error) {
	encoded, sig, ok := strings.Cut(token, ".")
	if !ok {
		return "", 0, ErrBadToken
	}
	raw, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return "", 0, ErrBadToken
	}
	want, err := base64.RawURLEncoding.DecodeString(sig)
	if err != nil {
		return "", 0, ErrBadToken
	}
	mac := hmac.New(sha256.New, s.secret)
	mac.Write(raw)
	if !hmac.Equal(mac.Sum(nil), want) {
		return "", 0, ErrBadToken
	}
	parts := strings.Split(string(raw), "|")
	if len(parts) != 3 {
		return "", 0, ErrBadToken
	}
	index, err := strconv.Atoi(parts[1])
	if err != nil {
		return "", 0, ErrBadToken
	}
	exp, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil {
		return "", 0, ErrBadToken
	}
	if s.now().UTC().Unix() > exp {
		return "", 0, fmt.Errorf("%w: expired", ErrBadToken)
	}
	if !safeID.MatchString(parts[0]) {
		return "", 0, ErrBadToken
	}
	return parts[0], index, nil
}

// limitReader fails loudly instead of silently truncating oversized uploads.
type limitReader struct {
	r         io.Reader
	remaining int64
}

func (l *limitReader) Read(p []byte) (int, error) {
	if l.remaining <= 0 {
		return 0, errors.New("blobs: size limit reached")
	}
	if int64(len(p)) > l.remaining {
		p = p[:l.remaining]
	}
	n, err := l.r.Read(p)
	l.remaining -= int64(n)
	return n, err
}
