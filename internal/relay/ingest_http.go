package relay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"mime"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	DefaultRelayMaxConcurrent     = 32
	MaxRelayConcurrentRequests    = 256
	DefaultRelayRequestsPerMinute = 120.0
	MaxRelayRequestsPerMinute     = 60000.0
	DefaultRelayRequestBurst      = 20
	MaxRelayRequestBurst          = 1000
)

type NodeBatchAcceptor interface {
	Accept(NodeBatch, time.Time) error
}

// ContextNodeCredentialVerifier lets database-backed verifiers honor request
// cancellation while preserving the file store's existing interface.
type ContextNodeCredentialVerifier interface {
	AuthenticateContext(context.Context, string) (string, error)
}

// AuthenticatedNodeBatchAcceptor rechecks the bearer credential in the same
// transaction that commits replay and telemetry state.
type AuthenticatedNodeBatchAcceptor interface {
	AcceptAuthenticated(context.Context, string, string, NodeBatch, time.Time) error
}

type NodeIngestConfig struct {
	Verifier          NodeCredentialVerifier
	State             NodeBatchAcceptor
	Clock             func() time.Time
	MaxConcurrent     int
	RequestsPerMinute float64
	RequestBurst      int
}

type nodeRateBucket struct {
	tokens    float64
	updatedAt time.Time
}

type nodeIngestHandler struct {
	verifier      NodeCredentialVerifier
	state         NodeBatchAcceptor
	clock         func() time.Time
	semaphore     chan struct{}
	ratePerSecond float64
	rateBurst     float64

	rateMu  sync.Mutex
	buckets map[string]nodeRateBucket
}

type ingestError struct {
	Error string `json:"error"`
}

type ingestAcknowledgement struct {
	OK       bool      `json:"ok"`
	DeviceID string    `json:"deviceId"`
	Sequence uint64    `json:"sequence"`
	LastSeen time.Time `json:"lastSeen"`
}

// NewNodeIngestHandler creates a TLS-only bounded Node ingestion handler.
// The handler authenticates bearer tokens before reading request bodies and
// commits replay position and observations through one NodeBatchAcceptor call.
func NewNodeIngestHandler(config NodeIngestConfig) (http.Handler, error) {
	if config.Verifier == nil {
		return nil, errors.New("Node credential verifier is required")
	}
	if config.State == nil {
		return nil, errors.New("Relay state store is required")
	}
	if config.MaxConcurrent < 0 || config.MaxConcurrent > MaxRelayConcurrentRequests {
		return nil, fmt.Errorf("maxConcurrent must be between 0 and %d", MaxRelayConcurrentRequests)
	}
	if math.IsNaN(config.RequestsPerMinute) || math.IsInf(config.RequestsPerMinute, 0) ||
		config.RequestsPerMinute < 0 || config.RequestsPerMinute > MaxRelayRequestsPerMinute {
		return nil, fmt.Errorf("requestsPerMinute must be between 0 and %.0f", MaxRelayRequestsPerMinute)
	}
	if config.RequestBurst < 0 || config.RequestBurst > MaxRelayRequestBurst {
		return nil, fmt.Errorf("requestBurst must be between 0 and %d", MaxRelayRequestBurst)
	}
	if config.MaxConcurrent == 0 {
		config.MaxConcurrent = DefaultRelayMaxConcurrent
	}
	if config.RequestsPerMinute == 0 {
		config.RequestsPerMinute = DefaultRelayRequestsPerMinute
	}
	if config.RequestBurst == 0 {
		config.RequestBurst = DefaultRelayRequestBurst
	}
	if config.Clock == nil {
		config.Clock = time.Now
	}
	return &nodeIngestHandler{
		verifier:      config.Verifier,
		state:         config.State,
		clock:         config.Clock,
		semaphore:     make(chan struct{}, config.MaxConcurrent),
		ratePerSecond: config.RequestsPerMinute / 60,
		rateBurst:     float64(config.RequestBurst),
		buckets:       make(map[string]nodeRateBucket, MaxRelayDevices),
	}, nil
}

