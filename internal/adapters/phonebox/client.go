package phonebox

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/JavierGrecco/SOPTRAZ-Signal/internal/model"
)

const (
	DefaultAgentPort            = 8765
	InitialPinnedAgentVersion   = "0.11.7"
	SourceReviewedAgentVersion = "0.11.8"
	MaxInfoResponseBytes        = 32 * 1024
	MaxStateResponseBytes       = 256 * 1024
)

// PhoneBox 0.11.7 is the initial inspected contract. In 0.11.8 the PC sample
// fields used below are unchanged; an optional battery field was added and is
// ignored by this allow-list parser. 0.11.8's LocalPeer check is unchanged on
// macOS; Windows/Linux callers must run as the same OS account as the Agent.
// Both versions remain pending live integration certification.
var supportedAgentVersions = map[string]struct{}{
	InitialPinnedAgentVersion:  {},
	SourceReviewedAgentVersion: {},
}

// PhoneBox Agent mirrors AgentEndpoint.Valid: these ports are in the Fetch
// Standard's browser bad-port list and cannot serve the settings page.
var browserBlockedAgentPorts = map[int]struct{}{
	1719: {}, 1720: {}, 1723: {}, 2049: {}, 3659: {}, 4045: {}, 4190: {},
	5060: {}, 5061: {}, 6000: {}, 6566: {}, 6665: {}, 6666: {}, 6667: {},
	6668: {}, 6669: {}, 6679: {}, 6697: {}, 10080: {},
}

func validAgentPort(port int) bool {
	if port < 1024 || port > 65535 {
		return false
	}
	_, blocked := browserBlockedAgentPorts[port]
	return !blocked
}

// Client reads only the version from /api/info and the allow-listed pc subtree
// plus frame metadata from /api/state. It never reads PhoneBox credentials.
type Client struct {
	baseURL           string
	supportedVersions map[string]struct{}
	httpClient        *http.Client
	now               func() time.Time
}

type Snapshot struct {
	AgentVersion string
	FrameAt      time.Time
	CollectedAt  time.Time
	PC           PCSnapshot
}

type PCSnapshot struct {
	Seq        int64    `json:"seq"`
	RunID      string   `json:"runId"`
	CPU        *float64 `json:"cpu"`
	CPUTemp    *float64 `json:"cpuTemp"`
	RAMUsedGB  float64  `json:"ramUsedGb"`
	RAMTotalGB float64  `json:"ramTotalGb"`
	NetDownBps float64  `json:"netDownBps"`
	NetUpBps   float64  `json:"netUpBps"`
	UptimeSec  int64    `json:"uptimeSec"`
}

type infoResponse struct {
	Version string `json:"version"`
}

type stateResponse struct {
	TimestampMS int64       `json:"ts"`
	PC          *PCSnapshot `json:"pc"`
}

// NewClient creates a loopback-only client for the PhoneBox Agent local port.
// The initial compatibility allow-list is deliberately pinned to one source-inspected version; live integration verification is pending.
func NewClient(port int) (*Client, error) {
	if port == 0 {
		port = DefaultAgentPort
	}
	if !validAgentPort(port) {
		return nil, fmt.Errorf("PhoneBox port must be between 1024 and 65535 and not blocked by browsers")
	}

	address := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	dialer := &net.Dialer{Timeout: 2 * time.Second}
	transport := &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if addr != address {
				return nil, errors.New("PhoneBox adapter may connect only to its configured loopback endpoint")
			}
			return dialer.DialContext(ctx, network, address)
		},
	}
	client := &http.Client{
		Transport: transport,
		Timeout:   2 * time.Second,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	return newClient("http://"+address, supportedAgentVersions, client), nil
}

func newClient(baseURL string, versions map[string]struct{}, httpClient *http.Client) *Client {
	copied := make(map[string]struct{}, len(versions))
	for version := range versions {
		copied[version] = struct{}{}
	}
	return &Client{
		baseURL:           strings.TrimRight(baseURL, "/"),
		supportedVersions: copied,
		httpClient:        httpClient,
		now:               time.Now,
	}
}

// Read fetches a fresh PhoneBox version and state snapshot. It refuses untested
// agent versions before requesting /api/state and bounds both response bodies.
func (c *Client) Read(ctx context.Context) (Snapshot, error) {
	var info infoResponse
	if err := c.getJSON(ctx, "/api/info", MaxInfoResponseBytes, &info); err != nil {
		return Snapshot{}, fmt.Errorf("read PhoneBox agent info: %w", err)
	}
	version := strings.TrimSpace(info.Version)
	if version == "" {
		return Snapshot{}, errors.New("PhoneBox /api/info did not return an agent version")
	}
	if _, ok := c.supportedVersions[version]; !ok {
		return Snapshot{}, fmt.Errorf("unsupported PhoneBox Agent version %q; allow-listed versions: %s and %s", version, InitialPinnedAgentVersion, SourceReviewedAgentVersion)
	}

	var state stateResponse
	if err := c.getJSON(ctx, "/api/state", MaxStateResponseBytes, &state); err != nil {
		return Snapshot{}, fmt.Errorf("read PhoneBox state: %w", err)
	}
	if state.TimestampMS <= 0 {
		return Snapshot{}, errors.New("PhoneBox /api/state is missing a valid millisecond timestamp")
	}
	if state.PC == nil {
		return Snapshot{}, errors.New("PhoneBox /api/state has no pc snapshot")
	}
	if strings.TrimSpace(state.PC.RunID) == "" || state.PC.Seq < 1 {
		return Snapshot{}, errors.New("PhoneBox pc snapshot is missing its runId or positive seq sample identity")
	}

	return Snapshot{
		AgentVersion: version,
		FrameAt:      time.UnixMilli(state.TimestampMS).UTC(),
		CollectedAt:  c.now().UTC(),
		PC:           *state.PC,
	}, nil
}

