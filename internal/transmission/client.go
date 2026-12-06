// Copyright (c) 2025-2026, s0up and the autobrr contributors.
// SPDX-License-Identifier: GPL-2.0-or-later

// Package transmission implements the clients.TorrentSync seam for
// Transmission instances, mirroring internal/qbittorrent.SyncManager so the
// API handlers stay backend-agnostic.
//
// # RPC library
//
// The RPC layer is github.com/hekmon/transmissionrpc/v3 (v3.1.0). It was
// chosen over penwyp/transmissionrpc/v4 and a hand-rolled client because:
//
//   - Its Torrent struct carries the TR 4.x fields qui needs, most
//     importantly `Labels []string` with json tag "labels"
//     (torrent_accessors.go), the RPC v16 replacement for user-defined
//     labels. The TR 4.0.x rpc-spec lists labels, pieceCount, trackers,
//     webseeds, file-count and the full torrent-set mutator surface, so the
//     qBittorrent tags/category model maps onto labels (first label =
//     category, remaining labels = tags).
//   - Its TorrentStatus enum (0 stopped … 6 seeding) matches the TR 4.0.x
//     rpc-spec status table 1:1, so mapTRStatus is a direct translation.
//   - It handles the Transmission CSRF handshake (X-Transmission-Session-Id,
//     HTTP 409 → retry) internally.
//
// # Known gaps and how they are covered
//
//   - `location` (the torrent's content path) is not a field on hekmon's
//     Torrent, and TR 4.0.x torrent-get does not return it either (it was
//     added to torrent-get in TR 4.1). A small raw-RPC helper (rawRPC) asks
//     for ["id","location"] best-effort; when the server omits or rejects the
//     field, the downloadDir is used as the save path instead.
//   - torrent-set has no `comment` mutator in TR 4.0, so SetComment also goes
//     through rawRPC and is silently ignored on 4.0.
//   - Everything else without a TR equivalent (sequential download, force
//     start, auto TMM, seen-complete, per-tracker status beyond
//     trackerStats, the category/tag registry, directory listing, torrent
//     creation) is mapped to a documented no-op or approximation in
//     manager.go and mapping.go.
package transmission

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/hekmon/transmissionrpc/v3"
	"github.com/rs/zerolog/log"

	"github.com/autobrr/qui/internal/models"
	qbi "github.com/autobrr/qui/internal/qbittorrent"
)

const rpcUserAgent = "qui (transmissionrpc/v3)"

// clientWrapper bundles the RPC clients for one Transmission instance.
type clientWrapper struct {
	instanceID   int
	instanceName string
	tr           *transmissionrpc.Client
	raw          *rawRPC
	httpClient   *http.Client // for fetching .torrent files from URLs
}

// rawRPC is a minimal raw-RPC escape hatch for methods and fields hekmon does
// not model: torrent-get "location" on TR 4.0 and torrent-set "comment".
type rawRPC struct {
	endpoint  string
	client    *http.Client
	userAgent string

	mu        sync.Mutex
	sessionID string
}

type rpcRequest struct {
	Method    string `json:"method"`
	Arguments any    `json:"arguments,omitempty"`
}

type rpcResponse struct {
	Result    string          `json:"result"`
	Arguments json.RawMessage `json:"arguments"`
}

