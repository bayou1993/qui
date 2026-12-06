// Copyright (c) 2025-2026, s0up and the autobrr contributors.
// SPDX-License-Identifier: GPL-2.0-or-later

package transmission

import (
	"cmp"
	"reflect"
	"slices"
	"strings"

	qbt "github.com/autobrr/go-qbittorrent"

	qbi "github.com/autobrr/qui/internal/qbittorrent"
	"github.com/autobrr/qui/pkg/stringutils"
)

// trTorrentSortFields mirrors internal/qbittorrent torrentSortFields: a
// reflection map of sortable qbt.Torrent fields keyed by their json tags.
var trTorrentSortFields = func() map[string]int {
	typ := reflect.TypeFor[qbt.Torrent]()
	fields := make(map[string]int, typ.NumField())
	for i := range typ.NumField() {
		field := typ.Field(i)
		name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
		if name == "" || name == "-" {
			continue
		}
		if k := field.Type.Kind(); k == reflect.Int64 || k == reflect.Float64 || k == reflect.Bool || k == reflect.String {
			fields[name] = i
		}
	}
	return fields
}()

// trTorrentStateSortOrder mirrors internal/qbittorrent torrentStateSortOrder.
var trTorrentStateSortOrder = map[qbt.TorrentState]int{
	qbt.TorrentStateDownloading:        20,
	qbt.TorrentStateMetaDl:             21,
	qbt.TorrentStateForcedDl:           22,
	qbt.TorrentStateAllocating:         23,
	qbt.TorrentStateCheckingDl:         24,
	qbt.TorrentStateQueuedDl:           25,
	qbt.TorrentStateStalledDl:          30,
	qbt.TorrentStateUploading:          40,
	qbt.TorrentStateForcedUp:           41,
	qbt.TorrentStateStoppedDl:          42,
	qbt.TorrentStateStoppedUp:          43,
	qbt.TorrentStateQueuedUp:           44,
	qbt.TorrentStateStalledUp:          45,
	qbt.TorrentStatePausedDl:           50,
	qbt.TorrentStatePausedUp:           51,
	qbt.TorrentStateCheckingUp:         60,
	qbt.TorrentStateCheckingResumeData: 61,
	qbt.TorrentStateMoving:             70,
	qbt.TorrentStateError:              80,
	qbt.TorrentStateMissingFiles:       81,
}

func trStateSortPriority(state qbt.TorrentState) int {
	if priority, ok := trTorrentStateSortOrder[state]; ok {
		return priority
	}
	return 1000
}

// sortTR mirrors SyncManager.sortTorrents for Transmission rows. Tracker
// health and tracker display names do not exist for Transmission, so the
// state and tracker orders skip those tiers and the tie-break is the hash.
func sortTR(rows []*qbt.Torrent, column string, desc bool) {
	sortByIndexTR(rows, trOrder(rows, column, desc, func(a, b int) int { return a - b }))
}

