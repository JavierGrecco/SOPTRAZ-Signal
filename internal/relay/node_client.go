package relay

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/JavierGrecco/SOPTRAZ-Signal/internal/model"
)

const (
	DefaultNodeRelayClientTimeout = 10 * time.Second
	MaxNodeRelayCABundleBytes     = 1 << 20
	MaxNodeRelayResponseBytes     = 16 << 10
)

var nodeRelayRetryDelays = [...]time.Duration{
	200 * time.Millisecond,
	500 * time.Millisecond,
	time.Second,
}

type NodeRelayClientConfig struct {
	Endpoint    string
	DeviceID    string
	BearerToken string
	CABundle    string
	Clock       func() time.Time
}

// NodeRelayClient sends one bounded observation snapshot at a time over
// verified HTTPS. It owns a random session and increasing sequence, and
// advances its local sequence only after a valid Relay acknowledgement.
type NodeRelayClient struct {
	deviceID  string
	token     string
	endpoint  *url.URL
	http      *http.Client
	clock     func() time.Time
	sessionID string
	sequence  uint64
	lastSent  time.Time
	mu        sync.Mutex
}

type nodeRelayAcknowledgement struct {
	OK       bool      `json:"ok"`
	DeviceID string    `json:"deviceId"`
	Sequence uint64    `json:"sequence"`
	LastSeen time.Time `json:"lastSeen"`
}

func NewNodeRelayClient(config NodeRelayClientConfig) (*NodeRelayClient, error) {
	if err := validateRelayDeviceID(config.DeviceID); err != nil {
		return nil, err
	}
	if err := ValidateNodeCredentialToken(config.BearerToken); err != nil {
		return nil, ErrInvalidNodeCredential
	}
	endpoint, err := url.Parse(config.Endpoint)
	if err != nil {
		return nil, fmt.Errorf("parse Relay endpoint: %w", err)
	}
	if endpoint.Scheme != "https" || endpoint.Host == "" ||
		endpoint.User != nil || endpoint.RawQuery != "" || endpoint.ForceQuery || endpoint.Fragment != "" ||
		(endpoint.Path != "" && endpoint.Path != "/") || endpoint.RawPath != "" {
		return nil, errors.New("Relay endpoint must be an origin-only HTTPS URL without credentials, path, query or fragment")
	}
	if endpoint.Hostname() == "" {
		return nil, errors.New("Relay endpoint must include a host")
	}
	if _, err := strconv.Atoi(endpoint.Port()); endpoint.Port() != "" && err != nil {
		return nil, errors.New("Relay endpoint port is invalid")
	}

	roots, err := x509.SystemCertPool()
	if err != nil {
		return nil, fmt.Errorf("load system certificate roots: %w", err)
	}
	if roots == nil {
		roots = x509.NewCertPool()
	}
	if strings.TrimSpace(config.CABundle) != "" {
		if err := appendNodeRelayCABundle(roots, config.CABundle); err != nil {
			return nil, err
		}
	}

	transport := &http.Transport{
		Proxy:                 nil,
		DialContext:           (&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          4,
		MaxIdleConnsPerHost:   2,
		IdleConnTimeout:       30 * time.Second,
		TLSHandshakeTimeout:   5 * time.Second,
		ResponseHeaderTimeout: 5 * time.Second,
		ExpectContinueTimeout: time.Second,
		TLSClientConfig: &tls.Config{
			MinVersion: tls.VersionTLS12,
			RootCAs:    roots,
		},
	}
	client := &http.Client{
		Transport: transport,
		Timeout:   DefaultNodeRelayClientTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	clock := config.Clock
	if clock == nil {
		clock = time.Now
	}
	sessionID, err := newNodeRelaySessionID()
	if err != nil {
		transport.CloseIdleConnections()
		return nil, err
	}
	return &NodeRelayClient{
		deviceID:  config.DeviceID,
		token:     config.BearerToken,
		endpoint:  endpoint,
		http:      client,
		clock:     clock,
		sessionID: sessionID,
		sequence:  1,
	}, nil
}

func appendNodeRelayCABundle(roots *x509.CertPool, path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("inspect Relay CA bundle: %w", err)
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("Relay CA bundle must be a regular file, not a symlink")
	}
	if info.Size() > MaxNodeRelayCABundleBytes {
		return fmt.Errorf("Relay CA bundle exceeds %d bytes", MaxNodeRelayCABundleBytes)
	}
	file, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("open Relay CA bundle: %w", err)
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, MaxNodeRelayCABundleBytes+1))
	if err != nil {
		return fmt.Errorf("read Relay CA bundle: %w", err)
	}
	if len(data) > MaxNodeRelayCABundleBytes {
		return fmt.Errorf("Relay CA bundle exceeds %d bytes", MaxNodeRelayCABundleBytes)
	}
	if !roots.AppendCertsFromPEM(data) {
		return errors.New("Relay CA bundle contains no valid PEM certificates")
	}
	return nil
}

