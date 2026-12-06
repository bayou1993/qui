// Copyright (c) 2025-2026, s0up and the autobrr contributors.
// SPDX-License-Identifier: GPL-2.0-or-later

// Package clients defines the torrent-client seam: the interface that torrent
// read/action code depends on, and the Router that dispatches per instance to
// whichever backend (qBittorrent or Transmission) owns that instance.
//
// internal/qbittorrent.SyncManager and internal/transmission.Manager both
// satisfy TorrentSync, so the API handlers stay backend-agnostic.
package clients

import (
	"context"
	"fmt"
	"sync"

	qbt "github.com/autobrr/go-qbittorrent"

	"github.com/autobrr/qui/internal/models"
	qbi "github.com/autobrr/qui/internal/qbittorrent"
	"github.com/autobrr/qui/pkg/infohash"
)

// TorrentSync is the read/action surface a torrent client backend must expose.
// The method set mirrors the subset of internal/qbittorrent.SyncManager that
// the API handlers and services actually call; *qbittorrent.SyncManager
// satisfies it unchanged.
type TorrentSync interface {
	ListTorrents(ctx context.Context, view qbi.TorrentListView) (*qbi.TorrentResponse, error)
	GetTorrentRefs(ctx context.Context, instanceID int, filter qbi.TorrentRefFilter) ([]*qbt.Torrent, error)
	BulkAction(ctx context.Context, instanceID int, hashes []string, action string) error
	DeleteTorrents(ctx context.Context, instanceID int, hashes []string, deleteFiles bool, actor qbi.Actor) error
	ExportTorrent(ctx context.Context, instanceID int, hash string) ([]byte, string, string, error)
	AddTorrent(ctx context.Context, instanceID int, fileContent []byte, options map[string]string) (*qbt.TorrentAddResponse, error)
	AddTorrentFromURLs(ctx context.Context, instanceID int, urls []string, options map[string]string) (*qbt.TorrentAddResponse, error)
	SetCategory(ctx context.Context, instanceID int, hashes []string, category string, actor qbi.Actor) error
	SetTags(ctx context.Context, instanceID int, hashes []string, tags string) error
	CreateCategory(ctx context.Context, instanceID int, name string, path string) error
	CreateTags(ctx context.Context, instanceID int, tags []string) error
	RemoveCategories(ctx context.Context, instanceID int, categories []string, actor qbi.Actor) error
	RemoveTags(ctx context.Context, instanceID int, hashes []string, tags string) error
	SetLocation(ctx context.Context, instanceID int, hashes []string, location string, actor qbi.Actor) error
	SetForceStart(ctx context.Context, instanceID int, hashes []string, enable bool) error
	SetComment(ctx context.Context, instanceID int, hashes []string, comment string) error
	SetAutoTMM(ctx context.Context, instanceID int, hashes []string, enable bool, actor qbi.Actor) error
	SetTorrentUploadLimit(ctx context.Context, instanceID int, hashes []string, limitKBs int64) error
	SetTorrentDownloadLimit(ctx context.Context, instanceID int, hashes []string, limitKBs int64) error
	SetTorrentShareLimit(ctx context.Context, instanceID int, hashes []string, ratioLimit float64, seedingTimeLimit, inactiveSeedingTimeLimit int64, shareLimitAction, shareLimitsMode string) error
	SetTorrentFilePriority(ctx context.Context, instanceID int, hash string, indices []int, priority int, actor qbi.Actor) error
	RenameTorrent(ctx context.Context, instanceID int, hash, name string, actor qbi.Actor) error
	RenameTorrentFile(ctx context.Context, instanceID int, hash, oldPath, newPath string, actor qbi.Actor) error
	RenameTorrentFolder(ctx context.Context, instanceID int, hash, oldPath, newPath string, actor qbi.Actor) error
	GetTorrentProperties(ctx context.Context, instanceID int, hash string) (*qbt.TorrentProperties, error)
	AddTorrentTrackers(ctx context.Context, instanceID int, hash, urls string) error
	RemoveTorrentTrackers(ctx context.Context, instanceID int, hash, urls string) error
	GetTorrentTrackers(ctx context.Context, instanceID int, hash string) ([]qbt.TorrentTracker, error)
	GetTorrentPeers(ctx context.Context, instanceID int, hash string) (*qbt.TorrentPeersResponse, error)
	GetTorrentFiles(ctx context.Context, instanceID int, hash string, read qbi.FileListRead) (*qbt.TorrentFiles, error)
	GetTorrentPieceStates(ctx context.Context, instanceID int, hash string) ([]qbt.PieceState, error)
	GetTorrentWebSeeds(ctx context.Context, instanceID int, hash string) ([]qbt.WebSeed, error)
	GetTorrentCreationStatus(ctx context.Context, instanceID int, taskID string) ([]qbt.TorrentCreationTask, error)
	GetCategories(ctx context.Context, instanceID int) (map[string]qbt.Category, error)
	GetTags(ctx context.Context, instanceID int) ([]string, error)
	GetAppPreferences(ctx context.Context, instanceID int) (qbt.AppPreferences, error)
	GetErrorStore() *models.InstanceErrorStore
	AwaitAdded(ctx context.Context, instanceID int, hashes []infohash.Hash) error
	SetSyncEventSink(sink qbi.SyncEventSink)
	AddTags(ctx context.Context, instanceID int, hashes []string, tags string) error
	DeleteTags(ctx context.Context, instanceID int, tags []string) error
	EditCategory(ctx context.Context, instanceID int, name string, path string, actor qbi.Actor) error
	GetDirectoryContentCtx(ctx context.Context, instanceID int, dirPath string, mode qbt.DirectoryContentMode, withMetadata bool) (any, error)
	AddPeersToTorrents(ctx context.Context, instanceID int, hashes []string, peers []string) error
	BanPeers(ctx context.Context, instanceID int, peers []string) error
	GetActiveTrackers(ctx context.Context, instanceID int) (qbi.ActiveTrackers, error)
	EditTorrentTracker(ctx context.Context, instanceID int, hash string, oldURL string, newURL string) error
	BulkEditTrackers(ctx context.Context, instanceID int, hashes []string, oldURL string, newURL string) error
	BulkAddTrackers(ctx context.Context, instanceID int, hashes []string, urls string) error
	BulkRemoveTrackers(ctx context.Context, instanceID int, hashes []string, urls string) error
	CreateTorrent(ctx context.Context, instanceID int, params qbt.TorrentCreationParams) (*qbt.TorrentCreationTaskResponse, error)
	GetActiveTaskCount(ctx context.Context, instanceID int) int
	GetTorrentCreationFile(ctx context.Context, instanceID int, taskID string) ([]byte, error)
	DeleteTorrentCreationTask(ctx context.Context, instanceID int, taskID string) error
	CheckChange(ctx context.Context, instanceID int, change qbi.Change, actor qbi.Actor) error
	GetTrackerHealthSnapshot(instanceID int) *qbi.TrackerHealthSnapshot
	InstanceSnapshot(ctx context.Context, instanceID int) *qbt.SyncSnapshot
}

