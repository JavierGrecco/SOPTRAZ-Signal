package relay

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	CredentialStoreSchemaV1 = "signal.credential-store.v1"
	MaxCredentialStoreBytes = 256 * 1024
	NodeCredentialBytes     = 32
)

var (
	ErrInvalidNodeCredential        = errors.New("invalid Node credential")
	ErrCredentialStoreUnavailable   = errors.New("Node credential store unavailable")
)

type credentialStateFile struct {
	SchemaVersion string             `json:"schemaVersion"`
	Credentials   []credentialRecord `json:"credentials"`
}

type credentialRecord struct {
	DeviceID   string     `json:"deviceId"`
	TokenHash  string     `json:"tokenHash"`
	Generation uint64     `json:"generation"`
	IssuedAt   time.Time  `json:"issuedAt"`
	RevokedAt  *time.Time `json:"revokedAt"`
}

// CredentialInfo is safe to display in administrative output. It never
// exposes the bearer token or its stored verifier.
type CredentialInfo struct {
	DeviceID   string     `json:"deviceId"`
	Generation uint64     `json:"generation"`
	IssuedAt   time.Time  `json:"issuedAt"`
	RevokedAt  *time.Time `json:"revokedAt"`
}

// FileCredentialStore stores only SHA-256 verifiers for 256-bit random
// credentials. The plaintext credential is returned once by Enroll/Rotate and
// is never written to disk by this package.
//
// The store supports one process only. A process-wide exclusive lock prevents
// accidental concurrent opens on one host; it is not a distributed lock.
type FileCredentialStore struct {
	mu          sync.Mutex
	path        string
	lockPath    string
	lockFile    *os.File
	credentials map[string]credentialRecord
	closed      bool
}

// OpenFileCredentialStore opens or creates a private, single-process
// credential registry. On Windows the parent directory must be protected by
// an ACL that grants access only to the Relay service account and admins.
func OpenFileCredentialStore(path string) (*FileCredentialStore, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("credential store path is required")
	}
	absolutePath, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolve credential store path: %w", err)
	}
	absolutePath = filepath.Clean(absolutePath)
	directory := filepath.Dir(absolutePath)
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return nil, fmt.Errorf("create credential store directory: %w", err)
	}
	dirInfo, err := os.Lstat(directory)
	if err != nil {
		return nil, fmt.Errorf("inspect credential store directory: %w", err)
	}
	if !dirInfo.IsDir() || dirInfo.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("credential store parent must be a real directory, not a symlink")
	}
	if runtime.GOOS != "windows" && dirInfo.Mode().Perm()&0o022 != 0 {
		return nil, errors.New("credential store directory must not be group- or world-writable")
	}

	lockPath := absolutePath + ".lock"
	lockFile, err := os.OpenFile(lockPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return nil, errors.New("credential store is locked; verify no Relay process is active before removing the lock file")
		}
		return nil, fmt.Errorf("create credential store lock: %w", err)
	}
	lockReady := false
	defer func() {
		if !lockReady {
			_ = lockFile.Close()
			_ = os.Remove(lockPath)
		}
	}()
	if err := lockFile.Chmod(0o600); err != nil {
		return nil, fmt.Errorf("secure credential store lock: %w", err)
	}
	if _, err := fmt.Fprintf(lockFile, "pid=%d\n", os.Getpid()); err != nil {
		return nil, fmt.Errorf("write credential store lock: %w", err)
	}
	if err := lockFile.Sync(); err != nil {
		return nil, fmt.Errorf("sync credential store lock: %w", err)
	}

	store := &FileCredentialStore{
		path:        absolutePath,
		lockPath:    lockPath,
		lockFile:    lockFile,
		credentials: make(map[string]credentialRecord, MaxRelayDevices),
	}
	if err := store.load(); err != nil {
		return nil, err
	}
	lockReady = true
	return store, nil
}

