package relay

import "errors"

var (
	ErrReplayRejected          = errors.New("Node replay position rejected")
	ErrDuplicateMetricIdentity = errors.New("duplicate metric identity")
	ErrNodeStateCapacity       = errors.New("Relay node state capacity exceeded")
	ErrRelayStatePersistence   = errors.New("Relay state persistence failed")
	ErrTenantInactive          = errors.New("tenant is not active")
	ErrTeamInactive            = errors.New("team is not active")
)