func newNodeRelaySessionID() (string, error) {
	raw := make([]byte, 24)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("generate Node Relay session ID: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

// Send posts one self-contained observation snapshot. Network errors and
// transient 429/502/503/504 responses receive a small bounded retry schedule.
// A 409 triggers one fresh session/sequence-1 attempt to recover from an
// ambiguous previous acknowledgement or a Node process restart.
func (c *NodeRelayClient) Send(ctx context.Context, observations []model.Observation) error {
	if c == nil || c.http == nil {
		return errors.New("Node Relay client is not configured")
	}
	if ctx == nil {
		return errors.New("Node Relay send context is required")
	}
	if len(observations) == 0 || len(observations) > MaxNodeBatchObservations {
		return fmt.Errorf("Node Relay snapshot must contain between 1 and %d observations", MaxNodeBatchObservations)
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	batch, err := c.newBatch(observations, time.Time{})
	if err != nil {
		return err
	}

	retriedSession := false
	retryCount := 0
	for {
		status, acknowledgement, retryAfter, requestErr := c.postBatch(ctx, batch)
		if requestErr == nil && status == http.StatusOK {
			if !acknowledgement.OK ||
				acknowledgement.DeviceID != c.deviceID ||
				acknowledgement.Sequence != batch.Sequence ||
				acknowledgement.LastSeen.IsZero() {
				return errors.New("Relay returned an invalid Node batch acknowledgement")
			}
			c.lastSent = batch.SentAt
			if batch.Sequence == ^uint64(0) {
				c.sequence = 0
			} else {
				c.sequence = batch.Sequence + 1
			}
			return nil
		}

		if requestErr == nil && status == http.StatusConflict && !retriedSession {
			sessionID, err := newNodeRelaySessionID()
			if err != nil {
				return err
			}
			c.sessionID = sessionID
			c.sequence = 1
			batch, err = c.newBatch(observations, batch.SentAt)
			if err != nil {
				return err
			}
			retriedSession = true
			continue
		}

		if requestErr != nil || status == http.StatusTooManyRequests ||
			status == http.StatusBadGateway || status == http.StatusServiceUnavailable ||
			status == http.StatusGatewayTimeout {
			if retryCount < len(nodeRelayRetryDelays) {
				delay := nodeRelayRetryDelays[retryCount]
				if retryAfter > 0 {
					delay = retryAfter
				}
				retryCount++
				if err := waitNodeRelayRetry(ctx, delay); err != nil {
					return err
				}
				continue
			}
		}

		if requestErr != nil {
			return fmt.Errorf("Node Relay request failed: %w", requestErr)
		}
		return fmt.Errorf("Relay rejected Node batch with HTTP status %d", status)
	}
}

func (c *NodeRelayClient) newBatch(observations []model.Observation, strictlyAfter time.Time) (NodeBatch, error) {
	if c.sequence == 0 {
		sessionID, err := newNodeRelaySessionID()
		if err != nil {
			return NodeBatch{}, err
		}
		c.sessionID = sessionID
		c.sequence = 1
	}
	now := c.clock().UTC()
	if now.IsZero() {
		return NodeBatch{}, errors.New("Node Relay client clock returned a zero time")
	}
	minimum := c.lastSent
	if strictlyAfter.After(minimum) {
		minimum = strictlyAfter
	}
	if !minimum.IsZero() && !now.After(minimum) {
		now = minimum.Add(time.Millisecond)
	}
	copyOfObservations := cloneRelayObservations(observations)
	batch := NodeBatch{
		SchemaVersion: NodeBatchSchemaV1,
		DeviceID:      c.deviceID,
		SessionID:     c.sessionID,
		Sequence:      c.sequence,
		SentAt:        now,
		Observations:  copyOfObservations,
	}
	if err := batch.Validate(); err != nil {
		return NodeBatch{}, fmt.Errorf("validate Node Relay snapshot: %w", err)
	}
	if err := batch.ValidateFreshness(now); err != nil {
		return NodeBatch{}, err
	}
	return batch, nil
}

func (c *NodeRelayClient) postBatch(ctx context.Context, batch NodeBatch) (int, nodeRelayAcknowledgement, time.Duration, error) {
	body, err := json.Marshal(batch)
	if err != nil {
		return 0, nodeRelayAcknowledgement{}, 0, fmt.Errorf("encode Node batch: %w", err)
	}
	if len(body) > MaxNodeBatchBytes {
		return 0, nodeRelayAcknowledgement{}, 0, fmt.Errorf("Node batch exceeds %d bytes", MaxNodeBatchBytes)
	}

	target := *c.endpoint
	target.Path = "/v1/nodes/" + batch.DeviceID + "/observations"
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, target.String(), bytes.NewReader(body))
	if err != nil {
		return 0, nodeRelayAcknowledgement{}, 0, fmt.Errorf("create Node Relay request: %w", err)
	}
	request.Header.Set("Authorization", "Bearer "+c.token)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json")

	response, err := c.http.Do(request)
	if err != nil {
		return 0, nodeRelayAcknowledgement{}, 0, err
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		retryAfter := parseNodeRelayRetryAfter(response.Header.Get("Retry-After"), c.clock())
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
		return response.StatusCode, nodeRelayAcknowledgement{}, retryAfter, nil
	}

	responseBody, err := io.ReadAll(io.LimitReader(response.Body, MaxNodeRelayResponseBytes+1))
	if err != nil {
		return response.StatusCode, nodeRelayAcknowledgement{}, 0, fmt.Errorf("read Relay acknowledgement: %w", err)
	}
	if len(responseBody) > MaxNodeRelayResponseBytes {
		return response.StatusCode, nodeRelayAcknowledgement{}, 0, errors.New("Relay acknowledgement exceeds the response size limit")
	}
	decoder := json.NewDecoder(bytes.NewReader(responseBody))
	decoder.DisallowUnknownFields()
	var acknowledgement nodeRelayAcknowledgement
	if err := decoder.Decode(&acknowledgement); err != nil {
		return response.StatusCode, nodeRelayAcknowledgement{}, 0, fmt.Errorf("decode Relay acknowledgement: %w", err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err == nil {
			return response.StatusCode, nodeRelayAcknowledgement{}, 0, errors.New("Relay acknowledgement contains multiple JSON values")
		}
		return response.StatusCode, nodeRelayAcknowledgement{}, 0, fmt.Errorf("Relay acknowledgement has trailing data: %w", err)
	}
	return response.StatusCode, acknowledgement, 0, nil
}

func parseNodeRelayRetryAfter(value string, now time.Time) time.Duration {
	if seconds, err := strconv.Atoi(strings.TrimSpace(value)); err == nil && seconds > 0 {
		if seconds >= 10 {
			return 10 * time.Second
		}
		return time.Duration(seconds) * time.Second
	}
	if retryAt, err := http.ParseTime(value); err == nil {
		if now.IsZero() {
			now = time.Now()
		}
		delay := retryAt.Sub(now)
		if delay > 10*time.Second {
			return 10 * time.Second
		}
		if delay > 0 {
			return delay
		}
	}
	return 0
}

func waitNodeRelayRetry(ctx context.Context, delay time.Duration) error {
	if delay <= 0 {
		return nil
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func cloneRelayObservations(observations []model.Observation) []model.Observation {
	clone := make([]model.Observation, len(observations))
	for index, observation := range observations {
		observation.Metric.Value = append(json.RawMessage(nil), observation.Metric.Value...)
		observation.Limitations = append([]string(nil), observation.Limitations...)
		if observation.Window != nil {
			window := *observation.Window
			observation.Window = &window
		}
		clone[index] = observation
	}
	return clone
}

// CloseIdleConnections releases keep-alive connections without invalidating
// the client. Call it when the Node process is shutting down.
func (c *NodeRelayClient) CloseIdleConnections() {
	if c == nil || c.http == nil {
		return
	}
	c.http.CloseIdleConnections()
}