// call posts one RPC method and decodes the response arguments into result.
// It repeats the request once after a 409 CSRF challenge, mirroring hekmon's
// controller behaviour.
func (r *rawRPC) call(ctx context.Context, method string, arguments, result any) error {
	body, err := json.Marshal(rpcRequest{Method: method, Arguments: arguments})
	if err != nil {
		return err
	}

	for attempt := range 2 {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.endpoint, bytes.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("User-Agent", r.userAgent)
		r.mu.Lock()
		sid := r.sessionID
		r.mu.Unlock()
		if sid != "" {
			req.Header.Set("X-Transmission-Session-Id", sid)
		}

		resp, err := r.client.Do(req)
		if err != nil {
			return err
		}

		if resp.StatusCode == http.StatusConflict {
			if sid := resp.Header.Get("X-Transmission-Session-Id"); sid != "" {
				r.mu.Lock()
				r.sessionID = sid
				r.mu.Unlock()
			}
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			resp.Body.Close()
			if attempt == 0 {
				continue
			}
			return fmt.Errorf("transmission: %s: csrf retry failed", method)
		}

		if resp.StatusCode != http.StatusOK {
			b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
			resp.Body.Close()
			return fmt.Errorf("transmission: %s: http %d: %s", method, resp.StatusCode, strings.TrimSpace(string(b)))
		}

		var decoded rpcResponse
		err = json.NewDecoder(resp.Body).Decode(&decoded)
		resp.Body.Close()
		if err != nil {
			return fmt.Errorf("transmission: %s: decode response: %w", method, err)
		}
		if decoded.Result != "success" {
			return fmt.Errorf("transmission: %s: %s", method, decoded.Result)
		}
		if result != nil && len(decoded.Arguments) > 0 {
			if err := json.Unmarshal(decoded.Arguments, result); err != nil {
				return fmt.Errorf("transmission: %s: decode arguments: %w", method, err)
			}
		}
		return nil
	}
	return nil
}

// authTransport adds HTTP basic auth to every request, mirroring the
// transport autobrr uses around its transmissionrpc client.
type authTransport struct {
	base http.RoundTripper
	user string
	pass string
}

func (t *authTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if t.user != "" || t.pass != "" {
		req = req.Clone(req.Context())
		req.SetBasicAuth(t.user, t.pass)
	}
	return t.base.RoundTrip(req)
}

// Manager is the clients.TorrentSync backend for Transmission instances.
// Clients are built lazily per instance and cached; a disabled instance
// surfaces qbi.ErrInstanceDisabled so respondIfInstanceDisabled maps it to
// 409, mirroring the internal/qbittorrent pool.
type Manager struct {
	instanceStore *models.InstanceStore
	errorStore    *models.InstanceErrorStore
	clientTimeout time.Duration

	mu      sync.Mutex
	clients map[int]*clientWrapper

	sinkMu sync.RWMutex
	sink   qbi.SyncEventSink
}

// NewManager builds a Manager for Transmission instances. clientTimeout is
// the per-request HTTP timeout, matching the qBittorrent client timeout knob.
func NewManager(instanceStore *models.InstanceStore, errorStore *models.InstanceErrorStore, clientTimeout time.Duration) *Manager {
	if clientTimeout <= 0 {
		clientTimeout = 30 * time.Second
	}
	return &Manager{
		instanceStore: instanceStore,
		errorStore:    errorStore,
		clientTimeout: clientTimeout,
		clients:       make(map[int]*clientWrapper),
	}
}

func (m *Manager) GetErrorStore() *models.InstanceErrorStore { return m.errorStore }

// SetSyncEventSink stores the sink for parity with the qBittorrent backend.
// Transmission has no sync-event stream, so nothing fires it today; the
// consumers (transfer history, copy groups) stay quiet for these instances.
func (m *Manager) SetSyncEventSink(sink qbi.SyncEventSink) {
	m.sinkMu.Lock()
	m.sink = sink
	m.sinkMu.Unlock()
}

// getClient returns the cached client wrapper for instanceID, building it on
// first use.
func (m *Manager) getClient(ctx context.Context, instanceID int) (*clientWrapper, error) {
	m.mu.Lock()
	if w, ok := m.clients[instanceID]; ok {
		m.mu.Unlock()
		return w, nil
	}
	m.mu.Unlock()

	inst, err := m.instanceStore.Get(ctx, instanceID)
	if err != nil {
		return nil, err
	}
	if inst.ClientType != "" && inst.ClientType != "transmission" {
		return nil, fmt.Errorf("transmission: instance %d (%s) is not a transmission instance", instanceID, inst.Name)
	}
	if !inst.IsActive {
		return nil, qbi.ErrInstanceDisabled
	}

	w, err := newClientWrapper(m, inst)
	if err != nil {
		m.recordError(ctx, instanceID, err)
		return nil, err
	}

	m.mu.Lock()
	if existing, ok := m.clients[instanceID]; ok {
		m.mu.Unlock()
		return existing, nil
	}
	m.clients[instanceID] = w
	m.mu.Unlock()
	return w, nil
}

