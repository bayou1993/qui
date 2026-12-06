// Copyright (c) 2025-2026, s0up and the autobrr contributors.
// SPDX-License-Identifier: GPL-2.0-or-later

package transmission

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	qbt "github.com/autobrr/go-qbittorrent"
	tr "github.com/hekmon/transmissionrpc/v3"

	qbi "github.com/autobrr/qui/internal/qbittorrent"
)

// listFields are the torrent-get fields ListTorrents fetches. They are enough
// for the grid, filters, sorting and statistics. "pieces" is deliberately
// excluded: it is a base64 bitfield per torrent and dominates the payload at
// scale; the per-torrent endpoints (GetTorrentProperties, GetTorrentPieceStates)
// fetch it on demand instead.
var listFields = []string{
	"id",
	"hashString",
	"name",
	"totalSize",
	"sizeWhenDone",
	"haveValid",
	"leftUntilDone",
	"percentDone",
	"percentComplete",
	"status",
	"isStalled",
	"error",
	"errorString",
	"labels",
	"downloadDir",
	"activityDate",
	"addedDate",
	"doneDate",
	"startDate",
	"eta",
	"etaIdle",
	"rateDownload",
	"rateUpload",
	"uploadLimit",
	"uploadLimited",
	"downloadLimit",
	"downloadLimited",
	"uploadedEver",
	"downloadedEver",
	"corruptEver",
	"uploadRatio",
	"seedRatioLimit",
	"seedRatioMode",
	"seedIdleLimit",
	"seedIdleMode",
	"peersConnected",
	"peersSendingToUs",
	"peersGettingFromUs",
	"peersFrom",
	"peer-limit",
	"queuePosition",
	"bandwidthPriority",
	"isPrivate",
	"magnetLink",
	"comment",
	"creator",
	"dateCreated",
	"pieceCount",
	"pieceSize",
	"trackers",
	"trackerStats",
	"metadataPercentComplete",
	"isFinished",
	"desiredAvailable",
	"webseeds",
	"file-count",
	"group",
}

// detailFields adds the per-torrent detail fields (files, pieces,
// priorities) used by GetTorrentProperties, GetTorrentFiles and
// GetTorrentPieceStates. Peers are fetched separately by GetTorrentPeers.
var detailFields = append([]string{
	"files",
	"fileStats",
	"pieces",
	"priorities",
	"wanted",
}, listFields...)

// exportFields adds pieces and files so buildTorrentFile can reconstruct
// the original .torrent for ExportTorrent.
var exportFields = append(slices.Clone(listFields), "pieces", "files")

// mapTRStatus translates a Transmission status code into a qBittorrent
// torrent state. The TR 4.0 rpc-spec status table:
//
//	0 stopped, 1 queued-for-check, 2 checking, 3 queued-to-download,
//	4 downloading, 5 queued-to-seed, 6 seeding, 7 isolated.
//
// qBittorrent splits stopped/checking into download vs upload halves using
// completion, and treats a seeding torrent with no peers as stalled.
func mapTRStatus(status tr.TorrentStatus, percentDone float64, isStalled bool) qbt.TorrentState {
	complete := percentDone >= 1
	switch status {
	case tr.TorrentStatusStopped:
		if complete {
			return qbt.TorrentStatePausedUp
		}
		return qbt.TorrentStatePausedDl
	case tr.TorrentStatusCheckWait, tr.TorrentStatusCheck:
		if complete {
			return qbt.TorrentStateCheckingUp
		}
		return qbt.TorrentStateCheckingDl
	case tr.TorrentStatusDownloadWait:
		return qbt.TorrentStateQueuedDl
	case tr.TorrentStatusDownload:
		return qbt.TorrentStateDownloading
	case tr.TorrentStatusSeedWait:
		return qbt.TorrentStateQueuedUp
	case tr.TorrentStatusSeed:
		if isStalled {
			return qbt.TorrentStateStalledUp
		}
		return qbt.TorrentStateUploading
	default:
		// TorrentStatusIsolated (7): a seeding torrent with no metadata
		// source; TR 4.0 never reports it, so keep the row visible.
		return qbt.TorrentStateUnknown
	}
}

