// Copyright (c) 2025-2026, s0up and the autobrr contributors.
// SPDX-License-Identifier: GPL-2.0-or-later

package transmission

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	qbt "github.com/autobrr/go-qbittorrent"
	"github.com/expr-lang/expr"
	tr "github.com/hekmon/transmissionrpc/v3"
	"github.com/rs/zerolog/log"

	"github.com/autobrr/qui/internal/clients"
	qbi "github.com/autobrr/qui/internal/qbittorrent"
	"github.com/autobrr/qui/pkg/infohash"
)

var _ clients.TorrentSync = (*Manager)(nil)

// ---------------------------------------------------------------------------
// Listing
// ---------------------------------------------------------------------------

// ListTorrents mirrors the qBittorrent listInstanceTorrents pipeline:
// fetch → map → filters → expr → search → sort → stats → counts →
// categories/tags → session info → paginate → views.
// AppInfo returns the application info derived from the Transmission
// session, mirroring the qBittorrent app-info endpoint shape.
func (m *Manager) AppInfo(ctx context.Context, instanceID int) (*qbi.AppInfo, error) {
	w, err := m.getClient(ctx, instanceID)
	if err != nil {
		return nil, err
	}
	_, appInfo := fetchSessionInfo(ctx, w)
	if appInfo == nil {
		return nil, fmt.Errorf("transmission session returned no app info")
	}
	return appInfo, nil
}

// Ping reports whether the instance's Transmission RPC answers a session
// request. The instances list uses it as the health signal for
// transmission instances, which have no qBittorrent sync loop.
func (m *Manager) Ping(ctx context.Context, instanceID int) error {
	w, err := m.getClient(ctx, instanceID)
	if err != nil {
		return err
	}
	_, err = w.tr.SessionArgumentsGetAll(ctx)
	return err
}

func (m *Manager) ListTorrents(ctx context.Context, view qbi.TorrentListView) (*qbi.TorrentResponse, error) {
	w, err := m.getClient(ctx, view.InstanceID)
	if err != nil {
		return nil, err
	}

	trTorrents, err := w.tr.TorrentGet(ctx, listFields, nil)
	if err != nil {
		m.recordError(ctx, view.InstanceID, err)
		return nil, err
	}

	// location (TR 4.1+) is best-effort; downloadDir covers TR 4.0.
	locations := fetchLocations(ctx, w, trTorrents)

	all := make([]*qbt.Torrent, 0, len(trTorrents))
	for i := range trTorrents {
		hash := strings.ToLower(derefString(trTorrents[i].HashString))
		all = append(all, mapTRTorrent(trTorrents[i], locations[hash]))
	}

	filtered := all
	if !view.Filters.IsEmpty() {
		filtered = make([]*qbt.Torrent, 0, len(all))
		for _, row := range all {
			if matchesTRFilters(row, view.Filters) {
				filtered = append(filtered, row)
			}
		}
	}

	var exprError string
	if view.Filters.Expr != "" {
		filtered, exprError = filterByExprTR(filtered, view.Filters.Expr)
	}

	if view.Search != "" {
		filtered = searchTR(filtered, view.Search)
	}

	if view.Sort != "" && !view.NoRows {
		sortTR(filtered, view.Sort, view.Order == "desc")
	}

	stats := calculateStatsTR(filtered)

	// Counts are computed over the unfiltered set, like qBittorrent's
	// SidebarCounts.
	var counts *qbi.TorrentCounts
	if view.SidebarCounts {
		counts = calculateCountsTR(all)
	}

	serverState, appInfo := fetchSessionInfo(ctx, w)

	total := len(filtered)
	start := min(max(view.Offset, 0), total)
	end := total
	if view.Limit > 0 {
		end = min(start+view.Limit, total)
	}
	page := filtered[start:end]
	hasMore := view.Limit > 0 && end < total
	if view.NoRows {
		page, hasMore = nil, false
	}

	views := make([]qbi.TorrentView, 0, len(page))
	for _, row := range page {
		views = append(views, qbi.TorrentView{Torrent: row})
	}

	response := &qbi.TorrentResponse{
		Torrents:               views,
		Total:                  total,
		ActiveTaskCount:        countActiveTasks(all),
		Stats:                  stats,
		Counts:                 counts,
		Categories:             mapTRCategories(trTorrents),
		Tags:                   mapTRTags(trTorrents),
		ServerState:            serverState,
		AppInfo:                appInfo,
		HasMore:                hasMore,
		TrackerHealthSupported: false,
		ExprError:              exprError,
	}
	if appInfo != nil && appInfo.WebAPIVersion != "" {
		response.WebAPIVersions = map[int]string{view.InstanceID: appInfo.WebAPIVersion}
	}
	return response, nil
}

func (m *Manager) GetTorrentRefs(ctx context.Context, instanceID int, filter qbi.TorrentRefFilter) ([]*qbt.Torrent, error) {
	w, err := m.getClient(ctx, instanceID)
	if err != nil {
		return nil, err
	}

	hashes := make([]string, 0, len(filter.Hashes))
	for _, h := range filter.Hashes {
		hashes = append(hashes, h.String())
	}

	var trTorrents []tr.Torrent
	if len(hashes) > 0 {
		trTorrents, err = w.tr.TorrentGetHashes(ctx, listFields, hashes)
	} else {
		trTorrents, err = w.tr.TorrentGet(ctx, listFields, nil)
	}
	if err != nil {
		m.recordError(ctx, instanceID, err)
		return nil, err
	}
	locations := fetchLocations(ctx, w, trTorrents)

	out := make([]*qbt.Torrent, 0, len(trTorrents))
	for i := range trTorrents {
		row := mapTRTorrent(trTorrents[i], locations[strings.ToLower(derefString(trTorrents[i].HashString))])
		if filter.Category != "" && row.Category != filter.Category {
			continue
		}
		if filter.Tag != "" && !slices.Contains(splitTags(row.Tags), filter.Tag) {
			continue
		}
		if filter.Completed && row.Progress < 1 {
			continue
		}
		out = append(out, row)
	}
	return out, nil
}