// Compile-time proof that the qBittorrent backend satisfies the seam.
var _ TorrentSync = (*qbi.SyncManager)(nil)

// Router implements TorrentSync by dispatching each call to the backend
// registered for the target instance. Unknown instances fall through to the
// fallback backend (the qBittorrent SyncManager), which reports the same
// errors as today.
type Router struct {
	mu       sync.RWMutex
	backends map[int]TorrentSync
	fallback TorrentSync
	types    map[int]string
}

// ErrInstanceUnregistered is returned when an instance has no backend.
var ErrInstanceUnregistered = fmt.Errorf("clients: instance has no registered backend")

func NewRouter(fallback TorrentSync) *Router {
	return &Router{
		backends: make(map[int]TorrentSync),
		fallback: fallback,
		types:    make(map[int]string),
	}
}

// Register binds a backend to an instance and remembers its client type.
func (r *Router) Register(instanceID int, clientType string, backend TorrentSync) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.backends[instanceID] = backend
	r.types[instanceID] = clientType
}

func (r *Router) Unregister(instanceID int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.backends, instanceID)
	delete(r.types, instanceID)
}

// ClientType reports the registered client type for an instance.
func (r *Router) ClientType(instanceID int) string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.types[instanceID]
}

func (r *Router) For(instanceID int) (TorrentSync, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	b, ok := r.backends[instanceID]
	if !ok {
		return nil, fmt.Errorf("%w: %d", ErrInstanceUnregistered, instanceID)
	}
	return b, nil
}

