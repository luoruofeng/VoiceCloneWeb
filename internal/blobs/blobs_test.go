package blobs

import (
	"bytes"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func newStore(t *testing.T) *Store {
	t.Helper()
	s, err := New(t.TempDir(), []byte("unit-test-signing-secret"))
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	return s
}

func TestDownloadTokenRoundTrip(t *testing.T) {
	s := newStore(t)
	token := s.Sign("j_abc", 3, time.Now().Add(time.Minute))
	jobID, index, err := s.Verify(token)
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if jobID != "j_abc" || index != 3 {
		t.Fatalf("got %s/%d", jobID, index)
	}
}

func TestDownloadTokenRejectsTamperAndExpiry(t *testing.T) {
	s := newStore(t)
	s.SetClock(func() time.Time { return time.Unix(1_000_000, 0) })
	token := s.Sign("j_abc", 0, time.Unix(1_000_100, 0))

	// Tampering with the payload must break the signature.
	parts := strings.SplitN(token, ".", 2)
	if _, _, err := s.Verify(parts[0] + "x." + parts[1]); err == nil {
		t.Fatal("tampered payload must be rejected")
	}
	if _, _, err := s.Verify(token + "x"); err == nil {
		t.Fatal("tampered signature must be rejected")
	}

	// After the expiry instant the token is useless.
	s.SetClock(func() time.Time { return time.Unix(1_000_200, 0) })
	if _, _, err := s.Verify(token); !errors.Is(err, ErrBadToken) {
		t.Fatalf("expired token error = %v, want ErrBadToken", err)
	}
}

func TestNewResolvesRootToAbsolutePath(t *testing.T) {
	base := t.TempDir()
	s, err := New(base+"/nested/..", []byte("unit-test-signing-secret"))
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	if !filepath.IsAbs(s.Root()) {
		t.Fatalf("root %q is not absolute", s.Root())
	}
	if s.Root() != filepath.Clean(base) {
		t.Fatalf("root = %q, want %q", s.Root(), filepath.Clean(base))
	}
	path, err := s.VoiceSamplePath("v_abs", "wav")
	if err != nil {
		t.Fatalf("path: %v", err)
	}
	// The worker runs elsewhere and needs absolute paths.
	if !filepath.IsAbs(path) {
		t.Fatalf("sample path %q is not absolute", path)
	}
}

func TestSaveVoiceSampleEnforcesSizeLimit(t *testing.T) {
	s := newStore(t)
	_, _, _, err := s.SaveVoiceSample("v_big", bytes.NewReader(make([]byte, 2048)), 1024)
	if err == nil {
		t.Fatal("oversized sample must be rejected")
	}
	if _, statErr := s.VoiceSamplePath("v_big", "wav"); statErr != nil {
		t.Fatalf("path: %v", statErr)
	}
}

func TestUnsafeIDsAreRejected(t *testing.T) {
	s := newStore(t)
	for _, id := range []string{"../etc", "a/b", "", strings.Repeat("a", 65)} {
		if _, err := s.OutputPath(id, 0); err == nil {
			t.Fatalf("id %q must be rejected", id)
		}
	}
}