// ---------------------------------------------------------------------------
// Actions
// ---------------------------------------------------------------------------

func (m *Manager) BulkAction(ctx context.Context, instanceID int, hashes []string, action string) error {
	w, err := m.getClient(ctx, instanceID)
	if err != nil {
		return err
	}
	if len(hashes) == 0 {
		return nil
	}

	switch action {
	case "pause":
		return w.tr.TorrentStopHashes(ctx, hashes)
	case "resume":
		return w.tr.TorrentStartHashes(ctx, hashes)
	case "recheck":
		return w.tr.TorrentVerifyHashes(ctx, hashes)
	case "reannounce":
		return w.tr.TorrentReannounceHashes(ctx, hashes)
	case "toggleSequentialDownload":
		// Transmission has no sequential download mode.
		return nil
	case "increasePriority":
		return queueMoveForHashes(ctx, w, hashes, w.tr.QueueMoveUp)
	case "decreasePriority":
		return queueMoveForHashes(ctx, w, hashes, w.tr.QueueMoveDown)
	case "topPriority":
		return queueMoveForHashes(ctx, w, hashes, w.tr.QueueMoveTop)
	case "bottomPriority":
		return queueMoveForHashes(ctx, w, hashes, w.tr.QueueMoveBottom)
	case "delete":
		return m.DeleteTorrents(ctx, instanceID, hashes, false, qbi.Actor{})
	case "deleteWithFiles":
		return m.DeleteTorrents(ctx, instanceID, hashes, true, qbi.Actor{})
	default:
		return fmt.Errorf("transmission: unsupported bulk action %q", action)
	}
}

func queueMoveForHashes(ctx context.Context, w *clientWrapper, hashes []string, move func(context.Context, []int64) error) error {
	ids, err := w.idsForHashes(ctx, hashes)
	if err != nil {
		return err
	}
	return move(ctx, ids)
}

func (m *Manager) DeleteTorrents(ctx context.Context, instanceID int, hashes []string, deleteFiles bool, actor qbi.Actor) error {
	w, err := m.getClient(ctx, instanceID)
	if err != nil {
		return err
	}
	if len(hashes) == 0 {
		return nil
	}
	ids, err := w.idsForHashes(ctx, hashes)
	if err != nil {
		return err
	}
	return w.tr.TorrentRemove(ctx, tr.TorrentRemovePayload{IDs: ids, DeleteLocalData: deleteFiles})
}

func (m *Manager) ExportTorrent(ctx context.Context, instanceID int, hash string) ([]byte, string, string, error) {
	w, err := m.getClient(ctx, instanceID)
	if err != nil {
		return nil, "", "", err
	}
	torrents, err := w.tr.TorrentGetHashes(ctx, exportFields, []string{hash})
	if err != nil {
		m.recordError(ctx, instanceID, err)
		return nil, "", "", err
	}
	if len(torrents) == 0 {
		return nil, "", "", fmt.Errorf("transmission: torrent %s not found", hash)
	}
	t := torrents[0]
	trackerDomain := ""
	if len(t.Trackers) > 0 {
		trackerDomain = qbi.ExtractDomainFromURL(t.Trackers[0].Announce)
	}
	return buildTorrentFile(t), derefString(t.Name), trackerDomain, nil
}

// ---------------------------------------------------------------------------
// Adding torrents
// ---------------------------------------------------------------------------

func (m *Manager) AddTorrent(ctx context.Context, instanceID int, fileContent []byte, options map[string]string) (*qbt.TorrentAddResponse, error) {
	w, err := m.getClient(ctx, instanceID)
	if err != nil {
		return nil, err
	}

	trimmed := bytes.TrimSpace(fileContent)
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("transmission: empty torrent content")
	}

	payload := addPayload(options)
	if bytes.HasPrefix(trimmed, []byte("magnet:")) {
		magnet := string(trimmed)
		payload.MetaInfo = &magnet
	} else {
		b64 := base64.StdEncoding.EncodeToString(trimmed)
		payload.MetaInfo = &b64
	}

	added, err := w.tr.TorrentAdd(ctx, payload)
	if err != nil {
		m.recordError(ctx, instanceID, err)
		return nil, err
	}

	resp := &qbt.TorrentAddResponse{SuccessCount: 1}
	if added.ID != nil {
		resp.AddedTorrentIds = []string{strconv.FormatInt(*added.ID, 10)}
	}
	if aerr := applyPostAddOptions(ctx, w, added.ID, options); aerr != nil {
		log.Error().Err(aerr).Int("instanceID", instanceID).
			Msg("failed to apply post-add options for transmission torrent")
	}
	return resp, nil
}

func (m *Manager) AddTorrentFromURLs(ctx context.Context, instanceID int, urls []string, options map[string]string) (*qbt.TorrentAddResponse, error) {
	w, err := m.getClient(ctx, instanceID)
	if err != nil {
		return nil, err
	}

	resp := &qbt.TorrentAddResponse{}
	for _, rawURL := range urls {
		u := strings.TrimSpace(rawURL)
		if u == "" {
			resp.FailureCount++
			continue
		}
		payload := addPayload(options)
		if strings.HasPrefix(u, "magnet:") {
			magnet := u
			payload.MetaInfo = &magnet
		} else {
			// TR fetches remote .torrent files server-side: torrent-add
			// "filename" holds "filename or URL".
			payload.Filename = &u
		}
		added, err := w.tr.TorrentAdd(ctx, payload)
		if err != nil {
			resp.FailureCount++
			continue
		}
		resp.SuccessCount++
		if added.ID != nil {
			resp.AddedTorrentIds = append(resp.AddedTorrentIds, strconv.FormatInt(*added.ID, 10))
		}
		if aerr := applyPostAddOptions(ctx, w, added.ID, options); aerr != nil {
			log.Error().Err(aerr).Int("instanceID", instanceID).
				Msg("failed to apply post-add options for transmission torrent")
		}
	}
	return resp, nil
}

