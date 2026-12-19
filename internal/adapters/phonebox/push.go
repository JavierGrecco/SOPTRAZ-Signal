package phonebox

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/JavierGrecco/SOPTRAZ-Signal/internal/model"
)

const (
	FleetPushKey              = "soptraz.signal.fleet"
	DefaultFleetPushTTL       = 90 * time.Second
	MaxFleetPushPayloadBytes  = 64 * 1024
	MaxFleetPushResponseBytes = 32 * 1024
)

type pushResponse struct {
	OK      bool   `json:"ok"`
	Key     string `json:"key"`
	Version int64  `json:"version"`
}

// PushFleet publishes one validated, bounded fleet summary to the local
// PhoneBox Agent. Production Clients are loopback-only; this method never
// sends a PhoneBox webhook token or any other credential.
func (c *Client) PushFleet(ctx context.Context, summary model.FleetSummary) error {
	if c == nil || c.httpClient == nil || strings.TrimSpace(c.baseURL) == "" {
		return errors.New("PhoneBox client is not configured")
	}
	if ctx == nil {
		return errors.New("request context is required")
	}
	if err := summary.Validate(); err != nil {
		return fmt.Errorf("validate fleet summary: %w", err)
	}
	payload, err := json.Marshal(summary)
	if err != nil {
		return fmt.Errorf("encode fleet summary: %w", err)
	}
	if len(payload) > MaxFleetPushPayloadBytes {
		return fmt.Errorf("fleet summary exceeds PhoneBox push limit of %d bytes", MaxFleetPushPayloadBytes)
	}

	query := url.Values{}
	query.Set("ttl", strconv.Itoa(int(DefaultFleetPushTTL/time.Second)))
	endpoint := c.baseURL + "/api/push/" + FleetPushKey + "?" + query.Encode()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return fmt.Errorf("create PhoneBox push request: %w", err)
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Content-Type", "application/json")

	response, err := c.httpClient.Do(request)
	if err != nil {
		return fmt.Errorf("send fleet summary to local PhoneBox: %w", err)
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("PhoneBox push returned HTTP %d", response.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(response.Body, MaxFleetPushResponseBytes+1))
	if err != nil {
		return fmt.Errorf("read PhoneBox push response: %w", err)
	}
	if len(body) > MaxFleetPushResponseBytes {
		return fmt.Errorf("PhoneBox push response exceeds %d bytes", MaxFleetPushResponseBytes)
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	var acknowledgement pushResponse
	if err := decoder.Decode(&acknowledgement); err != nil {
		return fmt.Errorf("decode PhoneBox push response: %w", err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err == nil {
			return errors.New("PhoneBox push response contains multiple JSON values")
		}
		return fmt.Errorf("PhoneBox push response has trailing data: %w", err)
	}
	if !acknowledgement.OK || acknowledgement.Key != FleetPushKey || acknowledgement.Version < 1 {
		return errors.New("PhoneBox did not acknowledge the expected fleet push")
	}
	return nil
}
