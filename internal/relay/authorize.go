package relay

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

var ErrNodeIdentityMismatch = errors.New("authenticated Node identity does not match request")

// NodeCredentialVerifier is implemented by the local credential store and can
// later be supplied by a transactional credential backend.
type NodeCredentialVerifier interface {
	Authenticate(token string) (string, error)
}

// ValidateAuthorizedNodeBatch binds an already verified credential identity
// to the URL device ID and batch device ID, then validates semantics/freshness.
// An HTTP handler must call this after successful credential verification.
func ValidateAuthorizedNodeBatch(
	authenticatedDeviceID string,
	pathDeviceID string,
	batch NodeBatch,
	now time.Time,
) error {
	if strings.TrimSpace(authenticatedDeviceID) == "" {
		return ErrInvalidNodeCredential
	}
	if strings.TrimSpace(pathDeviceID) == "" || len(pathDeviceID) > 128 ||
		authenticatedDeviceID != pathDeviceID || batch.DeviceID != authenticatedDeviceID {
		return ErrNodeIdentityMismatch
	}
	if err := batch.Validate(); err != nil {
		return fmt.Errorf("validate authorized Node batch: %w", err)
	}
	if err := batch.ValidateFreshness(now); err != nil {
		return fmt.Errorf("validate authorized Node batch freshness: %w", err)
	}
	return nil
}

// AuthorizeNodeBatch verifies the bearer credential, binds its device identity
// to the URL and batch envelope, and validates the batch before state mutation.
func AuthorizeNodeBatch(
	verifier NodeCredentialVerifier,
	token string,
	pathDeviceID string,
	batch NodeBatch,
	now time.Time,
) (string, error) {
	if verifier == nil {
		return "", errors.New("Node credential verifier is required")
	}
	authenticatedDeviceID, err := verifier.Authenticate(token)
	if err != nil {
		return "", ErrInvalidNodeCredential
	}
	if err := ValidateAuthorizedNodeBatch(authenticatedDeviceID, pathDeviceID, batch, now); err != nil {
		return "", err
	}
	return authenticatedDeviceID, nil
}