// mapTRTorrent converts a hekmon torrent into the qbt.Torrent shape the
// handlers and the web UI expect. Fields without a Transmission equivalent
// stay zero-valued; see the package comment for the gap list.
//
// location is the torrent's content path when known (TR 4.1+); otherwise the
// downloadDir is used as the save path.
func mapTRTorrent(t tr.Torrent, location string) *qbt.Torrent {
	out := &qbt.Torrent{}

	if t.HashString != nil {
		out.Hash = strings.ToLower(*t.HashString)
		out.InfohashV1 = out.Hash
	}
	if t.Name != nil {
		out.Name = *t.Name
	}

	var totalSize, sizeWhenDone int64
	if t.TotalSize != nil {
		totalSize = int64(uint64(*t.TotalSize))
	}
	if t.SizeWhenDone != nil {
		sizeWhenDone = int64(uint64(*t.SizeWhenDone))
	}
	out.TotalSize = totalSize
	out.Size = totalSize
	if t.HaveValid != nil {
		out.Completed = *t.HaveValid
	}
	if out.Completed == 0 && sizeWhenDone > 0 && totalSize > 0 {
		out.Completed = totalSize - sizeWhenDone
	}
	// sizeWhenDone is TR's own "bytes left to download" figure, so it maps
	// straight onto AmountLeft.
	if sizeWhenDone > 0 {
		out.AmountLeft = sizeWhenDone
	}

	var percentDone float64
	if t.PercentDone != nil {
		percentDone = *t.PercentDone
	}
	// qBittorrent's Progress is 0..1; TR's percentDone already is too.
	out.Progress = percentDone

	isStalled := t.IsStalled != nil && *t.IsStalled
	out.State = mapTRStatus(trStatus(t), percentDone, isStalled)

	// Error state: TR reports errors as a numeric field plus a string;
	// qBittorrent surfaces them through the state.
	if t.Error != nil && *t.Error != 0 {
		out.HasTrackerError = true
		if out.State != qbt.TorrentStatePausedDl && out.State != qbt.TorrentStatePausedUp {
			out.State = qbt.TorrentStateError
		}
	}
	if t.Error != nil && *t.Error == 2 { // TR_ERROR_LOCAL_DATA
		out.State = qbt.TorrentStateMissingFiles
		out.HasTrackerError = false
	}

	// Speeds: TR reports B/s, qBittorrent reports B/s too.
	if t.RateDownload != nil {
		out.DlSpeed = *t.RateDownload
	}
	if t.RateUpload != nil {
		out.UpSpeed = *t.RateUpload
	}

	// Limits: TR uploadLimit/downloadLimit are KB/s, qBittorrent KiB/s — 1:1.
	if t.UploadLimit != nil {
		out.UpLimit = *t.UploadLimit
	}
	if t.UploadLimited != nil && *t.UploadLimited {
		out.UpLimit = max(out.UpLimit, 0)
	}
	if t.DownloadLimit != nil {
		out.DlLimit = *t.DownloadLimit
	}

	// Peer counts: TR has no num_seeds/num_leeches; approximate with
	// peersSendingToUs (seeding to us) and peersGettingFromUs.
	if t.PeersConnected != nil {
		out.ConnectionsCount = *t.PeersConnected
	}
	if t.PeersSendingToUs != nil {
		out.NumSeeds = *t.PeersSendingToUs
		out.NumComplete = *t.PeersSendingToUs
	}
	if t.PeersGettingFromUs != nil {
		out.NumLeechs = *t.PeersGettingFromUs
		out.NumIncomplete = *t.PeersGettingFromUs
	}
	out.ConnectionsLimit = -1
	if t.PeerLimit != nil {
		out.ConnectionsLimit = *t.PeerLimit
	}

	// Ratio: prefer TR's own, fall back to uploaded/downloaded.
	if t.UploadRatio != nil {
		out.Ratio = *t.UploadRatio
	} else if t.DownloadedEver != nil && *t.DownloadedEver > 0 && t.UploadedEver != nil {
		out.Ratio = float64(*t.UploadedEver) / float64(*t.DownloadedEver)
	}
	out.RatioLimit = 0
	if t.SeedRatioLimit != nil {
		out.RatioLimit = *t.SeedRatioLimit
	}
	if t.SeedRatioMode != nil {
		switch *t.SeedRatioMode {
		case tr.SeedRatioModeGlobal:
			out.ShareLimitsMode = "MatchAny"
		case tr.SeedRatioModeCustom:
			out.ShareLimitsMode = "MatchAny"
		case tr.SeedRatioModeNoRatio:
			out.ShareLimitsMode = "MatchAll"
		}
	}
	out.MaxRatio = out.RatioLimit

	// Seeding time: TR reports seconds as time.Duration.
	if t.TimeSeeding != nil {
		out.SeedingTime = int64(t.TimeSeeding.Seconds())
	}
	if t.SeedIdleMode != nil && *t.SeedIdleMode == 1 && t.SeedIdleLimit != nil {
		out.SeedingTimeLimit = int64(t.SeedIdleLimit.Seconds())
	}
	if t.TimeDownloading != nil {
		out.TimeActive = int64(t.TimeDownloading.Seconds())
	}
	out.AddedOn = unixTime(t.AddedDate)
	out.LastActivity = unixTime(t.ActivityDate)
	out.CompletionOn = unixTime(t.DoneDate)
	out.SeenComplete = out.CompletionOn

	if t.ETA != nil {
		out.ETA = *t.ETA
	}

	if t.Labels != nil {
		out.Tags = strings.Join(t.Labels, ", ")
		if len(t.Labels) > 0 {
			out.Category = t.Labels[0]
		}
	}

	// Save path: location when the server reports it (TR 4.1+), otherwise
	// the downloadDir.
	savePath := location
	if savePath == "" && t.DownloadDir != nil {
		savePath = *t.DownloadDir
	}
	out.SavePath = savePath
	out.ContentPath = savePath
	if savePath != "" && t.Name != nil {
		out.ContentPath = savePath + "/" + *t.Name
	}

	if t.MagnetLink != nil {
		out.MagnetURI = *t.MagnetLink
	}
	if t.IsPrivate != nil {
		out.Private = *t.IsPrivate
	}
	if t.Comment != nil {
		out.Comment = *t.Comment
	}
	if t.Creator != nil {
		out.CreatedBy = *t.Creator
	}
	out.CreationDate = int64(0)
	if t.DateCreated != nil {
		out.CreationDate = t.DateCreated.Unix()
	}

	// Trackers: qBittorrent's Tracker is the first tracker's URL; the rest
	// live in Trackers. TR 4.0 has no per-tracker status beyond
	// trackerStats, so status stays 0 (not contacted) and the stats are
	// folded into NumSeeds/NumLeechs when present.
	if len(t.Trackers) > 0 {
		out.Tracker = t.Trackers[0].Announce
	}
	out.TrackersCount = int64(len(t.Trackers))
	if len(t.Trackers) > 0 || len(t.TrackerStats) > 0 {
		out.Trackers = make([]qbt.TorrentTracker, 0, max(len(t.Trackers), len(t.TrackerStats)))
		seen := make(map[string]bool, len(t.Trackers))
		for _, tk := range t.Trackers {
			out.Trackers = append(out.Trackers, qbt.TorrentTracker{Url: tk.Announce})
			seen[tk.Announce] = true
		}
		for _, ts := range t.TrackerStats {
			if ts.Announce == "" || seen[ts.Announce] {
				continue
			}
			out.Trackers = append(out.Trackers, qbt.TorrentTracker{Url: ts.Announce})
			seen[ts.Announce] = true
		}
		for i, ts := range t.TrackerStats {
			if i < len(out.Trackers) && ts.SeederCount > 0 {
				out.Trackers[i].NumSeeds = int(ts.SeederCount)
				out.Trackers[i].NumLeechers = int(ts.LeecherCount)
				out.Trackers[i].NumPeers = int(ts.SeederCount + ts.LeecherCount)
			}
		}
	}

	// Pieces: TR has no pieces_have count field; count set bits when the
	// bitfield is present (only in detail fetches).
	if t.PieceCount != nil {
		out.PiecesNum = *t.PieceCount
	}
	if t.Pieces != nil && *t.Pieces != "" {
		out.PiecesHave = int64(countSetBits(*t.Pieces))
	}
	if t.PieceSize != nil {
		out.PieceSize = int64(uint64(*t.PieceSize))
	}

	// Downloaded/uploaded counters: TR's *Ever are cumulative across all
	// time; the session variants have no TR equivalent and stay 0.
	if t.DownloadedEver != nil {
		out.Downloaded = *t.DownloadedEver
	}
	if t.UploadedEver != nil {
		out.Uploaded = *t.UploadedEver
	}
	if t.CorruptEver != nil {
		out.TotalWasted = *t.CorruptEver
	}

	// Availability: TR reports an array; qBittorrent a single float. Use the
	// mean when present.
	if len(t.Availability) > 0 {
		var sum int64
		for _, a := range t.Availability {
			sum += a
		}
		out.Availability = float64(sum) / float64(len(t.Availability))
	}

	// Metadata state.
	hasMetadata := true
	if t.MetadataPercentComplete != nil {
		hasMetadata = *t.MetadataPercentComplete >= 1
		if !hasMetadata && out.State != qbt.TorrentStateError {
			out.State = qbt.TorrentStateMetaDl
		}
	}
	out.HasMetadata = &hasMetadata

	// Priority: TR's queuePosition is 0-based, qBittorrent's Priority is
	// 1-based with 0 = not queued.
	if t.QueuePosition != nil {
		out.Priority = int64(*t.QueuePosition + 1)
	}

	// Sequential download / first-last piece priority: TR has no equivalents.
	out.SequentialDownload = false
	out.FirstLastPiecePrio = false
	out.AutoManaged = false
	out.ForceStart = out.State == qbt.TorrentStateForcedDl || out.State == qbt.TorrentStateForcedUp
	out.SuperSeeding = false

	if hasMetadata {
		out.InfohashV2 = out.Hash
	}

	return out
}