// addPayload translates the add-dialog options that map onto torrent-add
// fields: category + tags → labels (category occupies the first slot),
// savepath/downloadPath → download-dir, paused/stopped → paused.
func addPayload(options map[string]string) tr.TorrentAddPayload {
	payload := tr.TorrentAddPayload{}

	var labels []string
	if category := strings.TrimSpace(options["category"]); category != "" {
		labels = append(labels, category)
	}
	labels = append(labels, splitTags(options["tags"])...)
	if len(labels) > 0 {
		payload.Labels = labels
	}

	if savePath := strings.TrimSpace(firstNonEmpty(options["savepath"], options["downloadPath"])); savePath != "" {
		payload.DownloadDir = &savePath
	}

	if options["paused"] == "true" || options["stopped"] == "true" {
		paused := true
		payload.Paused = &paused
	}

	return payload
}

// applyPostAddOptions applies the add-dialog options that TR only exposes
// through torrent-set. upLimit/dlLimit arrive in bytes/s (qBittorrent's unit)
// and TR wants KiB/s. skip_checking, sequentialDownload, firstLastPiecePrio,
// contentLayout, rename, autoTMM and useDownloadPath have no TR equivalents.
func applyPostAddOptions(ctx context.Context, w *clientWrapper, id *int64, options map[string]string) error {
	if id == nil {
		return nil
	}
	payload := tr.TorrentSetPayload{IDs: []int64{*id}}
	changed := false

	if v, err := strconv.ParseInt(options["upLimit"], 10, 64); err == nil {
		limit := v / 1024
		limited := limit > 0
		payload.UploadLimit = &limit
		payload.UploadLimited = &limited
		changed = true
	}
	if v, err := strconv.ParseInt(options["dlLimit"], 10, 64); err == nil {
		limit := v / 1024
		limited := limit > 0
		payload.DownloadLimit = &limit
		payload.DownloadLimited = &limited
		changed = true
	}
	if v, err := strconv.ParseFloat(options["ratioLimit"], 64); err == nil && v > 0 {
		payload.SeedRatioLimit = &v
		mode := tr.SeedRatioModeCustom
		payload.SeedRatioMode = &mode
		changed = true
	}
	if v, err := strconv.ParseInt(options["seedingTimeLimit"], 10, 64); err == nil && v > 0 {
		idle := time.Duration(v) * time.Second
		payload.SeedIdleLimit = &idle
		idleMode := int64(1)
		payload.SeedIdleMode = &idleMode
		changed = true
	}
	if !changed {
		return nil
	}
	return w.tr.TorrentSet(ctx, payload)
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

// ---------------------------------------------------------------------------
// Labels (category + tags)
//
// Transmission has no category/tag registry: labels are a flat list on each
// torrent. qui's convention is labels[0] = category, labels[1:] = tags.
// ---------------------------------------------------------------------------

func (m *Manager) SetCategory(ctx context.Context, instanceID int, hashes []string, category string, actor qbi.Actor) error {
	w, err := m.getClient(ctx, instanceID)
	if err != nil {
		return err
	}
	return w.editLabelsForHashes(ctx, hashes, func(labels []string) []string {
		return labelsFromCategoryAndTags(labels, category)
	})
}

func (m *Manager) SetTags(ctx context.Context, instanceID int, hashes []string, tags string) error {
	w, err := m.getClient(ctx, instanceID)
	if err != nil {
		return err
	}
	newTags := splitTags(tags)
	return w.editLabelsForHashes(ctx, hashes, func(labels []string) []string {
		out := make([]string, 0, len(newTags)+1)
		if len(labels) > 0 {
			out = append(out, labels[0]) // labels[0] is the category slot
		}
		return append(out, newTags...)
	})
}

func (m *Manager) RemoveTags(ctx context.Context, instanceID int, hashes []string, tags string) error {
	w, err := m.getClient(ctx, instanceID)
	if err != nil {
		return err
	}
	remove := splitTags(tags)
	if len(remove) == 0 {
		return nil
	}
	return w.editLabelsForHashes(ctx, hashes, func(labels []string) []string {
		head, rest := splitLabels(labels)
		kept := make([]string, 0, len(rest))
		for _, label := range rest {
			if !slices.Contains(remove, label) {
				kept = append(kept, label)
			}
		}
		return append(head, kept...)
	})
}

func (m *Manager) AddTags(ctx context.Context, instanceID int, hashes []string, tags string) error {
	w, err := m.getClient(ctx, instanceID)
	if err != nil {
		return err
	}
	add := splitTags(tags)
	if len(add) == 0 {
		return nil
	}
	return w.editLabelsForHashes(ctx, hashes, func(labels []string) []string {
		out := slices.Clone(labels)
		for _, tag := range add {
			if !slices.Contains(out, tag) {
				out = append(out, tag)
			}
		}
		return out
	})
}

func (m *Manager) DeleteTags(ctx context.Context, instanceID int, tags []string) error {
	w, err := m.getClient(ctx, instanceID)
	if err != nil {
		return err
	}
	remove := slices.Clone(tags)
	if len(remove) == 0 {
		return nil
	}
	torrents, err := w.tr.TorrentGet(ctx, []string{"id", "labels"}, nil)
	if err != nil {
		return err
	}
	for i := range torrents {
		if torrents[i].ID == nil || len(torrents[i].Labels) == 0 {
			continue
		}
		head, rest := splitLabels(torrents[i].Labels)
		kept := make([]string, 0, len(rest))
		for _, label := range rest {
			if !slices.Contains(remove, label) {
				kept = append(kept, label)
			}
		}
		newLabels := append(head, kept...)
		if slices.Equal(newLabels, torrents[i].Labels) {
			continue
		}
		if err := w.tr.TorrentSet(ctx, tr.TorrentSetPayload{IDs: []int64{*torrents[i].ID}, Labels: newLabels}); err != nil {
			return err
		}
	}
	return nil
}

// CreateCategory and CreateTags are no-ops: the registry materialises from
// torrent labels, so there is nothing to pre-create.

func (m *Manager) CreateCategory(ctx context.Context, instanceID int, name string, path string) error {
	return nil
}

func (m *Manager) CreateTags(ctx context.Context, instanceID int, tags []string) error {
	return nil
}

// EditCategory is a no-op: TR has no per-category download path. Renaming a
// category only changes which torrents carry the label, which SetCategory
// covers when the user reassigns torrents.

func (m *Manager) EditCategory(ctx context.Context, instanceID int, name string, path string, actor qbi.Actor) error {
	return nil
}

func (m *Manager) RemoveCategories(ctx context.Context, instanceID int, categories []string, actor qbi.Actor) error {
	w, err := m.getClient(ctx, instanceID)
	if err != nil {
		return err
	}
	remove := slices.Clone(categories)
	if len(remove) == 0 {
		return nil
	}
	torrents, err := w.tr.TorrentGet(ctx, []string{"id", "labels"}, nil)
	if err != nil {
		return err
	}
	for i := range torrents {
		if torrents[i].ID == nil || len(torrents[i].Labels) == 0 {
			continue
		}
		if !slices.Contains(remove, torrents[i].Labels[0]) {
			continue
		}
		newLabels := torrents[i].Labels[1:]
		if err := w.tr.TorrentSet(ctx, tr.TorrentSetPayload{IDs: []int64{*torrents[i].ID}, Labels: newLabels}); err != nil {
			return err
		}
	}
	return nil
}

// ---------------------------------------------------------------------------
// Per-torrent mutators
// ---------------------------------------------------------------------------

func (m *Manager) SetLocation(ctx context.Context, instanceID int, hashes []string, location string, actor qbi.Actor) error {
	w, err := m.getClient(ctx, instanceID)
	if err != nil {
		return err
	}
	for _, hash := range hashes {
		if err := w.tr.TorrentSetLocationHash(ctx, hash, location, true); err != nil {
			return err
		}
	}
	return nil
}

func (m *Manager) SetForceStart(ctx context.Context, instanceID int, hashes []string, enable bool) error {
	w, err := m.getClient(ctx, instanceID)
	if err != nil {
		return err
	}
	if enable {
		return w.tr.TorrentStartNowHashes(ctx, hashes)
	}
	// TR has no force flag; a "normal" start is torrent-start.
	return w.tr.TorrentStartHashes(ctx, hashes)
}

func (m *Manager) SetComment(ctx context.Context, instanceID int, hashes []string, comment string) error {
	w, err := m.getClient(ctx, instanceID)
	if err != nil {
		return err
	}
	ids, err := w.idsForHashes(ctx, hashes)
	if err != nil {
		return err
	}
	// TR 4.0 torrent-set has no comment mutator; send it anyway so TR 4.1+
	// applies it and older servers ignore the unknown field.
	return w.raw.call(ctx, "torrent-set", map[string]any{"ids": ids, "comment": comment}, nil)
}

func (m *Manager) SetAutoTMM(ctx context.Context, instanceID int, hashes []string, enable bool, actor qbi.Actor) error {
	// Transmission has no automatic torrent management; no-op.
	return nil
}

func (m *Manager) SetTorrentUploadLimit(ctx context.Context, instanceID int, hashes []string, limitKBs int64) error {
	w, err := m.getClient(ctx, instanceID)
	if err != nil {
		return err
	}
	ids, err := w.idsForHashes(ctx, hashes)
	if err != nil {
		return err
	}
	limited := limitKBs > 0
	return w.tr.TorrentSet(ctx, tr.TorrentSetPayload{IDs: ids, UploadLimit: &limitKBs, UploadLimited: &limited})
}

func (m *Manager) SetTorrentDownloadLimit(ctx context.Context, instanceID int, hashes []string, limitKBs int64) error {
	w, err := m.getClient(ctx, instanceID)
	if err != nil {
		return err
	}
	ids, err := w.idsForHashes(ctx, hashes)
	if err != nil {
		return err
	}
	limited := limitKBs > 0
	return w.tr.TorrentSet(ctx, tr.TorrentSetPayload{IDs: ids, DownloadLimit: &limitKBs, DownloadLimited: &limited})
}

func (m *Manager) SetTorrentShareLimit(ctx context.Context, instanceID int, hashes []string, ratioLimit float64, seedingTimeLimit, inactiveSeedingTimeLimit int64, shareLimitAction, shareLimitsMode string) error {
	w, err := m.getClient(ctx, instanceID)
	if err != nil {
		return err
	}
	ids, err := w.idsForHashes(ctx, hashes)
	if err != nil {
		return err
	}
	payload := tr.TorrentSetPayload{IDs: ids}
	if ratioLimit > 0 {
		payload.SeedRatioLimit = &ratioLimit
		mode := tr.SeedRatioModeCustom
		payload.SeedRatioMode = &mode
	}
	if seedingTimeLimit > 0 {
		idle := time.Duration(seedingTimeLimit) * time.Second
		payload.SeedIdleLimit = &idle
		idleMode := int64(1)
		payload.SeedIdleMode = &idleMode
	}
	// shareLimitAction and shareLimitsMode have no TR equivalent: TR applies
	// the ratio and idle limits independently and never acts on them.
	// inactiveSeedingTimeLimit likewise.
	if payload.SeedRatioLimit == nil && payload.SeedIdleLimit == nil {
		return nil
	}
	return w.tr.TorrentSet(ctx, payload)
}

func (m *Manager) SetTorrentFilePriority(ctx context.Context, instanceID int, hash string, indices []int, priority int, actor qbi.Actor) error {
	w, err := m.getClient(ctx, instanceID)
	if err != nil {
		return err
	}
	if len(indices) == 0 {
		// TR's file mutators treat an empty array as "all files", so skip
		// instead of touching everything.
		return nil
	}
	torrents, err := w.tr.TorrentGetHashes(ctx, []string{"id"}, []string{hash})
	if err != nil {
		return err
	}
	if len(torrents) == 0 || torrents[0].ID == nil {
		return fmt.Errorf("transmission: torrent %s not found", hash)
	}
	idx := make([]int64, 0, len(indices))
	for _, i := range indices {
		idx = append(idx, int64(i))
	}
	payload := tr.TorrentSetPayload{IDs: []int64{*torrents[0].ID}}
	// qBittorrent priorities: 0 do-not-download, 1 normal, 6 high, 7 maximum.
	// TR mutators: files-wanted/files-unwanted + priority-high/low/normal.
	switch priority {
	case 0:
		payload.FilesUnwanted = idx
		payload.PriorityLow = idx
	case 6, 7:
		payload.PriorityHigh = idx
		payload.FilesWanted = idx
	default:
		payload.PriorityNormal = idx
		payload.FilesWanted = idx
	}
	return w.tr.TorrentSet(ctx, payload)
}

func (m *Manager) RenameTorrent(ctx context.Context, instanceID int, hash, name string, actor qbi.Actor) error {
	w, err := m.getClient(ctx, instanceID)
	if err != nil {
		return err
	}
	// TR has no display-name override; the closest is torrent-rename-path on
	// the torrent root (empty path renames the top-level content).
	return w.tr.TorrentRenamePathHash(ctx, hash, "", name)
}

func (m *Manager) RenameTorrentFile(ctx context.Context, instanceID int, hash, oldPath, newPath string, actor qbi.Actor) error {
	return m.renameTorrentPath(ctx, instanceID, hash, oldPath, newPath)
}

func (m *Manager) RenameTorrentFolder(ctx context.Context, instanceID int, hash, oldPath, newPath string, actor qbi.Actor) error {
	return m.renameTorrentPath(ctx, instanceID, hash, oldPath, newPath)
}

func (m *Manager) renameTorrentPath(ctx context.Context, instanceID int, hash, oldPath, newPath string) error {
	w, err := m.getClient(ctx, instanceID)
	if err != nil {
		return err
	}
	// Torrent-internal paths always use forward slashes; TR renames the entry
	// at oldPath and cannot move it to a different directory, so only the
	// base name of newPath is applied.
	return w.tr.TorrentRenamePathHash(ctx, hash, oldPath, path.Base(newPath))
}

// ---------------------------------------------------------------------------
// Per-torrent getters
// ---------------------------------------------------------------------------

func (m *Manager) GetTorrentProperties(ctx context.Context, instanceID int, hash string) (*qbt.TorrentProperties, error) {
	w, err := m.getClient(ctx, instanceID)
	if err != nil {
		return nil, err
	}
	torrents, err := w.tr.TorrentGetHashes(ctx, detailFields, []string{hash})
	if err != nil {
		return nil, err
	}
	if len(torrents) == 0 {
		return nil, fmt.Errorf("transmission: torrent %s not found", hash)
	}
	location := ""
	if locs := fetchLocations(ctx, w, torrents); len(locs) > 0 {
		location = locs[strings.ToLower(hash)]
	}
	return mapTRProperties(torrents[0], location), nil
}

func (m *Manager) GetTorrentTrackers(ctx context.Context, instanceID int, hash string) ([]qbt.TorrentTracker, error) {
	w, err := m.getClient(ctx, instanceID)
	if err != nil {
		return nil, err
	}
	torrents, err := w.tr.TorrentGetHashes(ctx, []string{"trackers", "trackerStats"}, []string{hash})
	if err != nil {
		return nil, err
	}
	if len(torrents) == 0 {
		return nil, fmt.Errorf("transmission: torrent %s not found", hash)
	}
	return mapTRTrackers(torrents[0]), nil
}

func (m *Manager) GetTorrentPeers(ctx context.Context, instanceID int, hash string) (*qbt.TorrentPeersResponse, error) {
	w, err := m.getClient(ctx, instanceID)
	if err != nil {
		return nil, err
	}
	torrents, err := w.tr.TorrentGetHashes(ctx, []string{"peers"}, []string{hash})
	if err != nil {
		return nil, err
	}
	if len(torrents) == 0 {
		return nil, fmt.Errorf("transmission: torrent %s not found", hash)
	}
	return mapTRPeers(torrents[0].Peers), nil
}

func (m *Manager) GetTorrentFiles(ctx context.Context, instanceID int, hash string, read qbi.FileListRead) (*qbt.TorrentFiles, error) {
	w, err := m.getClient(ctx, instanceID)
	if err != nil {
		return nil, err
	}
	torrents, err := w.tr.TorrentGetHashes(ctx, []string{"files", "fileStats"}, []string{hash})
	if err != nil {
		return nil, err
	}
	if len(torrents) == 0 {
		return nil, fmt.Errorf("transmission: torrent %s not found", hash)
	}
	files := mapTRFiles(torrents[0])
	// FileListRead caching is qBittorrent-specific; Transmission always
	// serves fresh data. FetchLimit truncates the list.
	if read.FetchLimit > 0 && len(*files) > read.FetchLimit {
		trimmed := make(qbt.TorrentFiles, read.FetchLimit)
		copy(trimmed, (*files)[:read.FetchLimit])
		files = &trimmed
	}
	return files, nil
}

func (m *Manager) GetTorrentPieceStates(ctx context.Context, instanceID int, hash string) ([]qbt.PieceState, error) {
	w, err := m.getClient(ctx, instanceID)
	if err != nil {
		return nil, err
	}
	torrents, err := w.tr.TorrentGetHashes(ctx, []string{"pieces", "pieceCount"}, []string{hash})
	if err != nil {
		return nil, err
	}
	if len(torrents) == 0 {
		return nil, fmt.Errorf("transmission: torrent %s not found", hash)
	}
	t := torrents[0]
	if t.Pieces == nil || *t.Pieces == "" || t.PieceCount == nil {
		return []qbt.PieceState{}, nil
	}
	return pieceStatesFromBitfield(*t.Pieces, int(*t.PieceCount)), nil
}

func (m *Manager) GetTorrentWebSeeds(ctx context.Context, instanceID int, hash string) ([]qbt.WebSeed, error) {
	w, err := m.getClient(ctx, instanceID)
	if err != nil {
		return nil, err
	}
	torrents, err := w.tr.TorrentGetHashes(ctx, []string{"webseeds"}, []string{hash})
	if err != nil {
		return nil, err
	}
	if len(torrents) == 0 {
		return nil, fmt.Errorf("transmission: torrent %s not found", hash)
	}
	out := make([]qbt.WebSeed, 0, len(torrents[0].WebSeeds))
	for _, ws := range torrents[0].WebSeeds {
		out = append(out, qbt.WebSeed{URL: ws})
	}
	return out, nil
}

func (m *Manager) GetTorrentCreationStatus(ctx context.Context, instanceID int, taskID string) ([]qbt.TorrentCreationTask, error) {
	// TR has no torrent-creation RPC; task tracking is qBittorrent-only.
	return nil, nil
}

// ---------------------------------------------------------------------------
// Trackers (single + bulk)
// ---------------------------------------------------------------------------

func (m *Manager) AddTorrentTrackers(ctx context.Context, instanceID int, hash, urls string) error {
	w, err := m.getClient(ctx, instanceID)
	if err != nil {
		return err
	}
	add := splitTrackerList(urls)
	if len(add) == 0 {
		return nil
	}
	torrents, err := w.tr.TorrentGetHashes(ctx, []string{"id", "trackers", "trackerList"}, []string{hash})
	if err != nil {
		return err
	}
	if len(torrents) == 0 || torrents[0].ID == nil {
		return fmt.Errorf("transmission: torrent %s not found", hash)
	}
	merged := mergeTrackerLists(trackerURLs(torrents[0]), add)
	joined := strings.Join(merged, "\n")
	return w.tr.TorrentSet(ctx, tr.TorrentSetPayload{IDs: []int64{*torrents[0].ID}, TrackerList: []string{joined}})
}

func (m *Manager) RemoveTorrentTrackers(ctx context.Context, instanceID int, hash, urls string) error {
	w, err := m.getClient(ctx, instanceID)
	if err != nil {
		return err
	}
	remove := splitTrackerList(urls)
	if len(remove) == 0 {
		return nil
	}
	torrents, err := w.tr.TorrentGetHashes(ctx, []string{"id", "trackers", "trackerList"}, []string{hash})
	if err != nil {
		return err
	}
	if len(torrents) == 0 || torrents[0].ID == nil {
		return fmt.Errorf("transmission: torrent %s not found", hash)
	}
	existing := trackerURLs(torrents[0])
	kept := make([]string, 0, len(existing))
	for _, u := range existing {
		if !slices.Contains(remove, u) {
			kept = append(kept, u)
		}
	}
	joined := strings.Join(kept, "\n")
	return w.tr.TorrentSet(ctx, tr.TorrentSetPayload{IDs: []int64{*torrents[0].ID}, TrackerList: []string{joined}})
}

func (m *Manager) EditTorrentTracker(ctx context.Context, instanceID int, hash, oldURL, newURL string) error {
	w, err := m.getClient(ctx, instanceID)
	if err != nil {
		return err
	}
	torrents, err := w.tr.TorrentGetHashes(ctx, []string{"id", "trackers", "trackerList"}, []string{hash})
	if err != nil {
		return err
	}
	if len(torrents) == 0 || torrents[0].ID == nil {
		return fmt.Errorf("transmission: torrent %s not found", hash)
	}
	existing := trackerURLs(torrents[0])
	replaced := false
	for i, u := range existing {
		if u == oldURL {
			existing[i] = newURL
			replaced = true
			break
		}
	}
	if !replaced {
		return nil
	}
	joined := strings.Join(existing, "\n")
	return w.tr.TorrentSet(ctx, tr.TorrentSetPayload{IDs: []int64{*torrents[0].ID}, TrackerList: []string{joined}})
}

func (m *Manager) BulkEditTrackers(ctx context.Context, instanceID int, hashes []string, oldURL, newURL string) error {
	for _, hash := range hashes {
		if err := m.EditTorrentTracker(ctx, instanceID, hash, oldURL, newURL); err != nil {
			return err
		}
	}
	return nil
}

func (m *Manager) BulkAddTrackers(ctx context.Context, instanceID int, hashes []string, urls string) error {
	for _, hash := range hashes {
		if err := m.AddTorrentTrackers(ctx, instanceID, hash, urls); err != nil {
			return err
		}
	}
	return nil
}

func (m *Manager) BulkRemoveTrackers(ctx context.Context, instanceID int, hashes []string, urls string) error {
	for _, hash := range hashes {
		if err := m.RemoveTorrentTrackers(ctx, instanceID, hash, urls); err != nil {
			return err
		}
	}
	return nil
}

// ---------------------------------------------------------------------------
// Instance-level
// ---------------------------------------------------------------------------

func (m *Manager) GetCategories(ctx context.Context, instanceID int) (map[string]qbt.Category, error) {
	w, err := m.getClient(ctx, instanceID)
	if err != nil {
		return nil, err
	}
	torrents, err := w.tr.TorrentGet(ctx, []string{"labels", "downloadDir"}, nil)
	if err != nil {
		return nil, err
	}
	return mapTRCategories(torrents), nil
}

func (m *Manager) GetTags(ctx context.Context, instanceID int) ([]string, error) {
	w, err := m.getClient(ctx, instanceID)
	if err != nil {
		return nil, err
	}
	torrents, err := w.tr.TorrentGet(ctx, []string{"labels"}, nil)
	if err != nil {
		return nil, err
	}
	return mapTRTags(torrents), nil
}

func (m *Manager) GetAppPreferences(ctx context.Context, instanceID int) (qbt.AppPreferences, error) {
	w, err := m.getClient(ctx, instanceID)
	if err != nil {
		return qbt.AppPreferences{}, err
	}
	args, err := w.tr.SessionArgumentsGetAll(ctx)
	if err != nil {
		return qbt.AppPreferences{}, err
	}
	return mapAppPreferences(args), nil
}

func (m *Manager) AwaitAdded(ctx context.Context, instanceID int, hashes []infohash.Hash) error {
	w, err := m.getClient(ctx, instanceID)
	if err != nil {
		return err
	}
	if len(hashes) == 0 {
		return nil
	}
	strHashes := make([]string, 0, len(hashes))
	for _, h := range hashes {
		strHashes = append(strHashes, h.String())
	}

	// torrent-add is synchronous in TR, so the torrents normally exist
	// immediately; poll briefly in case the daemon is slow to register them.
	const attempts = 10
	for range attempts {
		torrents, err := w.tr.TorrentGetHashes(ctx, []string{"id"}, strHashes)
		if err != nil {
			return err
		}
		if len(torrents) >= len(strHashes) {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
	return fmt.Errorf("transmission: torrents not found after %d attempts", attempts)
}

func (m *Manager) GetActiveTaskCount(ctx context.Context, instanceID int) int {
	w, err := m.getClient(ctx, instanceID)
	if err != nil {
		return 0
	}
	stats, err := w.tr.SessionStats(ctx)
	if err != nil {
		return 0
	}
	return int(stats.ActiveTorrentCount)
}

func (m *Manager) AddPeersToTorrents(ctx context.Context, instanceID int, hashes []string, peers []string) error {
	// TR has no peer-add RPC; peers arrive via the tracker. No-op.
	return nil
}

func (m *Manager) BanPeers(ctx context.Context, instanceID int, peers []string) error {
	// TR has no peer ban; no-op.
	return nil
}

func (m *Manager) GetActiveTrackers(ctx context.Context, instanceID int) (qbi.ActiveTrackers, error) {
	// TR does not expose a tracker registry; return an empty set.
	return qbi.ActiveTrackers{}, nil
}

func (m *Manager) CreateTorrent(ctx context.Context, instanceID int, params qbt.TorrentCreationParams) (*qbt.TorrentCreationTaskResponse, error) {
	// TR has no torrent-creation RPC.
	return nil, fmt.Errorf("transmission: torrent creation is not supported by Transmission")
}

func (m *Manager) GetTorrentCreationFile(ctx context.Context, instanceID int, taskID string) ([]byte, error) {
	return nil, fmt.Errorf("transmission: torrent creation is not supported by Transmission")
}

func (m *Manager) DeleteTorrentCreationTask(ctx context.Context, instanceID int, taskID string) error {
	return nil
}

func (m *Manager) CheckChange(ctx context.Context, instanceID int, change qbi.Change, actor qbi.Actor) error {
	// TR has no change notification gate; accept everything.
	return nil
}

func (m *Manager) GetDirectoryContentCtx(ctx context.Context, instanceID int, dirPath string, mode qbt.DirectoryContentMode, withMetadata bool) (any, error) {
	// TR has no directory listing RPC (that is a qBittorrent filesystem API).
	return nil, fmt.Errorf("transmission: directory listing is not supported by Transmission")
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

// idsForHashes resolves hashes to torrent ids via torrent-get.
func (w *clientWrapper) idsForHashes(ctx context.Context, hashes []string) ([]int64, error) {
	torrents, err := w.tr.TorrentGetHashes(ctx, []string{"id"}, hashes)
	if err != nil {
		return nil, err
	}
	ids := make([]int64, 0, len(torrents))
	for i := range torrents {
		if torrents[i].ID != nil {
			ids = append(ids, *torrents[i].ID)
		}
	}
	if len(ids) == 0 {
		return nil, fmt.Errorf("transmission: no torrents found for %d hashes", len(hashes))
	}
	return ids, nil
}

// editLabelsForHashes rewrites the labels of the given torrents: it reads
// id+labels, applies fn, and writes back only when the result changed.
func (w *clientWrapper) editLabelsForHashes(ctx context.Context, hashes []string, fn func([]string) []string) error {
	if len(hashes) == 0 {
		return nil
	}
	torrents, err := w.tr.TorrentGetHashes(ctx, []string{"id", "labels"}, hashes)
	if err != nil {
		return err
	}
	for i := range torrents {
		if torrents[i].ID == nil {
			continue
		}
		newLabels := fn(torrents[i].Labels)
		if slices.Equal(newLabels, torrents[i].Labels) {
			continue
		}
		if err := w.tr.TorrentSet(ctx, tr.TorrentSetPayload{IDs: []int64{*torrents[i].ID}, Labels: newLabels}); err != nil {
			return err
		}
	}
	return nil
}

// fetchLocations asks torrent-get for "location" per hash. TR 4.0 does not
// serve the field (it was added to torrent-get in TR 4.1), so failures are
// ignored and callers fall back to the downloadDir.
func fetchLocations(ctx context.Context, w *clientWrapper, torrents []tr.Torrent) map[string]string {
	locations := make(map[string]string, len(torrents))
	hashes := make([]string, 0, len(torrents))
	for i := range torrents {
		if torrents[i].HashString != nil {
			hashes = append(hashes, strings.ToLower(*torrents[i].HashString))
		}
	}
	if len(hashes) == 0 {
		return locations
	}

	var result []struct {
		HashString *string `json:"hashString"`
		Location   *string `json:"location"`
	}
	if err := w.raw.call(ctx, "torrent-get", map[string]any{
		"fields": []string{"hashString", "location"},
		"ids":    hashes,
	}, &result); err != nil {
		return locations
	}
	for _, item := range result {
		if item.HashString != nil && item.Location != nil && *item.Location != "" {
			locations[strings.ToLower(*item.HashString)] = *item.Location
		}
	}
	return locations
}

// fetchSessionInfo builds the server state and app info from
// session-stats + session-arguments + free-space, best-effort.
func fetchSessionInfo(ctx context.Context, w *clientWrapper) (*qbt.ServerState, *qbi.AppInfo) {
	args, aerr := w.tr.SessionArgumentsGetAll(ctx)
	var appInfo *qbi.AppInfo
	if aerr == nil {
		appInfo = mapAppInfo(args)
	}

	stats, serr := w.tr.SessionStats(ctx)
	if serr != nil {
		return nil, appInfo
	}

	var freeSpace int64
	if aerr == nil && args.DownloadDir != nil {
		if fs, _, ferr := w.tr.FreeSpace(ctx, *args.DownloadDir); ferr == nil {
			freeSpace = int64(uint64(fs))
		}
	}
	return mapServerState(stats, args, freeSpace), appInfo
}

// countActiveTasks counts torrents that are actively transferring or
// checking, mirroring qBittorrent's active-task notion.
func countActiveTasks(rows []*qbt.Torrent) int {
	count := 0
	for _, row := range rows {
		switch row.State {
		case qbt.TorrentStateDownloading, qbt.TorrentStateForcedDl,
			qbt.TorrentStateUploading, qbt.TorrentStateForcedUp,
			qbt.TorrentStateCheckingDl, qbt.TorrentStateCheckingUp,
			qbt.TorrentStateCheckingResumeData,
			qbt.TorrentStateMetaDl, qbt.TorrentStateAllocating:
			count++
		}
	}
	return count
}

// filterByExprTR evaluates a qBittorrent-style filter expression against the
// mapped rows. The audience gate is qBittorrent-specific; expressions run
// against qbt.Torrent directly.
func filterByExprTR(rows []*qbt.Torrent, exprSrc string) ([]*qbt.Torrent, string) {
	ast, err := expr.Compile(exprSrc, expr.Env(qbt.Torrent{}), expr.AsBool())
	if err != nil {
		return nil, err.Error()
	}
	out := make([]*qbt.Torrent, 0, len(rows))
	for _, row := range rows {
		ok, err := expr.Run(ast, row)
		if err != nil {
			return nil, err.Error()
		}
		if b, isBool := ok.(bool); isBool && b {
			out = append(out, row)
		}
	}
	return out, ""
}

// splitLabels splits the labels convention: head is the category slot
// (labels[0]), rest the tag slots.
func splitLabels(labels []string) (head, rest []string) {
	if len(labels) == 0 {
		return nil, nil
	}
	return labels[:1], labels[1:]
}

// splitTrackerList splits a tracker URL list on newlines and commas.
func splitTrackerList(s string) []string {
	fields := strings.FieldsFunc(s, func(r rune) bool { return r == '\n' || r == '\r' || r == ',' })
	out := make([]string, 0, len(fields))
	for _, f := range fields {
		if f = strings.TrimSpace(f); f != "" {
			out = append(out, f)
		}
	}
	return out
}

// mergeTrackerLists appends the new URLs to the existing ones, dropping
// duplicates and preserving order.
func mergeTrackerLists(existing, add []string) []string {
	out := slices.Clone(existing)
	for _, u := range add {
		if !slices.Contains(out, u) {
			out = append(out, u)
		}
	}
	return out
}

// trackerURLs extracts the announce URLs of a torrent, preferring the
// trackerList string when present.
func trackerURLs(t tr.Torrent) []string {
	if t.TrackerList != nil && *t.TrackerList != "" {
		return splitTrackerList(*t.TrackerList)
	}
	out := make([]string, 0, len(t.Trackers))
	for _, tk := range t.Trackers {
		if tk.Announce != "" {
			out = append(out, tk.Announce)
		}
	}
	return out
}

// GetTrackerHealthSnapshot and InstanceSnapshot back the unregistered-tracker
// warning path; Transmission has no equivalent feeds, so both report empty.
func (m *Manager) GetTrackerHealthSnapshot(instanceID int) *qbi.TrackerHealthSnapshot {
	return nil
}

func (m *Manager) InstanceSnapshot(ctx context.Context, instanceID int) *qbt.SyncSnapshot {
	return nil
}