func (c *Client) getJSON(ctx context.Context, path string, maxBytes int64, target any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+path, nil)
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("request %s: %w", path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("request %s returned HTTP %d", path, resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return fmt.Errorf("read response body: %w", err)
	}
	if int64(len(body)) > maxBytes {
		return fmt.Errorf("response %s exceeds %d bytes", path, maxBytes)
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	if err := decoder.Decode(target); err != nil {
		return fmt.Errorf("decode %s: %w", path, err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err == nil {
			return fmt.Errorf("response %s contains multiple JSON values", path)
		}
		return fmt.Errorf("response %s has trailing data: %w", path, err)
	}
	return nil
}

// Observations returns a conservative scalar mapping for one PhoneBox snapshot.
// It excludes host identity, disk labels, GPU names and every non-pc state field.
func (s Snapshot) Observations(asset model.AssetRef) ([]model.Observation, error) {
	if strings.TrimSpace(asset.DeviceID) == "" || strings.TrimSpace(asset.Platform) == "" || strings.TrimSpace(asset.Architecture) == "" {
		return nil, errors.New("asset deviceId, platform and architecture are required")
	}
	if s.FrameAt.IsZero() || s.CollectedAt.IsZero() {
		return nil, errors.New("snapshot frame and collection timestamps are required")
	}
	if strings.TrimSpace(s.PC.RunID) == "" || s.PC.Seq < 1 {
		return nil, errors.New("snapshot pc runId and positive seq are required")
	}

	type metricValue struct {
		name      string
		path      string
		unit      string
		value     any
		available bool
	}
	values := []metricValue{
		{name: "cpu.utilization", path: "cpu", unit: "percent", value: s.PC.CPU, available: s.PC.CPU != nil},
		{name: "cpu.temperature", path: "cpuTemp", unit: "celsius", value: s.PC.CPUTemp, available: s.PC.CPUTemp != nil},
		{name: "memory.used", path: "ramUsedGb", unit: "GiB", value: s.PC.RAMUsedGB, available: s.PC.RAMTotalGB > 0},
		{name: "memory.total", path: "ramTotalGb", unit: "GiB", value: s.PC.RAMTotalGB, available: s.PC.RAMTotalGB > 0},
		{name: "network.download", path: "netDownBps", unit: "bytes/second", value: s.PC.NetDownBps, available: true},
		{name: "network.upload", path: "netUpBps", unit: "bytes/second", value: s.PC.NetUpBps, available: true},
		{name: "system.uptime", path: "uptimeSec", unit: "seconds", value: s.PC.UptimeSec, available: true},
	}

	observations := make([]model.Observation, 0, len(values))
	for _, metric := range values {
		idBytes := make([]byte, 16)
		if _, err := rand.Read(idBytes); err != nil {
			return nil, fmt.Errorf("generate observation ID: %w", err)
		}
		id := "obs-" + hex.EncodeToString(idBytes)

		var raw json.RawMessage
		availability := model.AvailabilityAvailable
		if metric.available {
			encoded, err := json.Marshal(metric.value)
			if err != nil {
				return nil, fmt.Errorf("encode %s: %w", metric.name, err)
			}
			raw = encoded
		} else {
			raw = json.RawMessage("null")
			availability = model.AvailabilityUnknown
		}

		limitations := []string{
			"PhoneBox /api/state is a panel state contract; only an explicitly allow-listed agent version is admitted; live compatibility verification is still pending.",
			"The root ts is assigned while the state response is assembled, not when pc metrics are sampled; observedAt therefore uses Signal's collection-time proxy rather than a source sampling timestamp.",
			"pc.runId and pc.seq identify the SystemMonitor sample; Signal suppresses repeated or regressing samples and does not treat a repeated frame as fresh evidence.",
			"Reading /api/state invokes SystemMonitor.Read() and marks PhoneBox's panel as recently reading PC metrics; when a configured widget requests GPU data, that may activate the 15-second GPU-demand window. Signal's 20-second minimum polling interval avoids continuously refreshing that window itself.",
			"Underlying measurement independence has not been established; this observation cannot independently corroborate another collector.",
		}
		if metric.name == "network.download" || metric.name == "network.upload" {
			limitations = append(limitations, "PhoneBox network rates are bytes per second, start at zero until two successful counter samples, and retain the last good rate on sampling failure; the API exposes no separate freshness flag.")
		}

		observations = append(observations, model.Observation{
			SchemaVersion: model.ObservationSchemaV1,
			ID:            id,
			Asset:         asset,
			Producer: model.ProducerRef{
				Product:           model.ProductPhoneBox,
				Component:         "agent",
				Version:           s.AgentVersion,
				AdapterID:         "phonebox-local-state",
				AdapterVersion:    "0.1.0",
				CollectorFamily:   "phonebox.system-monitor",
				MeasurementPath:   "GET /api/state pc." + metric.path,
				IndependenceGroup: "unknown",
			},
			Metric: model.Metric{
				Name:         metric.name,
				Value:        raw,
				Unit:         metric.unit,
				Scope:        model.ScopeHost,
				Availability: availability,
			},
			ObservedAt:  s.CollectedAt,
			CollectedAt: s.CollectedAt,
			SampleCount: 1,
			Coverage:    model.CoveragePartial,
			Limitations: limitations,
		})
	}
	return observations, nil
}