func (m *Manager) recordError(ctx context.Context, instanceID int, err error) {
	if m.errorStore == nil {
		return
	}
	if rerr := m.errorStore.RecordError(ctx, instanceID, err); rerr != nil {
		log.Error().Err(rerr).Int("instanceID", instanceID).Msg("transmission: failed to record instance error")
	}
}

func newClientWrapper(m *Manager, inst *models.Instance) (*clientWrapper, error) {
	endpoint, hostUser, hostPass, err := rpcEndpoint(inst.Host)
	if err != nil {
		return nil, fmt.Errorf("transmission: instance %d: %w", inst.ID, err)
	}

	// Credential precedence mirrors internal/qbittorrent newClient:
	// basic-auth override > userinfo in the host > instance username/password.
	user, pass := hostUser, hostPass
	if inst.BasicUsername != nil && *inst.BasicUsername != "" {
		if bp, berr := m.instanceStore.GetDecryptedBasicPassword(inst); berr == nil && bp != nil {
			user, pass = *inst.BasicUsername, *bp
		} else {
			user = *inst.BasicUsername
		}
	} else if hostUser == "" && hostPass == "" {
		if p, perr := m.instanceStore.GetDecryptedPassword(inst); perr == nil {
			user, pass = inst.Username, p
		}
	}

	transport := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		MaxIdleConns:          10,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
		TLSClientConfig:       tlsConfig(inst.TLSSkipVerify),
	}
	httpClient := &http.Client{
		Transport: &authTransport{base: transport, user: user, pass: pass},
		Timeout:   m.clientTimeout,
	}

	tr, err := transmissionrpc.New(endpoint, &transmissionrpc.Config{
		UserAgent:    rpcUserAgent,
		CustomClient: httpClient,
	})
	if err != nil {
		return nil, err
	}
	raw := &rawRPC{endpoint: endpoint.String(), client: httpClient, userAgent: rpcUserAgent}

	return &clientWrapper{
		instanceID:   inst.ID,
		instanceName: inst.Name,
		tr:           tr,
		raw:          raw,
		httpClient:   httpClient,
	}, nil
}

func tlsConfig(skipVerify bool) *tls.Config {
	return &tls.Config{InsecureSkipVerify: skipVerify}
}

// rpcEndpoint normalizes an instance host into a Transmission RPC endpoint
// URL and extracts userinfo credentials. Instances are stored with a scheme
// (models.validateAndNormalizeHost), but a missing scheme defaults to http.
func rpcEndpoint(host string) (*url.URL, string, string, error) {
	cleanHost, user, pass := splitHostUserinfo(host)
	u, err := url.Parse(cleanHost)
	if err != nil {
		return nil, "", "", fmt.Errorf("invalid host %q: %w", host, err)
	}
	if u.Scheme == "" {
		u.Scheme = "http"
	}
	if u.Host == "" {
		return nil, "", "", fmt.Errorf("invalid host %q: missing host", host)
	}
	u.User = nil
	u.RawQuery = ""
	u.Fragment = ""

	p := strings.TrimRight(u.Path, "/")
	switch {
	case p == "":
		u.Path = "/transmission/rpc"
	case strings.HasSuffix(p, "/transmission/rpc"), strings.HasSuffix(p, "/rpc"):
		// already an RPC path
	case strings.HasSuffix(p, "/transmission"), strings.HasSuffix(p, "/web"):
		// /transmission/web is the WebUI, not the RPC endpoint.
		u.Path = strings.TrimSuffix(p, "/web") + "/rpc"
	default:
		u.Path = p + "/transmission/rpc"
	}
	return u, user, pass, nil
}

// splitHostUserinfo mirrors internal/qbittorrent splitHostUserinfo.
func splitHostUserinfo(host string) (cleanHost, user, pass string) {
	u, err := url.Parse(host)
	if err != nil || u.User == nil {
		return host, "", ""
	}
	user = u.User.Username()
	pass, _ = u.User.Password()
	u.User = nil
	return u.String(), user, pass
}
