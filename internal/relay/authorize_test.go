package relay

import (
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestAuthorizeNodeBatchBindsCredentialPathAndEnvelope(t *testing.T) {
	store, err := OpenFileCredentialStore(filepath.Join(t.TempDir(), "credentials.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	token, err := store.Enroll("device-01", now.Add(-time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	batch := validNodeBatch(now)
	got, err := AuthorizeNodeBatch(store, token, "device-01", batch, now)
	if err != nil || got != "device-01" {
		t.Fatalf("AuthorizeNodeBatch() = %q, %v; want device-01", got, err)
	}
}

func TestAuthorizeNodeBatchRejectsPathOrEnvelopeImpersonation(t *testing.T) {
	store, err := OpenFileCredentialStore(filepath.Join(t.TempDir(), "credentials.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	token, err := store.Enroll("device-01", now.Add(-time.Minute))
	if err != nil {
		t.Fatal(err)
	}

	valid := validNodeBatch(now)
	if _, err := AuthorizeNodeBatch(store, token, "device-02", valid, now); !errors.Is(err, ErrNodeIdentityMismatch) {
		t.Fatalf("wrong URL device ID error = %v", err)
	}

	spoofed := validNodeBatch(now)
	spoofed.DeviceID = "device-02"
	spoofed.Observations[0].Asset.DeviceID = "device-02"
	if _, err := AuthorizeNodeBatch(store, token, "device-02", spoofed, now); !errors.Is(err, ErrNodeIdentityMismatch) {
		t.Fatalf("spoofed batch device ID error = %v", err)
	}
}

func TestAuthorizeNodeBatchRejectsBadCredentialAndStaleBatch(t *testing.T) {
	store, err := OpenFileCredentialStore(filepath.Join(t.TempDir(), "credentials.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	token, err := store.Enroll("device-01", now.Add(-time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	batch := validNodeBatch(now)
	if _, err := AuthorizeNodeBatch(store, "bad-token", "device-01", batch, now); !errors.Is(err, ErrInvalidNodeCredential) {
		t.Fatalf("invalid token error = %v", err)
	}
	stale := validNodeBatch(now.Add(-NodeBatchMaxAge - time.Second))
	if _, err := AuthorizeNodeBatch(store, token, "device-01", stale, now); err == nil {
		t.Fatal("AuthorizeNodeBatch() accepted stale transport")
	}
}

func TestAuthorizeNodeBatchRequiresVerifier(t *testing.T) {
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	if _, err := AuthorizeNodeBatch(nil, "token", "device-01", validNodeBatch(now), now); err == nil {
		t.Fatal("AuthorizeNodeBatch() accepted a nil verifier")
	}
}