// ForOrDefault returns the registered backend, or the fallback when the
// instance was never registered.
func (r *Router) ForOrDefault(instanceID int) TorrentSync {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if b, ok := r.backends[instanceID]; ok {
		return b
	}
	return r.fallback
}

func (r *Router) BulkAction(ctx context.Context, instanceID int, hashes []string, action string) error {
	b, err := r.For(instanceID)
	if err != nil {
		return err
	}
	return b.BulkAction(ctx, instanceID, hashes, action)
}

func (r *Router) DeleteTorrents(ctx context.Context, instanceID int, hashes []string, deleteFiles bool, actor qbi.Actor) error {
	b, err := r.For(instanceID)
	if err != nil {
		return err
	}
	return b.DeleteTorrents(ctx, instanceID, hashes, deleteFiles, actor)
}

func (r *Router) ExportTorrent(ctx context.Context, instanceID int, hash string) ([]byte, string, string, error) {
	b, err := r.For(instanceID)
	if err != nil {
		return nil, "", "", err
	}
	return b.ExportTorrent(ctx, instanceID, hash)
}

func (r *Router) AddTorrent(ctx context.Context, instanceID int, fileContent []byte, options map[string]string) (*qbt.TorrentAddResponse, error) {
	b, err := r.For(instanceID)
	if err != nil {
		return nil, err
	}
	return b.AddTorrent(ctx, instanceID, fileContent, options)
}

func (r *Router) AddTorrentFromURLs(ctx context.Context, instanceID int, urls []string, options map[string]string) (*qbt.TorrentAddResponse, error) {
	b, err := r.For(instanceID)
	if err != nil {
		return nil, err
	}
	return b.AddTorrentFromURLs(ctx, instanceID, urls, options)
}

func (r *Router) SetCategory(ctx context.Context, instanceID int, hashes []string, category string, actor qbi.Actor) error {
	b, err := r.For(instanceID)
	if err != nil {
		return err
	}
	return b.SetCategory(ctx, instanceID, hashes, category, actor)
}

func (r *Router) SetTags(ctx context.Context, instanceID int, hashes []string, tags string) error {
	b, err := r.For(instanceID)
	if err != nil {
		return err
	}
	return b.SetTags(ctx, instanceID, hashes, tags)
}

func (r *Router) CreateCategory(ctx context.Context, instanceID int, name string, path string) error {
	b, err := r.For(instanceID)
	if err != nil {
		return err
	}
	return b.CreateCategory(ctx, instanceID, name, path)
}

func (r *Router) CreateTags(ctx context.Context, instanceID int, tags []string) error {
	b, err := r.For(instanceID)
	if err != nil {
		return err
	}
	return b.CreateTags(ctx, instanceID, tags)
}

func (r *Router) RemoveCategories(ctx context.Context, instanceID int, categories []string, actor qbi.Actor) error {
	b, err := r.For(instanceID)
	if err != nil {
		return err
	}
	return b.RemoveCategories(ctx, instanceID, categories, actor)
}