func (s *FileCredentialStore) load() error {
	info, err := os.Lstat(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("inspect credential store file: %w", err)
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("credential store path must be a regular file, not a symlink or special file")
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		if err := os.Chmod(s.path, 0o600); err != nil {
			return fmt.Errorf("secure credential store file permissions: %w", err)
		}
	}

	file, err := os.Open(s.path)
	if err != nil {
		return fmt.Errorf("open credential store file: %w", err)
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, MaxCredentialStoreBytes+1))
	if err != nil {
		return fmt.Errorf("read credential store file: %w", err)
	}
	if len(data) > MaxCredentialStoreBytes {
		return fmt.Errorf("credential store exceeds %d bytes", MaxCredentialStoreBytes)
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return errors.New("credential store file is empty")
	}

	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var state credentialStateFile
	if err := decoder.Decode(&state); err != nil {
		return fmt.Errorf("decode credential store: %w", err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err == nil {
			return errors.New("credential store contains multiple JSON values")
		}
		return fmt.Errorf("credential store has trailing data: %w", err)
	}
	if state.SchemaVersion != CredentialStoreSchemaV1 {
		return fmt.Errorf("unsupported credential store schemaVersion %q", state.SchemaVersion)
	}
	if state.Credentials == nil {
		return errors.New("credential store credentials must be an array")
	}
	if len(state.Credentials) > MaxRelayDevices {
		return fmt.Errorf("credential store exceeds %d devices", MaxRelayDevices)
	}
	seenHashes := make(map[string]string, len(state.Credentials))
	for index, record := range state.Credentials {
		if err := validateRelayDeviceID(record.DeviceID); err != nil {
			return err
		}
		if len(record.TokenHash) != sha256.Size*2 {
			return fmt.Errorf("credentials[%d].tokenHash has an invalid length", index)
		}
		decodedHash, err := hex.DecodeString(record.TokenHash)
		if err != nil || hex.EncodeToString(decodedHash) != record.TokenHash {
			return fmt.Errorf("credentials[%d].tokenHash is not canonical lowercase hexadecimal", index)
		}
		if previousDevice, exists := seenHashes[record.TokenHash]; exists {
			return fmt.Errorf("credentials for %q and %q share the same token verifier", previousDevice, record.DeviceID)
		}
		seenHashes[record.TokenHash] = record.DeviceID
		if record.Generation == 0 || record.IssuedAt.IsZero() {
			return fmt.Errorf("credentials[%d] has an invalid generation or issuedAt", index)
		}
		if record.RevokedAt != nil && record.RevokedAt.Before(record.IssuedAt) {
			return fmt.Errorf("credentials[%d].revokedAt precedes issuedAt", index)
		}
		if _, exists := s.credentials[record.DeviceID]; exists {
			return fmt.Errorf("credential store contains duplicate deviceId %q", record.DeviceID)
		}
		s.credentials[record.DeviceID] = record
	}
	return nil
}

// Enroll creates the first active credential for a device. The returned
// base64url token has 256 bits of entropy and must be delivered through a
// protected administrative channel; it is not recoverable after this call.
func (s *FileCredentialStore) Enroll(deviceID string, now time.Time) (string, error) {
	if s == nil {
		return "", errors.New("credential store is required")
	}
	if err := validateRelayDeviceID(deviceID); err != nil {
		return "", err
	}
	if now.IsZero() {
		return "", errors.New("credential issue time is required")
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return "", errors.New("credential store is closed")
	}
	if _, exists := s.credentials[deviceID]; exists {
		return "", errors.New("device already has a credential record; rotate or revoke it explicitly")
	}
	if len(s.credentials) >= MaxRelayDevices {
		return "", fmt.Errorf("credential store device limit of %d reached", MaxRelayDevices)
	}
	token, digest, err := newNodeCredential()
	if err != nil {
		return "", err
	}
	next := cloneCredentialMap(s.credentials)
	next[deviceID] = credentialRecord{
		DeviceID:   deviceID,
		TokenHash:  digest,
		Generation: 1,
		IssuedAt:   now.UTC(),
	}
	if err := s.persist(next); err != nil {
		return "", fmt.Errorf("persist enrolled credential: %w", err)
	}
	s.credentials = next
	return token, nil
}