func trOrder(rows []*qbt.Torrent, column string, desc bool, tie func(a, b int) int) func(a, b int) int {
	switch column {
	case "name":
		lowered := make([]string, len(rows))
		for i, t := range rows {
			lowered[i] = strings.ToLower(t.Name)
		}
		return func(a, b int) int {
			result := strings.Compare(lowered[a], lowered[b])
			if result == 0 {
				result = strings.Compare(rows[a].Name, rows[b].Name)
			}
			if result == 0 {
				result = strings.Compare(rows[a].Hash, rows[b].Hash)
			}
			if result == 0 {
				return tie(a, b)
			}
			return trFlipIf(desc, result)
		}
	case "state":
		return trStateOrder(rows, desc, tie)
	case "tracker":
		return trTrackerOrder(rows, desc, tie)
	case "priority":
		return func(a, b int) int {
			pa, pb := rows[a].Priority, rows[b].Priority
			switch {
			case pa == 0 && pb == 0:
			case pa == 0:
				return 1
			case pb == 0:
				return -1
			case pa != pb:
				return trFlipIf(desc, cmp.Compare(pb, pa))
			}
			return trCompareHashThenTie(rows, a, b, tie)
		}
	case "eta":
		const infinityETA int64 = 8640000
		return func(a, b int) int {
			ea, eb := rows[a].ETA, rows[b].ETA
			switch {
			case ea == infinityETA && eb == infinityETA:
			case ea == infinityETA:
				return 1
			case eb == infinityETA:
				return -1
			case ea != eb:
				return trFlipIf(desc, cmp.Compare(ea, eb))
			}
			return trCompareHashThenTie(rows, a, b, tie)
		}
	case "last_activity":
		return trTimestampOrder(rows, desc, tie, func(t *qbt.Torrent) int64 { return t.LastActivity / 60 })
	case "added_on":
		return trTimestampOrder(rows, desc, tie, func(t *qbt.Torrent) int64 { return t.AddedOn })
	case "completion_on":
		return trTimestampOrder(rows, desc, tie, func(t *qbt.Torrent) int64 { return qbi.NormalizeCompletionTimestamp(t.CompletionOn) })
	case "seen_complete":
		return trTimestampOrder(rows, desc, tie, func(t *qbt.Torrent) int64 { return qbi.NormalizeCompletionTimestamp(t.SeenComplete) })
	}

	index, ok := trTorrentSortFields[column]
	if !ok {
		index = trTorrentSortFields["name"]
	}
	field := func(i int) reflect.Value { return reflect.ValueOf(rows[i]).Elem().Field(index) }
	switch reflect.TypeFor[qbt.Torrent]().Field(index).Type.Kind() {
	case reflect.String:
		return trFieldOrder(rows, desc, tie, func(i int) string { return field(i).String() })
	case reflect.Float64:
		return trFieldOrder(rows, desc, tie, func(i int) float64 { return field(i).Float() })
	case reflect.Bool:
		return trFieldOrder(rows, desc, tie, func(i int) int {
			if field(i).Bool() {
				return 1
			}
			return 0
		})
	default:
		return trFieldOrder(rows, desc, tie, func(i int) int64 { return field(i).Int() })
	}
}

func trFieldOrder[K cmp.Ordered](rows []*qbt.Torrent, desc bool, tie func(a, b int) int, key func(int) K) func(a, b int) int {
	keys := make([]K, len(rows))
	for i := range keys {
		keys[i] = key(i)
	}
	return func(a, b int) int {
		result := cmp.Compare(keys[a], keys[b])
		if result == 0 {
			result = strings.Compare(rows[a].Hash, rows[b].Hash)
		}
		if result == 0 {
			return tie(a, b)
		}
		return trFlipIf(desc, result)
	}
}

func trFlipIf(desc bool, result int) int {
	if desc {
		return -result
	}
	return result
}

func trCompareHashThenTie(rows []*qbt.Torrent, a, b int, tie func(a, b int) int) int {
	if result := strings.Compare(rows[a].Hash, rows[b].Hash); result != 0 {
		return result
	}
	return tie(a, b)
}

// trStateOrder mirrors the qBittorrent state order without the tracker-health
// tier: state priority, then lowercased state label, then newest-added, then
// case-folded name, then hash.
func trStateOrder(rows []*qbt.Torrent, desc bool, tie func(a, b int) int) func(a, b int) int {
	keys := make([]int, len(rows))
	labels := make(map[qbt.TorrentState]string, 16)
	for i, t := range rows {
		label, ok := labels[t.State]
		if !ok {
			label = strings.ToLower(string(t.State))
			labels[t.State] = label
		}
		keys[i] = trStateSortPriority(t.State)
		_ = label
	}
	labelOf := func(i int) string {
		label, _ := labels[rows[i].State]
		return label
	}

	return func(a, b int) int {
		result := keys[a] - keys[b]
		if result == 0 {
			result = strings.Compare(labelOf(a), labelOf(b))
		}
		if result == 0 {
			if rows[a].AddedOn != rows[b].AddedOn {
				result = cmp.Compare(rows[b].AddedOn, rows[a].AddedOn)
			} else {
				result = stringutils.CompareFold(rows[a].Name, rows[b].Name)
			}
		}
		if result == 0 {
			return trCompareHashThenTie(rows, a, b, tie)
		}
		return trFlipIf(desc, result)
	}
}