func (r *Router) RemoveTags(ctx context.Context, instanceID int, hashes []string, tags string) error {
	b, err := r.For(instanceID)
	if err != nil {
		return err
	}
	return b.RemoveTags(ctx, instanceID, hashes, tags)
}

func (r *Router) SetLocation(ctx context.Context, instanceID int, hashes []string, location string, actor qbi.Actor) error {
	b, err := r.For(instanceID)
	if err != nil {
		return err
	}
	return b.SetLocation(ctx, instanceID, hashes, location, actor)
}

func (r *Router) SetForceStart(ctx context.Context, instanceID int, hashes []string, enable bool) error {
	b, err := r.For(instanceID)
	if err != nil {
		return err
	}
	return b.SetForceStart(ctx, instanceID, hashes, enable)
}

func (r *Router) SetComment(ctx context.Context, instanceID int, hashes []string, comment string) error {
	b, err := r.For(instanceID)
	if err != nil {
		return err
	}
	return b.SetComment(ctx, instanceID, hashes, comment)
}

func (r *Router) SetAutoTMM(ctx context.Context, instanceID int, hashes []string, enable bool, actor qbi.Actor) error {
	b, err := r.For(instanceID)
	if err != nil {
		return err
	}
	return b.SetAutoTMM(ctx, instanceID, hashes, enable, actor)
}

func (r *Router) SetTorrentUploadLimit(ctx context.Context, instanceID int, hashes []string, limitKBs int64) error {
	b, err := r.For(instanceID)
	if err != nil {
		return err
	}
	return b.SetTorrentUploadLimit(ctx, instanceID, hashes, limitKBs)
}

func (r *Router) SetTorrentDownloadLimit(ctx context.Context, instanceID int, hashes []string, limitKBs int64) error {
	b, err := r.For(instanceID)
	if err != nil {
		return err
	}
	return b.SetTorrentDownloadLimit(ctx, instanceID, hashes, limitKBs)
}

func (r *Router) SetTorrentShareLimit(ctx context.Context, instanceID int, hashes []string, ratioLimit float64, seedingTimeLimit, inactiveSeedingTimeLimit int64, shareLimitAction, shareLimitsMode string) error {
	b, err := r.For(instanceID)
	if err != nil {
		return err
	}
	return b.SetTorrentShareLimit(ctx, instanceID, hashes, ratioLimit, seedingTimeLimit, inactiveSeedingTimeLimit, shareLimitAction, shareLimitsMode)
}

func (r *Router) SetTorrentFilePriority(ctx context.Context, instanceID int, hash string, indices []int, priority int, actor qbi.Actor) error {
	b, err := r.For(instanceID)
	if err != nil {
		return err
	}
	return b.SetTorrentFilePriority(ctx, instanceID, hash, indices, priority, actor)
}

func (r *Router) RenameTorrent(ctx context.Context, instanceID int, hash, name string, actor qbi.Actor) error {
	b, err := r.For(instanceID)
	if err != nil {
		return err
	}
	return b.RenameTorrent(ctx, instanceID, hash, name, actor)
}

func (r *Router) RenameTorrentFile(ctx context.Context, instanceID int, hash, oldPath, newPath string, actor qbi.Actor) error {
	b, err := r.For(instanceID)
	if err != nil {
		return err
	}
	return b.RenameTorrentFile(ctx, instanceID, hash, oldPath, newPath, actor)
}

func (r *Router) RenameTorrentFolder(ctx context.Context, instanceID int, hash, oldPath, newPath string, actor qbi.Actor) error {
	b, err := r.For(instanceID)
	if err != nil {
		return err
	}
	return b.RenameTorrentFolder(ctx, instanceID, hash, oldPath, newPath, actor)
}