func (h *nodeIngestHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.TLS == nil {
		writeIngestError(w, http.StatusUpgradeRequired, "TLS is required")
		return
	}
	if r.Method == http.MethodGet {
		pathDeviceID, ok := nodeHistoryDeviceIDFromPath(r.URL.Path)
		if ok {
			h.serveNodeHistory(w, r, pathDeviceID)
			return
		}
		if _, ok := nodeDeviceIDFromPath(r.URL.Path); ok {
			w.Header().Set("Allow", http.MethodPost)
			writeIngestError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		writeIngestError(w, http.StatusNotFound, "route not found")
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "GET, POST")
		writeIngestError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	pathDeviceID, ok := nodeDeviceIDFromPath(r.URL.Path)
	if !ok {
		writeIngestError(w, http.StatusNotFound, "route not found")
		return
	}
	token, ok := bearerToken(r.Header)
	if !ok {
		w.Header().Set("WWW-Authenticate", `Bearer realm="signal-relay"`)
		writeIngestError(w, http.StatusUnauthorized, "invalid Node credential")
		return
	}

	select {
	case h.semaphore <- struct{}{}:
		defer func() { <-h.semaphore }()
	default:
		writeIngestError(w, http.StatusServiceUnavailable, "Relay is busy")
		return
	}

	var authenticatedDeviceID string
	var err error
	if verifier, ok := h.verifier.(ContextNodeCredentialVerifier); ok {
		authenticatedDeviceID, err = verifier.AuthenticateContext(r.Context(), token)
	} else {
		authenticatedDeviceID, err = h.verifier.Authenticate(token)
	}
	if err != nil {
		if errors.Is(err, ErrCredentialStoreUnavailable) {
			writeIngestError(w, http.StatusServiceUnavailable, "Relay credential service is unavailable")
			return
		}
		w.Header().Set("WWW-Authenticate", `Bearer realm="signal-relay"`)
		writeIngestError(w, http.StatusUnauthorized, "invalid Node credential")
		return
	}
	if authenticatedDeviceID != pathDeviceID {
		writeIngestError(w, http.StatusForbidden, "credential is not authorized for this device")
		return
	}

	now := h.clock().UTC()
	if !h.allowRequest(authenticatedDeviceID, now) {
		w.Header().Set("Retry-After", "1")
		writeIngestError(w, http.StatusTooManyRequests, "Node request rate limit exceeded")
		return
	}

	if r.ContentLength > MaxNodeBatchBytes {
		writeIngestError(w, http.StatusRequestEntityTooLarge, "Node batch exceeds the request size limit")
		return
	}
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		writeIngestError(w, http.StatusUnsupportedMediaType, "Content-Type must be application/json")
		return
	}

	body := http.MaxBytesReader(w, r.Body, MaxNodeBatchBytes)
	batch, err := DecodeNodeBatch(body)
	if err != nil {
		var maxBytesError *http.MaxBytesError
		if errors.As(err, &maxBytesError) {
			writeIngestError(w, http.StatusRequestEntityTooLarge, "Node batch exceeds the request size limit")
			return
		}
		writeIngestError(w, http.StatusBadRequest, "invalid Node batch")
		return
	}
	if err := ValidateAuthorizedNodeBatch(authenticatedDeviceID, pathDeviceID, batch, now); err != nil {
		if errors.Is(err, ErrNodeIdentityMismatch) {
			writeIngestError(w, http.StatusForbidden, "credential and batch device identities do not match")
			return
		}
		writeIngestError(w, http.StatusBadRequest, "Node batch failed validation")
		return
	}

	var acceptErr error
	if acceptor, ok := h.state.(AuthenticatedNodeBatchAcceptor); ok {
		acceptErr = acceptor.AcceptAuthenticated(r.Context(), token, authenticatedDeviceID, batch, now)
	} else {
		acceptErr = h.state.Accept(batch, now)
	}
	if acceptErr != nil {
		err := acceptErr
		switch {
		case errors.Is(err, ErrInvalidNodeCredential):
			w.Header().Set("WWW-Authenticate", `Bearer realm="signal-relay"`)
			writeIngestError(w, http.StatusUnauthorized, "invalid Node credential")
			return
		case errors.Is(err, ErrTenantInactive):
			writeIngestError(w, http.StatusForbidden, "tenant is not active")
		case errors.Is(err, ErrReplayRejected):
			writeIngestError(w, http.StatusConflict, "Node batch sequence was replayed or regressed")
		case errors.Is(err, ErrDuplicateMetricIdentity):
			writeIngestError(w, http.StatusBadRequest, "Node batch contains duplicate metric identities")
		case errors.Is(err, ErrNodeStateCapacity):
			writeIngestError(w, http.StatusConflict, "Relay node state capacity exceeded")
		case errors.Is(err, ErrRelayStatePersistence):
			writeIngestError(w, http.StatusServiceUnavailable, "Relay could not persist Node state")
		default:
			writeIngestError(w, http.StatusServiceUnavailable, "Relay could not accept Node state")
		}
		return
	}

	writeIngestJSON(w, http.StatusOK, ingestAcknowledgement{
		OK:       true,
		DeviceID: authenticatedDeviceID,
		Sequence: batch.Sequence,
		LastSeen: now,
	})
}