type trTrackerSortKey struct {
	hasDomain  bool
	domain     string
	normalized string
	hash       string
}

// trTrackerOrder mirrors the qBittorrent tracker order without the custom
// display-name map (Transmission has no tracker names): torrents with a
// resolvable tracker domain sort first, ordered by domain, then by the raw
// tracker string, then hash.
func trTrackerOrder(rows []*qbt.Torrent, desc bool, tie func(a, b int) int) func(a, b int) int {
	keys := make([]trTrackerSortKey, len(rows))
	for i, torrent := range rows {
		keys[i] = trTrackerSortKeyFor(torrent)
	}

	return func(a, b int) int {
		ka, kb := &keys[a], &keys[b]
		if ka.hasDomain != kb.hasDomain {
			if ka.hasDomain {
				return -1
			}
			return 1
		}

		result := strings.Compare(ka.domain, kb.domain)
		if result == 0 {
			result = strings.Compare(ka.normalized, kb.normalized)
		}
		if result == 0 {
			result = strings.Compare(ka.hash, kb.hash)
		}
		if result == 0 {
			return tie(a, b)
		}
		return trFlipIf(desc, result)
	}
}

func trTrackerSortKeyFor(torrent *qbt.Torrent) trTrackerSortKey {
	key := trTrackerSortKey{hash: torrent.Hash}

	candidates := make([]string, 0, len(torrent.Trackers)+1)
	if torrent.Tracker != "" {
		candidates = append(candidates, torrent.Tracker)
	}
	for _, tracker := range torrent.Trackers {
		candidates = append(candidates, tracker.Url)
	}

	for _, candidate := range candidates {
		candidate = strings.TrimSpace(candidate)
		if candidate == "" {
			continue
		}
		lowerCandidate := strings.ToLower(candidate)
		if key.normalized == "" {
			key.normalized = lowerCandidate
		}
		domain := strings.ToLower(qbi.ExtractDomainFromURL(candidate))
		if domain == "" || domain == "unknown" {
			continue
		}
		key.hasDomain = true
		key.domain = domain
		break
	}

	if key.normalized == "" {
		key.normalized = key.hash
	}
	return key
}

func trTimestampOrder(rows []*qbt.Torrent, desc bool, tie func(a, b int) int, timestamp func(*qbt.Torrent) int64) func(a, b int) int {
	keys := make([]int64, len(rows))
	for i, t := range rows {
		keys[i] = timestamp(t)
	}

	return func(a, b int) int {
		if keys[a] != keys[b] {
			if desc {
				return cmp.Compare(keys[b], keys[a])
			}
			return cmp.Compare(keys[a], keys[b])
		}
		pa, pb := trStateSortPriority(rows[a].State), trStateSortPriority(rows[b].State)
		if pa != pb {
			return cmp.Compare(pa, pb)
		}
		if result := stringutils.CompareFold(rows[a].Name, rows[b].Name); result != 0 {
			return result
		}
		return trCompareHashThenTie(rows, a, b, tie)
	}
}

// sortByIndexTR mirrors internal/qbittorrent sortByIndex: sort a permutation
// of indices, then apply the permutation in place.
func sortByIndexTR[T any](torrents []T, compare func(aIdx, bIdx int) int) {
	indices := make([]int, len(torrents))
	for idx := range indices {
		indices[idx] = idx
	}

	slices.SortFunc(indices, compare)

	targets := make([]int, len(indices))
	for newPos, oldPos := range indices {
		targets[oldPos] = newPos
	}

	for i := range targets {
		for targets[i] != i {
			j := targets[i]
			torrents[i], torrents[j] = torrents[j], torrents[i]
			targets[i], targets[j] = targets[j], targets[i]
		}
	}
}