func (r *Router) GetTorrentProperties(ctx context.Context, instanceID int, hash string) (*qbt.TorrentProperties, error) {
	b, err := r.For(instanceID)
	if err != nil {
		return nil, err
	}
	return b.GetTorrentProperties(ctx, instanceID, hash)
}

func (r *Router) AddTorrentTrackers(ctx context.Context, instanceID int, hash, urls string) error {
	b, err := r.For(instanceID)
	if err != nil {
		return err
	}
	return b.AddTorrentTrackers(ctx, instanceID, hash, urls)
}

func (r *Router) RemoveTorrentTrackers(ctx context.Context, instanceID int, hash, urls string) error {
	b, err := r.For(instanceID)
	if err != nil {
		return err
	}
	return b.RemoveTorrentTrackers(ctx, instanceID, hash, urls)
}

func (r *Router) GetTorrentTrackers(ctx context.Context, instanceID int, hash string) ([]qbt.TorrentTracker, error) {
	b, err := r.For(instanceID)
	if err != nil {
		return nil, err
	}
	return b.GetTorrentTrackers(ctx, instanceID, hash)
}

func (r *Router) GetTorrentPeers(ctx context.Context, instanceID int, hash string) (*qbt.TorrentPeersResponse, error) {
	b, err := r.For(instanceID)
	if err != nil {
		return nil, err
	}
	return b.GetTorrentPeers(ctx, instanceID, hash)
}

func (r *Router) GetTorrentFiles(ctx context.Context, instanceID int, hash string, read qbi.FileListRead) (*qbt.TorrentFiles, error) {
	b, err := r.For(instanceID)
	if err != nil {
		return nil, err
	}
	return b.GetTorrentFiles(ctx, instanceID, hash, read)
}

func (r *Router) GetTorrentPieceStates(ctx context.Context, instanceID int, hash string) ([]qbt.PieceState, error) {
	b, err := r.For(instanceID)
	if err != nil {
		return nil, err
	}
	return b.GetTorrentPieceStates(ctx, instanceID, hash)
}

func (r *Router) GetTorrentWebSeeds(ctx context.Context, instanceID int, hash string) ([]qbt.WebSeed, error) {
	b, err := r.For(instanceID)
	if err != nil {
		return nil, err
	}
	return b.GetTorrentWebSeeds(ctx, instanceID, hash)
}

func (r *Router) GetTorrentCreationStatus(ctx context.Context, instanceID int, taskID string) ([]qbt.TorrentCreationTask, error) {
	b, err := r.For(instanceID)
	if err != nil {
		return nil, err
	}
	return b.GetTorrentCreationStatus(ctx, instanceID, taskID)
}

func (r *Router) GetCategories(ctx context.Context, instanceID int) (map[string]qbt.Category, error) {
	b, err := r.For(instanceID)
	if err != nil {
		return nil, err
	}
	return b.GetCategories(ctx, instanceID)
}

func (r *Router) GetTags(ctx context.Context, instanceID int) ([]string, error) {
	b, err := r.For(instanceID)
	if err != nil {
		return nil, err
	}
	return b.GetTags(ctx, instanceID)
}

func (r *Router) GetAppPreferences(ctx context.Context, instanceID int) (qbt.AppPreferences, error) {
	b, err := r.For(instanceID)
	if err != nil {
		return qbt.AppPreferences{}, err
	}
	return b.GetAppPreferences(ctx, instanceID)
}

func (r *Router) GetErrorStore() *models.InstanceErrorStore {
	return r.fallback.GetErrorStore()
}

func (r *Router) AwaitAdded(ctx context.Context, instanceID int, hashes []infohash.Hash) error {
	b, err := r.For(instanceID)
	if err != nil {
		return err
	}
	return b.AwaitAdded(ctx, instanceID, hashes)
}

func (r *Router) SetSyncEventSink(sink qbi.SyncEventSink) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	r.fallback.SetSyncEventSink(sink)
	for _, b := range r.backends {
		b.SetSyncEventSink(sink)
	}
}