// Rotate atomically replaces an active device token. The old token becomes
// invalid as soon as the new verifier is persisted.
func (s *FileCredentialStore) Rotate(deviceID string, now time.Time) (string, error) {
	if s == nil {
		return "", errors.New("credential store is required")
	}
	if err := requireBatchField("deviceId", deviceID, 128); err != nil {
		return "", err
	}
	if now.IsZero() {
		return "", errors.New("credential rotation time is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return "", errors.New("credential store is closed")
	}
	current, exists := s.credentials[deviceID]
	if !exists || current.RevokedAt != nil {
		return "", errors.New("device has no active credential to rotate")
	}
	if !now.After(current.IssuedAt) {
		return "", errors.New("credential rotation time must advance beyond issue time")
	}
	if current.Generation == ^uint64(0) {
		return "", errors.New("credential generation is exhausted")
	}
	token, digest, err := newNodeCredential()
	if err != nil {
		return "", err
	}
	next := cloneCredentialMap(s.credentials)
	next[deviceID] = credentialRecord{
		DeviceID:   deviceID,
		TokenHash:  digest,
		Generation: current.Generation + 1,
		IssuedAt:   now.UTC(),
	}
	if err := s.persist(next); err != nil {
		return "", fmt.Errorf("persist rotated credential: %w", err)
	}
	s.credentials = next
	return token, nil
}

// Revoke disables the active token. Revoked records remain as tombstones so
// device identifiers cannot be silently re-enrolled by an ordinary Enroll.
func (s *FileCredentialStore) Revoke(deviceID string, now time.Time) error {
	if s == nil {
		return errors.New("credential store is required")
	}
	if err := requireBatchField("deviceId", deviceID, 128); err != nil {
		return err
	}
	if now.IsZero() {
		return errors.New("credential revocation time is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return errors.New("credential store is closed")
	}
	current, exists := s.credentials[deviceID]
	if !exists || current.RevokedAt != nil {
		return errors.New("device has no active credential to revoke")
	}
	if now.Before(current.IssuedAt) {
		return errors.New("credential revocation time precedes issue time")
	}
	revokedAt := now.UTC()
	next := cloneCredentialMap(s.credentials)
	current.RevokedAt = &revokedAt
	next[deviceID] = current
	if err := s.persist(next); err != nil {
		return fmt.Errorf("persist revoked credential: %w", err)
	}
	s.credentials = next
	return nil
}

// Authenticate validates a token and returns its bound device ID. Every
// stored digest is compared in constant time; plaintext tokens are never kept
// in the store. Invalid, revoked and unknown credentials share one error.
// ValidateNodeCredentialToken checks the canonical encoding and 256-bit entropy shape
// of a bearer token without consulting a credential registry.
func ValidateNodeCredentialToken(token string) error {
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || len(raw) != NodeCredentialBytes || base64.RawURLEncoding.EncodeToString(raw) != token {
		return ErrInvalidNodeCredential
	}
	return nil
}

func (s *FileCredentialStore) Authenticate(token string) (string, error) {
	if s == nil {
		return "", ErrInvalidNodeCredential
	}
	if err := ValidateNodeCredentialToken(token); err != nil {
		return "", ErrInvalidNodeCredential
	}
	raw, _ := base64.RawURLEncoding.DecodeString(token)
	digest := sha256.Sum256(raw)

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return "", ErrInvalidNodeCredential
	}
	matchedDevice := ""
	for deviceID, record := range s.credentials {
		stored, decodeErr := hex.DecodeString(record.TokenHash)
		if decodeErr != nil {
			continue
		}
		equal := subtle.ConstantTimeCompare(digest[:], stored)
		active := 1
		if record.RevokedAt != nil {
			active = 0
		}
		if equal&active == 1 {
			matchedDevice = deviceID
		}
	}
	if matchedDevice == "" {
		return "", ErrInvalidNodeCredential
	}
	return matchedDevice, nil
}

// List returns sorted, non-secret administrative metadata.
func (s *FileCredentialStore) List() ([]CredentialInfo, error) {
	if s == nil {
		return nil, errors.New("credential store is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, errors.New("credential store is closed")
	}
	infos := make([]CredentialInfo, 0, len(s.credentials))
	for _, record := range s.credentials {
		infos = append(infos, CredentialInfo{
			DeviceID:   record.DeviceID,
			Generation: record.Generation,
			IssuedAt:   record.IssuedAt,
			RevokedAt:  cloneTime(record.RevokedAt),
		})
	}
	sort.Slice(infos, func(i, j int) bool {
		return infos[i].DeviceID < infos[j].DeviceID
	})
	return infos, nil
}

func (s *FileCredentialStore) persist(credentials map[string]credentialRecord) error {
	if len(credentials) > MaxRelayDevices {
		return fmt.Errorf("credential store exceeds %d devices", MaxRelayDevices)
	}
	records := make([]credentialRecord, 0, len(credentials))
	for _, record := range credentials {
		records = append(records, record)
	}
	sort.Slice(records, func(i, j int) bool {
		return records[i].DeviceID < records[j].DeviceID
	})
	payload, err := json.Marshal(credentialStateFile{
		SchemaVersion: CredentialStoreSchemaV1,
		Credentials:   records,
	})
	if err != nil {
		return fmt.Errorf("encode credential store: %w", err)
	}
	if len(payload) > MaxCredentialStoreBytes {
		return fmt.Errorf("credential store exceeds %d bytes", MaxCredentialStoreBytes)
	}

	temp, err := os.CreateTemp(filepath.Dir(s.path), ".signal-credentials-*.tmp")
	if err != nil {
		return fmt.Errorf("create credential store temporary file: %w", err)
	}
	tempPath := temp.Name()
	defer func() { _ = os.Remove(tempPath) }()
	if err := temp.Chmod(0o600); err != nil {
		_ = temp.Close()
		return fmt.Errorf("secure credential store temporary file: %w", err)
	}
	if _, err := temp.Write(payload); err != nil {
		_ = temp.Close()
		return fmt.Errorf("write credential store temporary file: %w", err)
	}
	if err := temp.Sync(); err != nil {
		_ = temp.Close()
		return fmt.Errorf("sync credential store temporary file: %w", err)
	}
	if err := temp.Close(); err != nil {
		return fmt.Errorf("close credential store temporary file: %w", err)
	}
	if err := os.Rename(tempPath, s.path); err != nil {
		return fmt.Errorf("replace credential store file: %w", err)
	}
	return nil
}

func (s *FileCredentialStore) Close() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	var closeErr error
	if s.lockFile != nil {
		closeErr = s.lockFile.Close()
	}
	removeErr := os.Remove(s.lockPath)
	if errors.Is(removeErr, os.ErrNotExist) {
		removeErr = nil
	}
	return errors.Join(closeErr, removeErr)
}

func newNodeCredential() (string, string, error) {
	raw := make([]byte, NodeCredentialBytes)
	if _, err := rand.Read(raw); err != nil {
		return "", "", fmt.Errorf("generate Node credential: %w", err)
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	digest := sha256.Sum256(raw)
	return token, hex.EncodeToString(digest[:]), nil
}

func cloneCredentialMap(source map[string]credentialRecord) map[string]credentialRecord {
	clone := make(map[string]credentialRecord, len(source)+1)
	for deviceID, record := range source {
		record.RevokedAt = cloneTime(record.RevokedAt)
		clone[deviceID] = record
	}
	return clone
}

func cloneTime(value *time.Time) *time.Time {
	if value == nil {
		return nil
	}
	copy := value.UTC()
	return &copy
}