// trStatus dereferences a hekmon status pointer.
func trStatus(t tr.Torrent) tr.TorrentStatus {
	if t.Status != nil {
		return *t.Status
	}
	return tr.TorrentStatusStopped
}

func unixTime(t *time.Time) int64 {
	if t == nil {
		return 0
	}
	return t.Unix()
}

// countSetBits counts the 1 bits in a base64 bitfield (Transmission "pieces").
func countSetBits(b64 string) int {
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return 0
	}
	count := 0
	for _, b := range raw {
		count += bitsOnesCount8(b)
	}
	return count
}

func bitsOnesCount8(b byte) int {
	count := 0
	for b != 0 {
		count += int(b & 1)
		b >>= 1
	}
	return count
}

// splitTags parses a qBittorrent tag string into a slice.
func splitTags(tags string) []string {
	if strings.TrimSpace(tags) == "" {
		return nil
	}
	parts := strings.Split(tags, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// labelsFromCategoryAndTags rebuilds the TR label list: category first, then
// tags. An empty category drops the first slot.
func labelsFromCategoryAndTags(labels []string, category string) []string {
	rest := slices.Clone(labels)
	if len(rest) > 0 {
		rest = rest[1:]
	}
	if category == "" {
		return rest
	}
	out := make([]string, 0, len(rest)+1)
	out = append(out, category)
	return append(out, rest...)
}

// mapTRPeers converts TR peers into the qbt.TorrentPeersResponse shape.
func mapTRPeers(peers []tr.Peer) *qbt.TorrentPeersResponse {
	resp := &qbt.TorrentPeersResponse{
		Peers:      make(map[string]qbt.TorrentPeer, len(peers)),
		FullUpdate: true,
		ShowFlags:  true,
	}
	for _, p := range peers {
		key := fmt.Sprintf("%s:%d", p.Address, p.Port)
		resp.Peers[key] = qbt.TorrentPeer{
			IP:        p.Address,
			Port:      int(p.Port),
			Client:    p.ClientName,
			Flags:     p.FlagStr,
			Progress:  p.Progress,
			DownSpeed: p.RateToClient,
			UpSpeed:   p.RateToPeer,
		}
	}
	return resp
}

// mapTRFiles converts TR files + fileStats into qbt.TorrentFiles.
// TR file priorities are 0=low 1=normal 2=high; qBittorrent uses
// 0=doNotDownload 1=normal 6=high 7=maximum.
func mapTRFiles(t tr.Torrent) *qbt.TorrentFiles {
	out := &qbt.TorrentFiles{}
	for i, f := range t.Files {
		tf := qbt.TorrentFile{
			Index: i,
			Name:  f.Name,
			Size:  f.Length,
		}
		if f.Length > 0 {
			tf.Progress = float32(f.BytesCompleted) / float32(f.Length)
			tf.IsSeed = f.BytesCompleted >= f.Length
		} else {
			tf.Progress = 0
		}
		tf.Priority = 1
		if i < len(t.FileStats) {
			stat := t.FileStats[i]
			switch {
			case !stat.Wanted:
				tf.Priority = 0
			case stat.Priority >= 2:
				tf.Priority = 6
			case stat.Priority == 0:
				tf.Priority = 1 // TR low ≈ qBittorrent normal (both download)
			}
			_ = stat
		}
		*out = append(*out, tf)
	}
	return out
}

// mapTRProperties converts a TR torrent into qbt.TorrentProperties.
func mapTRProperties(t tr.Torrent, location string) *qbt.TorrentProperties {
	out := &qbt.TorrentProperties{}
	out.Hash = strings.ToLower(derefString(t.HashString))
	out.InfohashV1 = out.Hash
	out.Name = derefString(t.Name)
	out.SavePath = location
	if out.SavePath == "" {
		out.SavePath = derefString(t.DownloadDir)
	}
	out.DownloadPath = out.SavePath
	out.Comment = derefString(t.Comment)
	out.CreatedBy = derefString(t.Creator)
	if t.DateCreated != nil {
		out.CreationDate = int(t.DateCreated.Unix())
	}
	if t.AddedDate != nil {
		out.AdditionDate = int(t.AddedDate.Unix())
	}
	if t.DoneDate != nil {
		out.CompletionDate = int(t.DoneDate.Unix())
	}
	if t.ActivityDate != nil {
		out.LastSeen = int(t.ActivityDate.Unix())
	}
	out.IsPrivate = t.IsPrivate != nil && *t.IsPrivate
	if t.TotalSize != nil {
		out.TotalSize = int64(uint64(*t.TotalSize))
	}
	if t.PieceSize != nil {
		out.PieceSize = int(int64(uint64(*t.PieceSize)))
	}
	if t.PieceCount != nil {
		out.PiecesNum = int(*t.PieceCount)
	}
	if t.Pieces != nil && *t.Pieces != "" {
		out.PiecesHave = countSetBits(*t.Pieces)
	}
	if t.RateDownload != nil {
		out.DlSpeed = int(*t.RateDownload)
	}
	if t.RateUpload != nil {
		out.UpSpeed = int(*t.RateUpload)
	}
	if t.UploadLimit != nil {
		out.UpLimit = int(*t.UploadLimit)
	}
	if t.DownloadLimit != nil {
		out.DlLimit = int(*t.DownloadLimit)
	}
	if t.PeersConnected != nil {
		out.NbConnections = int(*t.PeersConnected)
	}
	if t.PeerLimit != nil {
		out.NbConnectionsLimit = int(*t.PeerLimit)
	}
	if t.PeersSendingToUs != nil {
		out.Seeds = int(*t.PeersSendingToUs)
		out.SeedsTotal = out.Seeds
	}
	if t.PeersGettingFromUs != nil {
		out.Peers = int(*t.PeersGettingFromUs)
		out.PeersTotal = out.Peers
	}
	if t.DownloadedEver != nil {
		out.TotalDownloaded = *t.DownloadedEver
	}
	if t.UploadedEver != nil {
		out.TotalUploaded = *t.UploadedEver
	}
	if t.CorruptEver != nil {
		out.TotalWasted = *t.CorruptEver
	}
	if t.UploadRatio != nil {
		out.ShareRatio = *t.UploadRatio
	}
	if t.TimeSeeding != nil {
		out.SeedingTime = int(int64(t.TimeSeeding.Seconds()))
	}
	if t.TimeDownloading != nil || t.TimeSeeding != nil {
		elapsed := int64(0)
		if t.TimeDownloading != nil {
			elapsed += int64(t.TimeDownloading.Seconds())
		}
		if t.TimeSeeding != nil {
			elapsed += int64(t.TimeSeeding.Seconds())
		}
		out.TimeElapsed = int(elapsed)
	}
	if t.ETA != nil {
		out.Eta = int(*t.ETA)
	}
	out.Reannounce = 0
	out.DlSpeedAvg = 0
	out.UpSpeedAvg = 0
	out.TotalDownloadedSession = 0
	out.TotalUploadedSession = 0
	return out
}

func derefString(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// mapTRTrackers builds the per-torrent tracker list with qBittorrent-style
// status and seed/leech counts from trackerStats.
func mapTRTrackers(t tr.Torrent) []qbt.TorrentTracker {
	statsByAnnounce := make(map[string]tr.TrackerStats, len(t.TrackerStats))
	for _, ts := range t.TrackerStats {
		if ts.Announce != "" {
			statsByAnnounce[ts.Announce] = ts
		}
	}

	out := make([]qbt.TorrentTracker, 0, len(t.Trackers))
	for _, tk := range t.Trackers {
		tt := qbt.TorrentTracker{Url: tk.Announce, Status: qbt.TrackerStatusNotContacted}
		if ts, ok := statsByAnnounce[tk.Announce]; ok {
			switch {
			case ts.HasAnnounced && ts.LastAnnounceSucceeded:
				tt.Status = qbt.TrackerStatusOK
			case ts.HasAnnounced:
				tt.Status = qbt.TrackerStatusNotWorking
			}
			tt.NumSeeds = int(ts.SeederCount)
			tt.NumLeechers = int(ts.LeecherCount)
			tt.NumPeers = int(ts.SeederCount + ts.LeecherCount)
			tt.NumDownloaded = int(ts.DownloadCount)
		}
		out = append(out, tt)
	}

	// Announce-only stats (backup trackers etc.) not present in trackers.
	for _, ts := range t.TrackerStats {
		if ts.Announce == "" {
			continue
		}
		if slices.ContainsFunc(out, func(tt qbt.TorrentTracker) bool { return tt.Url == ts.Announce }) {
			continue
		}
		out = append(out, qbt.TorrentTracker{Url: ts.Announce, Status: qbt.TrackerStatusNotContacted})
	}
	return out
}

// mapServerState converts TR session stats + arguments into qbt.ServerState.
func mapServerState(stats tr.SessionStats, args tr.SessionArguments, freeSpace int64) *qbt.ServerState {
	out := &qbt.ServerState{
		AlltimeDl:         stats.CumulativeStats.DownloadedBytes,
		AlltimeUl:         stats.CumulativeStats.UploadedBytes,
		DlInfoData:        stats.CurrentStats.DownloadedBytes,
		DlInfoSpeed:       stats.DownloadSpeed,
		UpInfoData:        stats.CurrentStats.UploadedBytes,
		UpInfoSpeed:       stats.UploadSpeed,
		FreeSpaceOnDisk:   freeSpace,
		ConnectionStatus:  "connected",
		UseAltSpeedLimits: args.AltSpeedEnabled != nil && *args.AltSpeedEnabled,
		Queueing: (args.DownloadQueueEnabled != nil && *args.DownloadQueueEnabled) ||
			(args.SeedQueueEnabled != nil && *args.SeedQueueEnabled),
	}
	// TR speed limits are KB/s; qBittorrent reports bytes/s.
	if args.SpeedLimitDown != nil {
		out.DlRateLimit = *args.SpeedLimitDown * 1024
	}
	if args.SpeedLimitUp != nil {
		out.UpRateLimit = *args.SpeedLimitUp * 1024
	}
	if args.SeedRatioLimit != nil {
		out.GlobalRatio = formatRatio(*args.SeedRatioLimit)
	}
	return out
}

// mapAppInfo converts TR session arguments into qbi.AppInfo.
func mapAppInfo(args tr.SessionArguments) *qbi.AppInfo {
	out := &qbi.AppInfo{}
	if args.Version != nil {
		out.Version = *args.Version
	}
	if args.RPCVersionSemVer != nil {
		out.WebAPIVersion = *args.RPCVersionSemVer
	}
	return out
}

// mapAppPreferences converts TR session arguments into qbt.AppPreferences.
func mapAppPreferences(args tr.SessionArguments) qbt.AppPreferences {
	out := qbt.AppPreferences{}
	if args.DownloadDir != nil {
		out.SavePath = *args.DownloadDir
	}
	if args.IncompleteDir != nil {
		out.TempPath = *args.IncompleteDir
	}
	if args.IncompleteDirEnabled != nil {
		out.TempPathEnabled = *args.IncompleteDirEnabled
	}
	if args.RenamePartialFiles != nil {
		out.IncompleteFilesExt = *args.RenamePartialFiles
	}
	out.AutoTmmEnabled = false
	out.TorrentContentLayout = "Original"
	return out
}

// mapTRCategories synthesizes the category map from observed labels: each
// distinct first label is a category whose SavePath comes from the first
// torrent carrying it. TR has no persistent category registry.
func mapTRCategories(torrents []tr.Torrent) map[string]qbt.Category {
	cats := make(map[string]qbt.Category)
	for _, t := range torrents {
		if len(t.Labels) == 0 {
			continue
		}
		name := t.Labels[0]
		if _, ok := cats[name]; ok {
			continue
		}
		cat := qbt.Category{Name: name}
		if t.DownloadDir != nil {
			cat.SavePath = *t.DownloadDir
		}
		cats[name] = cat
	}
	return cats
}

// mapTRTags collects every label beyond the first (the tag slots) across all
// torrents, sorted.
func mapTRTags(torrents []tr.Torrent) []string {
	seen := make(map[string]bool)
	tags := []string{}
	for _, t := range torrents {
		if len(t.Labels) < 2 {
			continue
		}
		for _, label := range t.Labels[1:] {
			if !seen[label] {
				seen[label] = true
				tags = append(tags, label)
			}
		}
	}
	sort.Strings(tags)
	return tags
}

// pieceStatesFromBitfield expands a base64 piece bitfield into qbt.PieceState
// values: 1 bit = 1 piece, MSB first.
func pieceStatesFromBitfield(b64 string, pieceCount int) []qbt.PieceState {
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return nil
	}
	states := make([]qbt.PieceState, pieceCount)
	for i := range pieceCount {
		byteIdx := i / 8
		bit := 7 - uint(i%8)
		if byteIdx < len(raw) && raw[byteIdx]&(1<<bit) != 0 {
			states[i] = qbt.PieceStateAlreadyDownloaded
		} else {
			states[i] = qbt.PieceStateNotDownloadYet
		}
	}
	return states
}

// searchTR applies the qui list-search semantics: space-separated terms,
// "-" prefix excludes, substring match on the torrent name (case-insensitive).
func searchTR(rows []*qbt.Torrent, query string) []*qbt.Torrent {
	if strings.TrimSpace(query) == "" {
		return rows
	}
	var included, excluded []string
	for term := range strings.FieldsSeq(query) {
		if strings.HasPrefix(term, "-") && len(term) > 1 {
			excluded = append(excluded, strings.ToLower(strings.TrimPrefix(term, "-")))
			continue
		}
		included = append(included, strings.ToLower(term))
	}
	out := make([]*qbt.Torrent, 0, len(rows))
	for _, row := range rows {
		name := strings.ToLower(row.Name)
		ok := true
		for _, term := range included {
			if !strings.Contains(name, term) {
				ok = false
				break
			}
		}
		if !ok {
			continue
		}
		for _, term := range excluded {
			if strings.Contains(name, term) {
				ok = false
				break
			}
		}
		if ok {
			out = append(out, row)
		}
	}
	return out
}

// matchesTRFilters applies the FilterOptions (status/category/tag/tracker
// include-exclude sets and hashes) to one torrent. The expr language string
// is applied separately by the caller.
func matchesTRFilters(row *qbt.Torrent, f qbi.FilterOptions) bool {
	if len(f.Hashes) > 0 && !slices.Contains(f.Hashes, row.Hash) {
		return false
	}
	if len(f.Status) > 0 && !slices.Contains(f.Status, string(row.State)) {
		return false
	}
	if len(f.ExcludeStatus) > 0 && slices.Contains(f.ExcludeStatus, string(row.State)) {
		return false
	}
	if len(f.Categories) > 0 && !slices.Contains(f.Categories, row.Category) {
		return false
	}
	if len(f.ExcludeCategories) > 0 && slices.Contains(f.ExcludeCategories, row.Category) {
		return false
	}
	tags := splitTags(row.Tags)
	if len(f.Tags) > 0 && !slices.ContainsFunc(f.Tags, func(tag string) bool { return slices.Contains(tags, tag) }) {
		return false
	}
	if len(f.ExcludeTags) > 0 && slices.ContainsFunc(f.ExcludeTags, func(tag string) bool { return slices.Contains(tags, tag) }) {
		return false
	}
	trackers := make([]string, 0, len(row.Trackers))
	for _, tk := range row.Trackers {
		trackers = append(trackers, tk.Url)
	}
	if len(f.Trackers) > 0 && !slices.ContainsFunc(f.Trackers, func(want string) bool {
		return slices.ContainsFunc(trackers, func(have string) bool {
			return strings.EqualFold(have, want) || strings.Contains(strings.ToLower(have), strings.ToLower(want))
		})
	}) {
		return false
	}
	if len(f.ExcludeTrackers) > 0 && slices.ContainsFunc(f.ExcludeTrackers, func(want string) bool {
		return slices.ContainsFunc(trackers, func(have string) bool {
			return strings.EqualFold(have, want) || strings.Contains(strings.ToLower(have), strings.ToLower(want))
		})
	}) {
		return false
	}
	return true
}

// calculateStatsTR mirrors the qBittorrent stats pass: totals over the
// filtered rows plus per-state counts. TR has no unique-size dedup inputs,
// so UniqueSize stays nil.
func calculateStatsTR(torrents []*qbt.Torrent) *qbi.TorrentStats {
	stats := &qbi.TorrentStats{
		Total: len(torrents),
	}
	for _, row := range torrents {
		stats.TotalDownloadSpeed += int(row.DlSpeed)
		stats.TotalUploadSpeed += int(row.UpSpeed)
		stats.TotalDownloadData += row.DownloadedSession
		stats.TotalUploadData += row.UploadedSession
		stats.TotalSize += row.Size

		switch row.State {
		case qbt.TorrentStateDownloading, qbt.TorrentStateForcedDl:
			stats.Downloading++
			stats.TotalRemainingSize += row.AmountLeft
		case qbt.TorrentStateUploading, qbt.TorrentStateForcedUp:
			stats.Seeding++
			stats.TotalSeedingSize += row.Size
		case qbt.TorrentStatePausedDl, qbt.TorrentStatePausedUp,
			qbt.TorrentStateStoppedDl, qbt.TorrentStateStoppedUp:
			stats.Paused++
		case qbt.TorrentStateError, qbt.TorrentStateMissingFiles:
			stats.Error++
		case qbt.TorrentStateCheckingDl, qbt.TorrentStateCheckingUp, qbt.TorrentStateCheckingResumeData:
			stats.Checking++
		}
	}
	return stats
}

// calculateCountsTR builds the sidebar counts (status/category/tag/tracker)
// over all rows.
func calculateCountsTR(torrents []*qbt.Torrent) *qbi.TorrentCounts {
	counts := &qbi.TorrentCounts{
		Status:        map[string]int{},
		Categories:    map[string]int{},
		Tags:          map[string]int{},
		Trackers:      map[string]int{},
		CategorySizes: map[string]int64{},
		TagSizes:      map[string]int64{},
		Total:         len(torrents),
	}
	for _, row := range torrents {
		counts.Status[string(row.State)]++
		if row.Category != "" {
			counts.Categories[row.Category]++
			counts.CategorySizes[row.Category] += row.Size
		}
		for _, tag := range splitTags(row.Tags) {
			counts.Tags[tag]++
			counts.TagSizes[tag] += row.Size
		}
		for _, tk := range row.Trackers {
			if domain := qbi.ExtractDomainFromURL(tk.Url); domain != "" {
				counts.Trackers[domain]++
			}
		}
	}
	return counts
}

// buildTorrentFile reconstructs a v1 .torrent bencode from TR data for
// ExportTorrent. Transmission does not serve the original .torrent bytes, so
// the info dictionary is rebuilt from what torrent-get reports.
func buildTorrentFile(t tr.Torrent) []byte {
	name := derefString(t.Name)

	pieceLength := int64(0)
	if t.PieceSize != nil {
		pieceLength = int64(uint64(*t.PieceSize))
	}
	info := map[string]any{
		"name":         name,
		"piece-length": pieceLength,
	}
	if t.Pieces != nil && *t.Pieces != "" {
		if raw, err := base64.StdEncoding.DecodeString(*t.Pieces); err == nil {
			info["pieces"] = raw
		}
	}

	files := t.Files
	if len(files) == 1 {
		info["length"] = files[0].Length
	} else if len(files) > 1 {
		fileList := make([]any, 0, len(files))
		for _, f := range files {
			segments := strings.Split(f.Name, "/")
			fileList = append(fileList, map[string]any{
				"length": f.Length,
				"path":   segments,
			})
		}
		info["files"] = fileList
	}

	if t.Comment != nil && *t.Comment != "" {
		info["comment"] = *t.Comment
	}
	if t.Creator != nil && *t.Creator != "" {
		info["created by"] = *t.Creator
	}
	if t.IsPrivate != nil && *t.IsPrivate {
		info["private"] = int64(1)
	}

	top := map[string]any{"info": info}
	if len(t.Trackers) > 0 {
		top["announce"] = t.Trackers[0].Announce
	}
	if len(t.Trackers) > 1 {
		announceList := make([]any, 0, len(t.Trackers))
		for _, tk := range t.Trackers {
			announceList = append(announceList, tk.Announce)
		}
		top["announce-list"] = announceList
	}

	var buf bytes.Buffer
	bencEncode(&buf, top)
	return buf.Bytes()
}

// bencEncode writes a bencoded value: string, []byte, []string, int64, []any
// or map[string]any (keys sorted, as bencode requires).
func bencEncode(buf *bytes.Buffer, v any) {
	switch val := v.(type) {
	case string:
		fmt.Fprintf(buf, "%d:", len(val))
		buf.WriteString(val)
	case []byte:
		fmt.Fprintf(buf, "%d:", len(val))
		buf.Write(val)
	case []string:
		buf.WriteByte('l')
		for _, item := range val {
			bencEncode(buf, item)
		}
		buf.WriteByte('e')
	case int64:
		fmt.Fprintf(buf, "i%dei", val)
	case []any:
		buf.WriteByte('l')
		for _, item := range val {
			bencEncode(buf, item)
		}
		buf.WriteByte('e')
	case map[string]any:
		buf.WriteByte('d')
		keys := make([]string, 0, len(val))
		for k := range val {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			bencEncode(buf, k)
			bencEncode(buf, val[k])
		}
		buf.WriteByte('e')
	}
}

// formatRatio renders a ratio the way qBittorrent's UI does (2 decimals,
// "∞" when unbounded).
func formatRatio(ratio float64) string {
	if math.IsInf(ratio, 1) {
		return "∞"
	}
	return strconv.FormatFloat(ratio, 'f', 2, 64)
}