func (r *Router) AddTags(ctx context.Context, instanceID int, hashes []string, tags string) error {
	b, err := r.For(instanceID)
	if err != nil {
		return err
	}
	return b.AddTags(ctx, instanceID, hashes, tags)
}

func (r *Router) DeleteTags(ctx context.Context, instanceID int, tags []string) error {
	b, err := r.For(instanceID)
	if err != nil {
		return err
	}
	return b.DeleteTags(ctx, instanceID, tags)
}

func (r *Router) EditCategory(ctx context.Context, instanceID int, name string, path string, actor qbi.Actor) error {
	b, err := r.For(instanceID)
	if err != nil {
		return err
	}
	return b.EditCategory(ctx, instanceID, name, path, actor)
}

func (r *Router) GetDirectoryContentCtx(ctx context.Context, instanceID int, dirPath string, mode qbt.DirectoryContentMode, withMetadata bool) (any, error) {
	b, err := r.For(instanceID)
	if err != nil {
		return nil, err
	}
	return b.GetDirectoryContentCtx(ctx, instanceID, dirPath, mode, withMetadata)
}

func (r *Router) AddPeersToTorrents(ctx context.Context, instanceID int, hashes []string, peers []string) error {
	b, err := r.For(instanceID)
	if err != nil {
		return err
	}
	return b.AddPeersToTorrents(ctx, instanceID, hashes, peers)
}

func (r *Router) BanPeers(ctx context.Context, instanceID int, peers []string) error {
	b, err := r.For(instanceID)
	if err != nil {
		return err
	}
	return b.BanPeers(ctx, instanceID, peers)
}

func (r *Router) GetActiveTrackers(ctx context.Context, instanceID int) (qbi.ActiveTrackers, error) {
	b, err := r.For(instanceID)
	if err != nil {
		return nil, err
	}
	return b.GetActiveTrackers(ctx, instanceID)
}

func (r *Router) EditTorrentTracker(ctx context.Context, instanceID int, hash string, oldURL string, newURL string) error {
	b, err := r.For(instanceID)
	if err != nil {
		return err
	}
	return b.EditTorrentTracker(ctx, instanceID, hash, oldURL, newURL)
}

func (r *Router) BulkEditTrackers(ctx context.Context, instanceID int, hashes []string, oldURL string, newURL string) error {
	b, err := r.For(instanceID)
	if err != nil {
		return err
	}
	return b.BulkEditTrackers(ctx, instanceID, hashes, oldURL, newURL)
}

func (r *Router) BulkAddTrackers(ctx context.Context, instanceID int, hashes []string, urls string) error {
	b, err := r.For(instanceID)
	if err != nil {
		return err
	}
	return b.BulkAddTrackers(ctx, instanceID, hashes, urls)
}

func (r *Router) BulkRemoveTrackers(ctx context.Context, instanceID int, hashes []string, urls string) error {
	b, err := r.For(instanceID)
	if err != nil {
		return err
	}
	return b.BulkRemoveTrackers(ctx, instanceID, hashes, urls)
}

func (r *Router) CreateTorrent(ctx context.Context, instanceID int, params qbt.TorrentCreationParams) (*qbt.TorrentCreationTaskResponse, error) {
	b, err := r.For(instanceID)
	if err != nil {
		return nil, err
	}
	return b.CreateTorrent(ctx, instanceID, params)
}

func (r *Router) GetActiveTaskCount(ctx context.Context, instanceID int) int {
	b, err := r.For(instanceID)
	if err != nil {
		return 0
	}
	return b.GetActiveTaskCount(ctx, instanceID)
}

func (r *Router) GetTorrentCreationFile(ctx context.Context, instanceID int, taskID string) ([]byte, error) {
	b, err := r.For(instanceID)
	if err != nil {
		return nil, err
	}
	return b.GetTorrentCreationFile(ctx, instanceID, taskID)
}

