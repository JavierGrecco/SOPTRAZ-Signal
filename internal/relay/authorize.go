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

// AuthorizeNodeBatch binds a valid bearer credential to both the URL device ID
// and the NodeBatch identity, then validates batch semantics and freshness.
// An HTTP handler must enforce the body-size cap before decoding and must call
// this function before replay-state or fleet-state mutation.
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
	if strings.TrimSpace(pathDeviceID) == "" || len(pathDeviceID) > 128 {
		return "", ErrNodeIdentityMismatch
	}
	authenticatedDeviceID, err := verifier.Authenticate(token)
	if err != nil {
		return "", ErrInvalidNodeCredential
	}
	if authenticatedDeviceID != pathDeviceID || batch.DeviceID != authenticatedDeviceID {
		return "", ErrNodeIdentityMismatch
	}
	if err := batch.Validate(); err != nil {
		return "", fmt.Errorf("validate authorized Node batch: %w", err)
	}
	if err := batch.ValidateFreshness(now); err != nil {
		return "", fmt.Errorf("validate authorized Node batch freshness: %w", err)
	}
	return authenticatedDeviceID, nil
}
