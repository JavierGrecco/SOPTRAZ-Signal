package relay

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestFileCredentialStoreEnrollAuthenticateAndPersistOnlyVerifier(t *testing.T) {
	path := filepath.Join(t.TempDir(), "private", "credentials.json")
	store, err := OpenFileCredentialStore(path)
	if err != nil {
		t.Fatalf("OpenFileCredentialStore() error = %v", err)
	}
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	token, err := store.Enroll("device-01", now)
	if err != nil {
		t.Fatalf("Enroll() error = %v", err)
	}
	if len(token) != 43 {
		t.Fatalf("credential length = %d, want 43 base64url chars", len(token))
	}
	if got, err := store.Authenticate(token); err != nil || got != "device-01" {
		t.Fatalf("Authenticate() = %q, %v; want device-01", got, err)
	}
	if _, err := store.Authenticate("not-a-valid-token"); !errors.Is(err, ErrInvalidNodeCredential) {
		t.Fatalf("invalid token error = %v, want ErrInvalidNodeCredential", err)
	}

	onDisk, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(onDisk), token) {
		t.Fatal("plaintext credential was written to disk")
	}
	var state credentialStateFile
	if err := json.Unmarshal(onDisk, &state); err != nil {
		t.Fatalf("decode credential state: %v", err)
	}
	if len(state.Credentials) != 1 || len(state.Credentials[0].TokenHash) != 64 {
		t.Fatalf("stored verifier does not have expected shape: %#v", state.Credentials)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestFileCredentialStoreRotationInvalidatesOldToken(t *testing.T) {
	path := filepath.Join(t.TempDir(), "credentials.json")
	store, err := OpenFileCredentialStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)

	oldToken, err := store.Enroll("device-01", now)
	if err != nil {
		t.Fatal(err)
	}
	newToken, err := store.Rotate("device-01", now.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if oldToken == newToken {
		t.Fatal("Rotate() returned the same token")
	}
	if _, err := store.Authenticate(oldToken); !errors.Is(err, ErrInvalidNodeCredential) {
		t.Fatalf("old token remains active after rotation: %v", err)
	}
	if got, err := store.Authenticate(newToken); err != nil || got != "device-01" {
		t.Fatalf("new token authentication = %q, %v", got, err)
	}
	infos, err := store.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(infos) != 1 || infos[0].Generation != 2 {
		t.Fatalf("credential metadata after rotation = %#v", infos)
	}
}

func TestFileCredentialStoreRevokePersistsAndBlocksReenrollment(t *testing.T) {
	path := filepath.Join(t.TempDir(), "credentials.json")
	store, err := OpenFileCredentialStore(path)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	token, err := store.Enroll("device-01", now)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Revoke("device-01", now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Authenticate(token); !errors.Is(err, ErrInvalidNodeCredential) {
		t.Fatalf("revoked token authenticated: %v", err)
	}
	if _, err := store.Rotate("device-01", now.Add(2*time.Minute)); err == nil {
		t.Fatal("Rotate() accepted a revoked credential")
	}
	if _, err := store.Enroll("device-01", now.Add(2*time.Minute)); err == nil {
		t.Fatal("Enroll() silently reused a revoked device ID")
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := OpenFileCredentialStore(path)
	if err != nil {
		t.Fatalf("reopen store: %v", err)
	}
	defer func() { _ = reopened.Close() }()
	if _, err := reopened.Authenticate(token); !errors.Is(err, ErrInvalidNodeCredential) {
		t.Fatalf("revoked token authenticated after restart: %v", err)
	}
	infos, err := reopened.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(infos) != 1 || infos[0].RevokedAt == nil {
		t.Fatalf("revocation metadata not persisted: %#v", infos)
	}
}

func TestFileCredentialStoreRejectsDuplicateEnrollmentAndMissingRotation(t *testing.T) {
	store, err := OpenFileCredentialStore(filepath.Join(t.TempDir(), "credentials.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	if _, err := store.Rotate("missing-device", now); err == nil {
		t.Fatal("Rotate() accepted an unknown device")
	}
	if err := store.Revoke("missing-device", now); err == nil {
		t.Fatal("Revoke() accepted an unknown device")
	}
	if _, err := store.Enroll("device-01", now); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Enroll("device-01", now.Add(time.Second)); err == nil {
		t.Fatal("Enroll() accepted an existing device ID")
	}
}

func TestFileCredentialStoreExclusiveLockAndRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "credentials.json")
	first, err := OpenFileCredentialStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := OpenFileCredentialStore(path); err == nil {
		_ = first.Close()
		t.Fatal("second store acquired the same lock")
	}
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	token, err := first.Enroll("device-01", now)
	if err != nil {
		t.Fatal(err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := OpenFileCredentialStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reopened.Close() }()
	if got, err := reopened.Authenticate(token); err != nil || got != "device-01" {
		t.Fatalf("credential after restart = %q, %v", got, err)
	}
}

func TestFileCredentialStoreRejectsCorruptStateAndSymlink(t *testing.T) {
	tests := []string{
		"{",
		"{\"schemaVersion\":\"signal.credential-store.v2\",\"credentials\":[]}",
		"{\"schemaVersion\":\"signal.credential-store.v1\",\"credentials\":null}",
		"{\"schemaVersion\":\"signal.credential-store.v1\",\"credentials\":[{\"deviceId\":\"device-01\",\"tokenHash\":\"short\",\"generation\":1,\"issuedAt\":\"2026-12-18T12:00:00Z\",\"revokedAt\":null}]}",
		"{\"schemaVersion\":\"signal.credential-store.v1\",\"credentials\":[{\"deviceId\":\"device-01\",\"tokenHash\":\"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa\",\"generation\":1,\"issuedAt\":\"2026-12-18T12:00:00Z\",\"revokedAt\":null},{\"deviceId\":\"device-02\",\"tokenHash\":\"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa\",\"generation\":1,\"issuedAt\":\"2026-12-18T12:00:00Z\",\"revokedAt\":null}]}",
	}
	for index, body := range tests {
		path := filepath.Join(t.TempDir(), "credentials.json")
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		store, err := OpenFileCredentialStore(path)
		if err == nil {
			_ = store.Close()
			t.Fatalf("OpenFileCredentialStore() accepted corrupt case %d", index)
		}
	}

	root := t.TempDir()
	target := filepath.Join(root, "target.json")
	if err := os.WriteFile(target, []byte("{\"schemaVersion\":\"signal.credential-store.v1\",\"credentials\":[]}"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link.json")
	if err := os.Symlink(target, link); err == nil {
		if store, err := OpenFileCredentialStore(link); err == nil {
			_ = store.Close()
			t.Fatal("OpenFileCredentialStore() accepted a symlink")
		}
	}
}

func TestFileCredentialStoreRejectsWorldWritableDirectoryOnUnix(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows permissions are enforced through filesystem ACLs")
	}
	dir := filepath.Join(t.TempDir(), "public")
	if err := os.Mkdir(dir, 0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o777); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenFileCredentialStore(filepath.Join(dir, "credentials.json")); err == nil {
		t.Fatal("OpenFileCredentialStore() accepted group/world-writable directory")
	}
}

func TestFileCredentialStoreConcurrentEnrollments(t *testing.T) {
	store, err := OpenFileCredentialStore(filepath.Join(t.TempDir(), "credentials.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)

	const workers = 16
	var wait sync.WaitGroup
	errs := make(chan error, workers)
	for index := 0; index < workers; index++ {
		wait.Add(1)
		go func(index int) {
			defer wait.Done()
			deviceID := fmt.Sprintf("device-%02d", index)
			if _, err := store.Enroll(deviceID, now.Add(time.Duration(index)*time.Second)); err != nil {
				errs <- err
			}
		}(index)
	}
	wait.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("concurrent Enroll() error = %v", err)
	}
	infos, err := store.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(infos) != workers {
		t.Fatalf("stored credentials = %d, want %d", len(infos), workers)
	}
}

func TestFileCredentialStoreCloseIsIdempotent(t *testing.T) {
	store, err := OpenFileCredentialStore(filepath.Join(t.TempDir(), "credentials.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := store.List(); err == nil {
		t.Fatal("List() succeeded after Close()")
	}
}

func TestFileCredentialStoreRejectsNonURLSafeDeviceIDs(t *testing.T) {
	store, err := OpenFileCredentialStore(filepath.Join(t.TempDir(), "credentials.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	for _, deviceID := range []string{"../other", "device/name", "device name", "-leading", "máquina"} {
		if _, err := store.Enroll(deviceID, now); err == nil {
			t.Errorf("Enroll() accepted unsafe device ID %q", deviceID)
		}
	}
}