func (r *Router) DeleteTorrentCreationTask(ctx context.Context, instanceID int, taskID string) error {
	b, err := r.For(instanceID)
	if err != nil {
		return err
	}
	return b.DeleteTorrentCreationTask(ctx, instanceID, taskID)
}

func (r *Router) CheckChange(ctx context.Context, instanceID int, change qbi.Change, actor qbi.Actor) error {
	b, err := r.For(instanceID)
	if err != nil {
		return err
	}
	return b.CheckChange(ctx, instanceID, change, actor)
}

func (r *Router) GetTrackerHealthSnapshot(instanceID int) *qbi.TrackerHealthSnapshot {
	b, err := r.For(instanceID)
	if err != nil {
		return nil
	}
	return b.GetTrackerHealthSnapshot(instanceID)
}

func (r *Router) InstanceSnapshot(ctx context.Context, instanceID int) *qbt.SyncSnapshot {
	b, err := r.For(instanceID)
	if err != nil {
		return nil
	}
	return b.InstanceSnapshot(ctx, instanceID)
}

// ListTorrents fans the view out to every backend that owns at least one of
// the requested instances and merges the responses. MVP merge semantics:
// row slices concatenate, totals and task counts sum, and the first non-nil
// stats/counts/server-state/app-info wins. Cross-instance grouping across
// different backends is not unified yet.
func (r *Router) ListTorrents(ctx context.Context, view qbi.TorrentListView) (*qbi.TorrentResponse, error) {
	ids := view.InstanceIDs
	if len(ids) == 0 && view.InstanceID != 0 {
		ids = []int{view.InstanceID}
	}
	if len(ids) == 0 {
		return r.fallback.ListTorrents(ctx, view)
	}

	byBackend := make(map[TorrentSync][]int)
	var order []TorrentSync
	for _, id := range ids {
		b := r.ForOrDefault(id)
		if _, seen := byBackend[b]; !seen {
			order = append(order, b)
		}
		byBackend[b] = append(byBackend[b], id)
	}

	merged := &qbi.TorrentResponse{}
	for _, b := range order {
		sub := view
		sub.InstanceIDs = byBackend[b]
		if len(sub.InstanceIDs) == 1 && !view.Unified {
			sub.InstanceID = sub.InstanceIDs[0]
		} else {
			sub.InstanceID = 0
		}
		resp, err := b.ListTorrents(ctx, sub)
		if err != nil {
			return nil, err
		}
		if resp == nil {
			continue
		}
		merged.Torrents = append(merged.Torrents, resp.Torrents...)
		merged.CrossInstanceTorrents = append(merged.CrossInstanceTorrents, resp.CrossInstanceTorrents...)
		merged.Total += resp.Total
		merged.ActiveTaskCount += resp.ActiveTaskCount
		if merged.Stats == nil && resp.Stats != nil {
			merged.Stats = resp.Stats
		}
		if merged.Counts == nil && resp.Counts != nil {
			merged.Counts = resp.Counts
		}
		if merged.Categories == nil && resp.Categories != nil {
			merged.Categories = resp.Categories
		}
		if merged.Tags == nil && resp.Tags != nil {
			merged.Tags = resp.Tags
		}
		if merged.ServerState == nil && resp.ServerState != nil {
			merged.ServerState = resp.ServerState
		}
		if merged.AppInfo == nil && resp.AppInfo != nil {
			merged.AppInfo = resp.AppInfo
		}
		if resp.HasMore {
			merged.HasMore = true
		}
	}
	return merged, nil
}

func (r *Router) GetTorrentRefs(ctx context.Context, instanceID int, filter qbi.TorrentRefFilter) ([]*qbt.Torrent, error) {
	b, err := r.For(instanceID)
	if err != nil {
		return nil, err
	}
	return b.GetTorrentRefs(ctx, instanceID, filter)
}