func (h *nodeIngestHandler) serveNodeHistory(w http.ResponseWriter, r *http.Request, pathDeviceID string) {
	querier, ok := h.state.(NodeHistoryQuerier)
	if !ok {
		writeIngestError(w, http.StatusNotImplemented, "Node history is not available with this Relay storage backend")
		return
	}
	query, err := parseNodeHistoryQuery(r.URL.Query(), pathDeviceID)
	if err != nil {
		writeIngestError(w, http.StatusBadRequest, "invalid Node history query")
		return
	}
	token, ok := bearerToken(r.Header)
	if !ok {
		w.Header().Set("WWW-Authenticate", `Bearer realm="signal-relay"`)
		writeIngestError(w, http.StatusUnauthorized, "invalid Node credential")
		return
	}

	select {
	case h.semaphore <- struct{}{}:
		defer func() { <-h.semaphore }()
	default:
		writeIngestError(w, http.StatusServiceUnavailable, "Relay is busy")
		return
	}

	var authenticatedDeviceID string
	if verifier, ok := h.verifier.(ContextNodeCredentialVerifier); ok {
		authenticatedDeviceID, err = verifier.AuthenticateContext(r.Context(), token)
	} else {
		authenticatedDeviceID, err = h.verifier.Authenticate(token)
	}
	if err != nil {
		if errors.Is(err, ErrCredentialStoreUnavailable) {
			writeIngestError(w, http.StatusServiceUnavailable, "Relay credential service is unavailable")
			return
		}
		w.Header().Set("WWW-Authenticate", `Bearer realm="signal-relay"`)
		writeIngestError(w, http.StatusUnauthorized, "invalid Node credential")
		return
	}
	if authenticatedDeviceID != pathDeviceID {
		writeIngestError(w, http.StatusForbidden, "credential is not authorized for this device")
		return
	}
	now := h.clock().UTC()
	if !h.allowRequest(authenticatedDeviceID, now) {
		w.Header().Set("Retry-After", "1")
		writeIngestError(w, http.StatusTooManyRequests, "Node request rate limit exceeded")
		return
	}

	page, err := querier.QueryNodeHistoryContext(r.Context(), token, authenticatedDeviceID, query)
	if err != nil {
		switch {
		case errors.Is(err, ErrInvalidNodeCredential):
			w.Header().Set("WWW-Authenticate", `Bearer realm="signal-relay"`)
			writeIngestError(w, http.StatusUnauthorized, "invalid Node credential")
		case errors.Is(err, ErrNodeIdentityMismatch):
			writeIngestError(w, http.StatusForbidden, "credential is not authorized for this device")
		case errors.Is(err, ErrInvalidNodeHistoryQuery):
			writeIngestError(w, http.StatusBadRequest, "invalid Node history query")
		case errors.Is(err, ErrNodeHistoryDisabled):
			writeIngestError(w, http.StatusForbidden, "Node history is disabled by tenant policy")
		case errors.Is(err, ErrTenantInactive):
			writeIngestError(w, http.StatusForbidden, "tenant is not active")
		case errors.Is(err, ErrNodeHistoryOutsideRetention):
			writeIngestError(w, http.StatusBadRequest, "requested history range is outside tenant retention")
		case errors.Is(err, ErrCredentialStoreUnavailable), errors.Is(err, ErrRelayStatePersistence):
			writeIngestError(w, http.StatusServiceUnavailable, "Relay history service is unavailable")
		default:
			writeIngestError(w, http.StatusServiceUnavailable, "Relay history service is unavailable")
		}
		return
	}
	writeIngestJSON(w, http.StatusOK, page)
}

func nodeDeviceIDFromPath(path string) (string, bool) {
	segments := strings.Split(path, "/")
	if len(segments) != 5 || segments[0] != "" ||
		segments[1] != "v1" || segments[2] != "nodes" ||
		segments[4] != "observations" || strings.TrimSpace(segments[3]) == "" {
		return "", false
	}
	return segments[3], true
}

func bearerToken(header http.Header) (string, bool) {
	values := header.Values("Authorization")
	if len(values) != 1 {
		return "", false
	}
	parts := strings.Fields(values[0])
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") || parts[1] == "" {
		return "", false
	}
	return parts[1], true
}

func (h *nodeIngestHandler) allowRequest(deviceID string, now time.Time) bool {
	h.rateMu.Lock()
	defer h.rateMu.Unlock()

	bucket, exists := h.buckets[deviceID]
	if !exists {
		if len(h.buckets) >= MaxRelayDevices {
			return false
		}
		bucket = nodeRateBucket{
			tokens:    h.rateBurst,
			updatedAt: now,
		}
	} else {
		elapsed := now.Sub(bucket.updatedAt).Seconds()
		if elapsed < 0 {
			elapsed = 0
		}
		bucket.tokens = math.Min(h.rateBurst, bucket.tokens+elapsed*h.ratePerSecond)
		bucket.updatedAt = now
	}
	if bucket.tokens < 1 {
		h.buckets[deviceID] = bucket
		return false
	}
	bucket.tokens--
	h.buckets[deviceID] = bucket
	return true
}

func writeIngestError(w http.ResponseWriter, status int, message string) {
	writeIngestJSON(w, status, ingestError{Error: message})
}

func writeIngestJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
