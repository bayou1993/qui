// Copyright (c) 2025-2026, s0up and the autobrr contributors.
// SPDX-License-Identifier: GPL-2.0-or-later

package transmission

import (
	"bytes"
	"encoding/base64"
	"math"
	"slices"
	"testing"
	"time"

	qbt "github.com/autobrr/go-qbittorrent"
	"github.com/hekmon/cunits/v2"
	tr "github.com/hekmon/transmissionrpc/v3"

	qbi "github.com/autobrr/qui/internal/qbittorrent"
)

// ---------------------------------------------------------------------------
// Fixture helpers
// ---------------------------------------------------------------------------

//go:fix inline
func sPtr(v string) *string { return new(v) }

//go:fix inline
func i64Ptr(v int64) *int64 { return new(v) }

//go:fix inline
func f64Ptr(v float64) *float64 { return new(v) }

//go:fix inline
func bPtr(v bool) *bool { return new(v) }

//go:fix inline
func tPtr(v time.Time) *time.Time { return new(v) }

//go:fix inline
func durPtr(v time.Duration) *time.Duration { return new(v) }

//go:fix inline
func statusPtr(v tr.TorrentStatus) *tr.TorrentStatus { return new(v) }

//go:fix inline
func ratioModePtr(v tr.SeedRatioMode) *tr.SeedRatioMode { return new(v) }
func bitsPtr(v uint64) *cunits.Bits                     { b := cunits.Bits(v); return &b }

// ---------------------------------------------------------------------------
// Status mapping
// ---------------------------------------------------------------------------

func TestMapTRStatus(t *testing.T) {
	tests := []struct {
		name        string
		status      tr.TorrentStatus
		percentDone float64
		isStalled   bool
		want        qbt.TorrentState
	}{
		{"stopped complete is pausedUP", tr.TorrentStatusStopped, 1.0, false, qbt.TorrentStatePausedUp},
		{"stopped partial is pausedDL", tr.TorrentStatusStopped, 0.4, false, qbt.TorrentStatePausedDl},
		{"check wait is checkingDL", tr.TorrentStatusCheckWait, 0.5, false, qbt.TorrentStateCheckingDl},
		{"check complete is checkingUP", tr.TorrentStatusCheck, 1.0, false, qbt.TorrentStateCheckingUp},
		{"download wait is queuedDL", tr.TorrentStatusDownloadWait, 0.5, false, qbt.TorrentStateQueuedDl},
		{"download is downloading", tr.TorrentStatusDownload, 0.5, false, qbt.TorrentStateDownloading},
		{"seed wait is queuedUP", tr.TorrentStatusSeedWait, 1.0, false, qbt.TorrentStateQueuedUp},
		{"seed is uploading", tr.TorrentStatusSeed, 1.0, false, qbt.TorrentStateUploading},
		{"seed stalled is stalledUP", tr.TorrentStatusSeed, 1.0, true, qbt.TorrentStateStalledUp},
		{"isolated stays unknown", tr.TorrentStatusIsolated, 0.5, false, qbt.TorrentStateUnknown},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := mapTRStatus(tt.status, tt.percentDone, tt.isStalled); got != tt.want {
				t.Errorf("mapTRStatus(%d, %.2f, %v) = %q, want %q",
					tt.status, tt.percentDone, tt.isStalled, got, tt.want)
			}
		})
	}
}

// ---------------------------------------------------------------------------
// Torrent mapping
// ---------------------------------------------------------------------------

func fixtureTRTorrent() tr.Torrent {
	now := time.Unix(1700000000, 0)
	return tr.Torrent{
		HashString:              new("ABCDEF1234567890ABCDEF1234567890ABCDEF12"),
		Name:                    new("fixture-torrent-alpha"),
		TotalSize:               bitsPtr(1000),
		SizeWhenDone:            bitsPtr(400),
		HaveValid:               new(int64(600)),
		PercentDone:             new(0.6),
		Status:                  new(tr.TorrentStatusDownload),
		Labels:                  []string{"fixture-cat", "tag-one", "tag-two"},
		DownloadDir:             new("/downloads/fixture"),
		RateDownload:            new(int64(2048)),
		RateUpload:              new(int64(512)),
		UploadLimit:             new(int64(1024)),
		DownloadLimit:           new(int64(2048)),
		PeersConnected:          new(int64(7)),
		PeersSendingToUs:        new(int64(3)),
		PeersGettingFromUs:      new(int64(5)),
		PeerLimit:               new(int64(50)),
		QueuePosition:           new(int64(2)),
		TimeSeeding:             new(90 * time.Second),
		TimeDownloading:         new(300 * time.Second),
		AddedDate:               new(now.Add(-time.Hour)),
		ActivityDate:            new(now),
		DoneDate:                new(now.Add(-30 * time.Minute)),
		ETA:                     new(int64(300)),
		UploadedEver:            new(int64(123)),
		DownloadedEver:          new(int64(456)),
		CorruptEver:             new(int64(9)),
		UploadRatio:             new(0.27),
		SeedRatioLimit:          new(2.0),
		SeedRatioMode:           new(tr.SeedRatioModeCustom),
		SeedIdleMode:            new(int64(1)),
		SeedIdleLimit:           new(600 * time.Second),
		MagnetLink:              new("magnet:?xt=urn:btih:fixture"),
		Comment:                 new("fixture comment"),
		Creator:                 new("fixture-creator"),
		DateCreated:             new(now.Add(-48 * time.Hour)),
		PieceCount:              new(int64(10)),
		IsPrivate:               new(true),
		Trackers:                []tr.Tracker{{Announce: "http://tracker.example/announce"}},
		MetadataPercentComplete: new(float64(1)),
	}
}

func TestMapTRTorrent(t *testing.T) {
	torrent := fixtureTRTorrent()
	out := mapTRTorrent(torrent, "")

	// Identity + progress (TR percentDone is already 0..1, qbt Progress too).
	if out.Hash != "abcdef1234567890abcdef1234567890abcdef12" {
		t.Errorf("Hash = %q, want lowercased hash", out.Hash)
	}
	if out.Progress != 0.6 {
		t.Errorf("Progress = %v, want 0.6 (1:1 percentDone scaling)", out.Progress)
	}
	if out.State != qbt.TorrentStateDownloading {
		t.Errorf("State = %q, want downloading", out.State)
	}
	if out.TotalSize != 1000 || out.Size != 1000 {
		t.Errorf("TotalSize/Size = %d/%d, want 1000/1000", out.TotalSize, out.Size)
	}
	if out.Completed != 600 {
		t.Errorf("Completed = %d, want 600 (haveValid)", out.Completed)
	}
	if out.AmountLeft != 400 {
		t.Errorf("AmountLeft = %d, want 400 (totalSize - sizeWhenDone)", out.AmountLeft)
	}

	// Labels: labels[0] is the category, the whole list is the tag string.
	if out.Category != "fixture-cat" {
		t.Errorf("Category = %q, want fixture-cat", out.Category)
	}
	if out.Tags != "fixture-cat, tag-one, tag-two" {
		t.Errorf("Tags = %q, want joined labels", out.Tags)
	}

	// Save path: no location reported → downloadDir fallback.
	if out.SavePath != "/downloads/fixture" {
		t.Errorf("SavePath = %q, want downloadDir fallback", out.SavePath)
	}
	if out.ContentPath != "/downloads/fixture/fixture-torrent-alpha" {
		t.Errorf("ContentPath = %q, want savePath + name", out.ContentPath)
	}

	// Locations win when TR 4.1+ reports them.
	withLocation := mapTRTorrent(torrent, "/media/fixture")
	if withLocation.SavePath != "/media/fixture" {
		t.Errorf("SavePath = %q, want location", withLocation.SavePath)
	}
	if withLocation.ContentPath != "/media/fixture/fixture-torrent-alpha" {
		t.Errorf("ContentPath = %q, want location + name", withLocation.ContentPath)
	}

	// Units: speeds are B/s 1:1, limits are KiB/s 1:1.
	if out.DlSpeed != 2048 || out.UpSpeed != 512 {
		t.Errorf("speeds = %d/%d, want 2048/512 (B/s 1:1)", out.DlSpeed, out.UpSpeed)
	}
	if out.UpLimit != 1024 || out.DlLimit != 2048 {
		t.Errorf("limits = %d/%d, want 1024/2048 (KiB/s 1:1)", out.UpLimit, out.DlLimit)
	}

	// Peer approximations.
	if out.ConnectionsCount != 7 {
		t.Errorf("ConnectionsCount = %d, want 7", out.ConnectionsCount)
	}
	if out.NumSeeds != 3 || out.NumComplete != 3 {
		t.Errorf("NumSeeds/NumComplete = %d/%d, want 3/3 (peersSendingToUs)", out.NumSeeds, out.NumComplete)
	}
	if out.NumLeechs != 5 || out.NumIncomplete != 5 {
		t.Errorf("NumLeechs/NumIncomplete = %d/%d, want 5/5 (peersGettingFromUs)", out.NumLeechs, out.NumIncomplete)
	}
	if out.ConnectionsLimit != 50 {
		t.Errorf("ConnectionsLimit = %d, want 50 (peer-limit)", out.ConnectionsLimit)
	}

	// Ratio + share limits.
	if out.Ratio != 0.27 {
		t.Errorf("Ratio = %v, want 0.27 (uploadRatio)", out.Ratio)
	}
	if out.RatioLimit != 2.0 || out.MaxRatio != 2.0 {
		t.Errorf("RatioLimit/MaxRatio = %v/%v, want 2.0/2.0", out.RatioLimit, out.MaxRatio)
	}
	if out.ShareLimitsMode != "MatchAny" {
		t.Errorf("ShareLimitsMode = %q, want MatchAny (custom ratio mode)", out.ShareLimitsMode)
	}
	if out.SeedingTimeLimit != 600 {
		t.Errorf("SeedingTimeLimit = %d, want 600 (seedIdleMode=1)", out.SeedingTimeLimit)
	}

	// Durations: TR reports seconds as time.Duration.
	if out.SeedingTime != 90 {
		t.Errorf("SeedingTime = %d, want 90", out.SeedingTime)
	}
	if out.TimeActive != 300 {
		t.Errorf("TimeActive = %d, want 300", out.TimeActive)
	}

	// Timestamps.
	now := time.Unix(1700000000, 0)
	if out.AddedOn != now.Add(-time.Hour).Unix() {
		t.Errorf("AddedOn = %d, want %d", out.AddedOn, now.Add(-time.Hour).Unix())
	}
	if out.CompletionOn != now.Add(-30*time.Minute).Unix() {
		t.Errorf("CompletionOn = %d, want %d", out.CompletionOn, now.Add(-30*time.Minute).Unix())
	}
	if out.SeenComplete != out.CompletionOn {
		t.Errorf("SeenComplete = %d, want CompletionOn %d", out.SeenComplete, out.CompletionOn)
	}
	if out.ETA != 300 {
		t.Errorf("ETA = %d, want 300", out.ETA)
	}
	if out.CreationDate != now.Add(-48*time.Hour).Unix() {
		t.Errorf("CreationDate = %d, want %d", out.CreationDate, now.Add(-48*time.Hour).Unix())
	}

	// Misc metadata.
	if out.MagnetURI != "magnet:?xt=urn:btih:fixture" {
		t.Errorf("MagnetURI = %q, want magnet link", out.MagnetURI)
	}
	if !out.Private {
		t.Errorf("Private = false, want true")
	}
	if out.Comment != "fixture comment" || out.CreatedBy != "fixture-creator" {
		t.Errorf("Comment/CreatedBy = %q/%q, want fixture values", out.Comment, out.CreatedBy)
	}
	if out.Tracker != "http://tracker.example/announce" || out.TrackersCount != 1 {
		t.Errorf("Tracker/TrackersCount = %q/%d, want fixture tracker", out.Tracker, out.TrackersCount)
	}
	if out.PiecesNum != 10 {
		t.Errorf("PiecesNum = %d, want 10", out.PiecesNum)
	}
	if out.Downloaded != 456 || out.Uploaded != 123 || out.TotalWasted != 9 {
		t.Errorf("Downloaded/Uploaded/TotalWasted = %d/%d/%d, want 456/123/9",
			out.Downloaded, out.Uploaded, out.TotalWasted)
	}
	if out.HasMetadata == nil || !*out.HasMetadata {
		t.Errorf("HasMetadata = %v, want true pointer", out.HasMetadata)
	}
	if out.InfohashV2 != out.Hash {
		t.Errorf("InfohashV2 = %q, want %q", out.InfohashV2, out.Hash)
	}
	// Priority: TR queuePosition is 0-based, qbt Priority is 1-based.
	if out.Priority != 3 {
		t.Errorf("Priority = %d, want 3 (queuePosition+1)", out.Priority)
	}
	// TR-only gaps stay zero.
	if out.SequentialDownload || out.FirstLastPiecePrio || out.AutoManaged {
		t.Errorf("TR-only flags set: seq=%v flp=%v auto=%v",
			out.SequentialDownload, out.FirstLastPiecePrio, out.AutoManaged)
	}
}

func TestMapTRTorrentErrors(t *testing.T) {
	t.Run("tracker error surfaces as Error state", func(t *testing.T) {
		torrent := fixtureTRTorrent()
		torrent.Error = new(int64(1))
		out := mapTRTorrent(torrent, "")
		if out.State != qbt.TorrentStateError {
			t.Errorf("State = %q, want error", out.State)
		}
		if !out.HasTrackerError {
			t.Errorf("HasTrackerError = false, want true")
		}
	})
	t.Run("error keeps paused states", func(t *testing.T) {
		torrent := fixtureTRTorrent()
		torrent.Status = new(tr.TorrentStatusStopped)
		torrent.Error = new(int64(1))
		out := mapTRTorrent(torrent, "")
		if out.State != qbt.TorrentStatePausedDl {
			t.Errorf("State = %q, want pausedDL (error must not override pause)", out.State)
		}
	})
	t.Run("local data error is MissingFiles", func(t *testing.T) {
		torrent := fixtureTRTorrent()
		torrent.Error = new(int64(2))
		out := mapTRTorrent(torrent, "")
		if out.State != qbt.TorrentStateMissingFiles {
			t.Errorf("State = %q, want missingFiles", out.State)
		}
		if out.HasTrackerError {
			t.Errorf("HasTrackerError = true, want false for local data error")
		}
	})
}

// ---------------------------------------------------------------------------
// Labels helpers
// ---------------------------------------------------------------------------

func TestSplitTags(t *testing.T) {
	tests := []struct {
		input string
		want  []string
	}{
		{"tag-one, tag-two", []string{"tag-one", "tag-two"}},
		{" tag-one ,, tag-two ", []string{"tag-one", "tag-two"}},
		{"solo", []string{"solo"}},
		{"", nil},
		{"   ", nil},
		{",,", nil},
	}
	for _, tt := range tests {
		if got := splitTags(tt.input); !slices.Equal(got, tt.want) {
			t.Errorf("splitTags(%q) = %v, want %v", tt.input, got, tt.want)
		}
	}
}

func TestLabelsFromCategoryAndTags(t *testing.T) {
	tests := []struct {
		name     string
		labels   []string
		category string
		want     []string
	}{
		{"replace category keeps tags", []string{"old", "t1", "t2"}, "new", []string{"new", "t1", "t2"}},
		{"empty category drops slot", []string{"old", "t1"}, "", []string{"t1"}},
		{"empty labels", nil, "new", []string{"new"}},
		{"category only", []string{"old"}, "new", []string{"new"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := labelsFromCategoryAndTags(tt.labels, tt.category); !slices.Equal(got, tt.want) {
				t.Errorf("labelsFromCategoryAndTags(%v, %q) = %v, want %v",
					tt.labels, tt.category, got, tt.want)
			}
		})
	}
}

func TestTrackerListHelpers(t *testing.T) {
	t.Run("splitTrackerList", func(t *testing.T) {
		got := splitTrackerList("http://a/announce\nhttp://b/announce, http://c/announce\r\n")
		want := []string{"http://a/announce", "http://b/announce", "http://c/announce"}
		if !slices.Equal(got, want) {
			t.Errorf("splitTrackerList = %v, want %v", got, want)
		}
	})
	t.Run("mergeTrackerLists dedupes", func(t *testing.T) {
		got := mergeTrackerLists([]string{"http://a/announce"}, []string{"http://a/announce", "http://b/announce"})
		want := []string{"http://a/announce", "http://b/announce"}
		if !slices.Equal(got, want) {
			t.Errorf("mergeTrackerLists = %v, want %v", got, want)
		}
	})
	t.Run("trackerURLs prefers trackerList", func(t *testing.T) {
		withList := tr.Torrent{TrackerList: new("http://a/announce")}
		if got := trackerURLs(withList); !slices.Equal(got, []string{"http://a/announce"}) {
			t.Errorf("trackerURLs = %v, want trackerList", got)
		}
		withoutList := tr.Torrent{Trackers: []tr.Tracker{{Announce: "http://b/announce"}, {Announce: ""}}}
		if got := trackerURLs(withoutList); !slices.Equal(got, []string{"http://b/announce"}) {
			t.Errorf("trackerURLs = %v, want trackers announces", got)
		}
	})
}

// ---------------------------------------------------------------------------
// Search + filters
// ---------------------------------------------------------------------------

func TestSearchTR(t *testing.T) {
	rows := []*qbt.Torrent{
		{Name: "fixture-alpha"},
		{Name: "Fixture-Beta"},
		{Name: "fixture-gamma-one"},
		{Name: "fixture-delta-one"},
	}
	if got := searchTR(rows, "alpha"); len(got) != 1 || got[0].Name != "fixture-alpha" {
		t.Errorf("searchTR(alpha) = %v, want fixture-alpha", got)
	}
	if got := searchTR(rows, "BETA"); len(got) != 1 || got[0].Name != "Fixture-Beta" {
		t.Errorf("searchTR is case-insensitive: got %v", got)
	}
	if got := searchTR(rows, "one -gamma"); len(got) != 1 || got[0].Name != "fixture-delta-one" {
		t.Errorf("searchTR(one -gamma) = %v, want fixture-delta-one", got)
	}
	if got := searchTR(rows, "fixture"); len(got) != 4 {
		t.Errorf("searchTR(fixture) = %d rows, want 4", len(got))
	}
	if got := searchTR(rows, ""); len(got) != 4 {
		t.Errorf("searchTR(empty) = %d rows, want all 4", len(got))
	}
}

func TestMatchesTRFilters(t *testing.T) {
	row := &qbt.Torrent{
		Hash:     "abc123",
		Name:     "fixture-torrent",
		State:    qbt.TorrentStateDownloading,
		Category: "fixture-cat",
		Tags:     "tag-one, tag-two",
		Trackers: []qbt.TorrentTracker{{Url: "http://tracker.example/announce"}},
	}

	t.Run("hashes", func(t *testing.T) {
		if !matchesTRFilters(row, qbi.FilterOptions{Hashes: []string{"abc123"}}) {
			t.Errorf("hash filter rejected own hash")
		}
		if matchesTRFilters(row, qbi.FilterOptions{Hashes: []string{"def456"}}) {
			t.Errorf("hash filter accepted foreign hash")
		}
	})
	t.Run("status include/exclude", func(t *testing.T) {
		if !matchesTRFilters(row, qbi.FilterOptions{Status: []string{"downloading"}}) {
			t.Errorf("status filter rejected own state")
		}
		if matchesTRFilters(row, qbi.FilterOptions{ExcludeStatus: []string{"downloading"}}) {
			t.Errorf("exclude-status filter accepted own state")
		}
	})
	t.Run("categories", func(t *testing.T) {
		if !matchesTRFilters(row, qbi.FilterOptions{Categories: []string{"fixture-cat"}}) {
			t.Errorf("category filter rejected own category")
		}
		if matchesTRFilters(row, qbi.FilterOptions{ExcludeCategories: []string{"fixture-cat"}}) {
			t.Errorf("exclude-category filter accepted own category")
		}
	})
	t.Run("tags", func(t *testing.T) {
		if !matchesTRFilters(row, qbi.FilterOptions{Tags: []string{"tag-two"}}) {
			t.Errorf("tag filter rejected own tag")
		}
		if matchesTRFilters(row, qbi.FilterOptions{ExcludeTags: []string{"tag-one"}}) {
			t.Errorf("exclude-tag filter accepted own tag")
		}
	})
	t.Run("trackers", func(t *testing.T) {
		if !matchesTRFilters(row, qbi.FilterOptions{Trackers: []string{"tracker.example"}}) {
			t.Errorf("tracker filter rejected own tracker")
		}
		if matchesTRFilters(row, qbi.FilterOptions{ExcludeTrackers: []string{"tracker.example"}}) {
			t.Errorf("exclude-tracker filter accepted own tracker")
		}
	})
	t.Run("empty filter matches", func(t *testing.T) {
		if !matchesTRFilters(row, qbi.FilterOptions{}) {
			t.Errorf("empty filter rejected row")
		}
	})
}

// ---------------------------------------------------------------------------
// Stats + counts
// ---------------------------------------------------------------------------

func TestCalculateStatsTR(t *testing.T) {
	rows := []*qbt.Torrent{
		{State: qbt.TorrentStateDownloading, DlSpeed: 100, Size: 1000, AmountLeft: 500},
		{State: qbt.TorrentStateUploading, UpSpeed: 50, Size: 800},
		{State: qbt.TorrentStatePausedDl, Size: 200},
	}
	stats := calculateStatsTR(rows)
	if stats.Total != 3 {
		t.Errorf("Total = %d, want 3", stats.Total)
	}
	if stats.Downloading != 1 || stats.Seeding != 1 || stats.Paused != 1 {
		t.Errorf("state counts = %d/%d/%d, want 1/1/1", stats.Downloading, stats.Seeding, stats.Paused)
	}
	if stats.TotalDownloadSpeed != 100 || stats.TotalUploadSpeed != 50 {
		t.Errorf("speeds = %d/%d, want 100/50", stats.TotalDownloadSpeed, stats.TotalUploadSpeed)
	}
	if stats.TotalSize != 2000 {
		t.Errorf("TotalSize = %d, want 2000", stats.TotalSize)
	}
	if stats.TotalRemainingSize != 500 {
		t.Errorf("TotalRemainingSize = %d, want 500", stats.TotalRemainingSize)
	}
	if stats.TotalSeedingSize != 800 {
		t.Errorf("TotalSeedingSize = %d, want 800", stats.TotalSeedingSize)
	}
}

func TestCalculateCountsTR(t *testing.T) {
	rows := []*qbt.Torrent{
		{State: qbt.TorrentStateDownloading, Size: 100, Category: "fixture-cat", Tags: "tag-one",
			Trackers: []qbt.TorrentTracker{{Url: "http://tracker.example/announce"}}},
		{State: qbt.TorrentStateUploading, Size: 200, Category: "fixture-cat", Tags: "tag-two, tag-one"},
	}
	counts := calculateCountsTR(rows)
	if counts.Total != 2 {
		t.Errorf("Total = %d, want 2", counts.Total)
	}
	if counts.Status["downloading"] != 1 || counts.Status["uploading"] != 1 {
		t.Errorf("Status counts = %v, want 1/1", counts.Status)
	}
	if counts.Categories["fixture-cat"] != 2 || counts.CategorySizes["fixture-cat"] != 300 {
		t.Errorf("Categories = %v/%v, want 2/300", counts.Categories, counts.CategorySizes)
	}
	if counts.Tags["tag-one"] != 2 || counts.Tags["tag-two"] != 1 {
		t.Errorf("Tags = %v, want tag-one 2 / tag-two 1", counts.Tags)
	}
	if counts.TagSizes["tag-one"] != 300 {
		t.Errorf("TagSizes[tag-one] = %d, want 300", counts.TagSizes["tag-one"])
	}
	if counts.Trackers["tracker.example"] != 1 {
		t.Errorf("Trackers = %v, want tracker.example 1", counts.Trackers)
	}
}

// ---------------------------------------------------------------------------
// Detail getters
// ---------------------------------------------------------------------------

func TestMapTRPeers(t *testing.T) {
	resp := mapTRPeers([]tr.Peer{
		{Address: "10.0.0.1", Port: 6881, ClientName: "fixture-client", FlagStr: "XE",
			RateToClient: 100, RateToPeer: 50, Progress: 0.5},
	})
	if !resp.FullUpdate || !resp.ShowFlags {
		t.Errorf("FullUpdate/ShowFlags = %v/%v, want true/true", resp.FullUpdate, resp.ShowFlags)
	}
	peer, ok := resp.Peers["10.0.0.1:6881"]
	if !ok {
		t.Fatalf("peer key missing: %v", resp.Peers)
	}
	if peer.DownSpeed != 100 || peer.UpSpeed != 50 || peer.Client != "fixture-client" ||
		peer.Flags != "XE" || peer.Progress != 0.5 || peer.Port != 6881 {
		t.Errorf("peer = %+v, want fixture values", peer)
	}
}

func TestMapTRFiles(t *testing.T) {
	torrent := tr.Torrent{
		Files: []tr.TorrentFile{
			{Name: "fixture/one.bin", Length: 100, BytesCompleted: 100},
			{Name: "fixture/two.bin", Length: 200, BytesCompleted: 100},
			{Name: "fixture/three.bin", Length: 300, BytesCompleted: 150},
			{Name: "fixture/four.bin", Length: 400, BytesCompleted: 0},
		},
		FileStats: []tr.TorrentFileStat{
			{Wanted: true, Priority: 0},
			{Wanted: false, Priority: 0},
			{Wanted: true, Priority: 2},
			{Wanted: true, Priority: 1},
		},
	}
	files := mapTRFiles(torrent)
	if len(*files) != 4 {
		t.Fatalf("len(files) = %d, want 4", len(*files))
	}
	// file 0: wanted, TR low → qbt normal, fully downloaded → seed.
	if (*files)[0].Priority != 1 || !(*files)[0].IsSeed {
		t.Errorf("file0 = %+v, want priority 1 + IsSeed", (*files)[0])
	}
	// file 1: unwanted → 0.
	if (*files)[1].Priority != 0 {
		t.Errorf("file1 priority = %d, want 0 (unwanted)", (*files)[1].Priority)
	}
	// file 2: TR high → qbt 6, partial progress.
	if (*files)[2].Priority != 6 || (*files)[2].Progress < 0.49 || (*files)[2].Progress > 0.51 {
		t.Errorf("file2 = %+v, want priority 6 + progress 0.5", (*files)[2])
	}
	// file 3: TR normal → qbt 1.
	if (*files)[3].Priority != 1 || (*files)[3].IsSeed {
		t.Errorf("file3 = %+v, want priority 1 + not seed", (*files)[3])
	}
	if (*files)[1].Size != 200 || (*files)[3].Index != 3 {
		t.Errorf("file size/index mapping wrong: %+v", (*files)[1])
	}
}

func TestMapTRProperties(t *testing.T) {
	torrent := fixtureTRTorrent()
	props := mapTRProperties(torrent, "")
	if props.Hash != "abcdef1234567890abcdef1234567890abcdef12" {
		t.Errorf("Hash = %q, want lowercased hash", props.Hash)
	}
	if props.SavePath != "/downloads/fixture" || props.DownloadPath != "/downloads/fixture" {
		t.Errorf("SavePath/DownloadPath = %q/%q, want downloadDir fallback", props.SavePath, props.DownloadPath)
	}
	withLocation := mapTRProperties(torrent, "/media/fixture")
	if withLocation.SavePath != "/media/fixture" || withLocation.DownloadPath != "/media/fixture" {
		t.Errorf("location override failed: %q/%q", withLocation.SavePath, withLocation.DownloadPath)
	}
	if props.Comment != "fixture comment" || props.CreatedBy != "fixture-creator" {
		t.Errorf("Comment/CreatedBy = %q/%q", props.Comment, props.CreatedBy)
	}
	if !props.IsPrivate {
		t.Errorf("IsPrivate = false, want true")
	}
	if props.TotalSize != 1000 {
		t.Errorf("TotalSize = %d, want 1000", props.TotalSize)
	}
	now := time.Unix(1700000000, 0)
	if props.CreationDate != int(now.Add(-48*time.Hour).Unix()) {
		t.Errorf("CreationDate = %d, want %d", props.CreationDate, now.Add(-48*time.Hour).Unix())
	}
	if props.AdditionDate != int(now.Add(-time.Hour).Unix()) {
		t.Errorf("AdditionDate = %d, want %d", props.AdditionDate, now.Add(-time.Hour).Unix())
	}
}

func TestMapTRTrackers(t *testing.T) {
	torrent := tr.Torrent{
		Trackers: []tr.Tracker{
			{Announce: "http://ok.example/announce"},
			{Announce: "http://broken.example/announce"},
			{Announce: "http://fresh.example/announce"},
		},
		TrackerStats: []tr.TrackerStats{
			{Announce: "http://ok.example/announce", HasAnnounced: true, LastAnnounceSucceeded: true,
				SeederCount: 10, LeecherCount: 2, DownloadCount: 3},
			{Announce: "http://broken.example/announce", HasAnnounced: true, LastAnnounceSucceeded: false},
			{Announce: "http://extra.example/announce", HasAnnounced: false},
		},
	}
	trackers := mapTRTrackers(torrent)
	if len(trackers) != 4 {
		t.Fatalf("len(trackers) = %d, want 4 (3 trackers + stats-only extra)", len(trackers))
	}
	byURL := make(map[string]qbt.TorrentTracker)
	for _, tk := range trackers {
		byURL[tk.Url] = tk
	}
	ok := byURL["http://ok.example/announce"]
	if ok.Status != qbt.TrackerStatusOK || ok.NumSeeds != 10 || ok.NumLeechers != 2 || ok.NumPeers != 12 {
		t.Errorf("ok tracker = %+v, want OK + counts", ok)
	}
	broken := byURL["http://broken.example/announce"]
	if broken.Status != qbt.TrackerStatusNotWorking {
		t.Errorf("broken tracker status = %d, want notWorking", broken.Status)
	}
	fresh := byURL["http://fresh.example/announce"]
	if fresh.Status != qbt.TrackerStatusNotContacted {
		t.Errorf("fresh tracker status = %d, want notContacted", fresh.Status)
	}
	extra := byURL["http://extra.example/announce"]
	if extra.Status != qbt.TrackerStatusNotContacted {
		t.Errorf("stats-only extra status = %d, want notContacted", extra.Status)
	}
}

// ---------------------------------------------------------------------------
// Categories + tags registries
// ---------------------------------------------------------------------------

func TestMapTRCategoriesAndTags(t *testing.T) {
	torrents := []tr.Torrent{
		{Labels: []string{"fixture-cat", "tag-one"}, DownloadDir: new("/downloads/a")},
		{Labels: []string{"fixture-cat", "tag-two"}, DownloadDir: new("/downloads/b")},
		{Labels: []string{"other-cat"}, DownloadDir: new("/downloads/c")},
		{Labels: nil, DownloadDir: new("/downloads/d")},
	}
	cats := mapTRCategories(torrents)
	if len(cats) != 2 {
		t.Fatalf("len(cats) = %d, want 2", len(cats))
	}
	if cats["fixture-cat"].Name != "fixture-cat" || cats["fixture-cat"].SavePath != "/downloads/a" {
		t.Errorf("fixture-cat = %+v, want first-seen downloadDir", cats["fixture-cat"])
	}
	tags := mapTRTags(torrents)
	want := []string{"tag-one", "tag-two"}
	if !slices.Equal(tags, want) {
		t.Errorf("tags = %v, want %v (sorted, no categories)", tags, want)
	}
}

// ---------------------------------------------------------------------------
// Piece states + bencode export
// ---------------------------------------------------------------------------

func TestPieceStatesFromBitfield(t *testing.T) {
	// MSB-first: 1010 0000 → pieces 0 and 2 downloaded.
	b64 := base64.StdEncoding.EncodeToString([]byte{0b10100000, 0b00000000})
	states := pieceStatesFromBitfield(b64, 4)
	want := []qbt.PieceState{
		qbt.PieceStateAlreadyDownloaded,
		qbt.PieceStateNotDownloadYet,
		qbt.PieceStateAlreadyDownloaded,
		qbt.PieceStateNotDownloadYet,
	}
	if !slices.Equal(states, want) {
		t.Errorf("pieceStates = %v, want %v", states, want)
	}
	if got := pieceStatesFromBitfield("!!bad!!", 3); got != nil {
		t.Errorf("invalid base64 = %v, want nil", got)
	}
}

func TestCountSetBits(t *testing.T) {
	b64 := base64.StdEncoding.EncodeToString([]byte{0b10100000, 0b11111111})
	if got := countSetBits(b64); got != 10 {
		t.Errorf("countSetBits = %d, want 10", got)
	}
	if got := countSetBits("nope!"); got != 0 {
		t.Errorf("countSetBits(invalid) = %d, want 0", got)
	}
}

func TestBuildTorrentFile(t *testing.T) {
	t.Run("single file", func(t *testing.T) {
		torrent := tr.Torrent{
			Name:      new("fixture-single"),
			PieceSize: bitsPtr(262144),
			Files:     []tr.TorrentFile{{Name: "fixture-single.bin", Length: 524288}},
			Trackers:  []tr.Tracker{{Announce: "http://tracker.example/announce"}},
			IsPrivate: new(true),
		}
		out := buildTorrentFile(torrent)
		if !bytes.HasPrefix(out, []byte("d8:announce31:http://tracker.example/announce4:info")) {
			t.Errorf("unexpected bencode prefix: %q", truncate(out, 60))
		}
		if !bytes.Contains(out, []byte("6:lengthi524288e")) {
			t.Errorf("missing single-file length: %q", truncate(out, 80))
		}
		if !bytes.Contains(out, []byte("7:privatei1e")) {
			t.Errorf("missing private flag: %q", truncate(out, 80))
		}
		if !bytes.Contains(out, []byte("12:piece-lengthi262144e")) {
			t.Errorf("missing piece length: %q", truncate(out, 80))
		}
		if !bytes.Contains(out, []byte("14:fixture-single")) {
			t.Errorf("missing name: %q", truncate(out, 80))
		}
	})
	t.Run("multi file", func(t *testing.T) {
		torrent := tr.Torrent{
			Name: new("fixture-multi"),
			Files: []tr.TorrentFile{
				{Name: "folder/one.bin", Length: 100},
				{Name: "folder/two.bin", Length: 200},
			},
		}
		out := buildTorrentFile(torrent)
		if !bytes.Contains(out, []byte("5:files")) {
			t.Errorf("missing files list: %q", truncate(out, 80))
		}
		if !bytes.Contains(out, []byte("4:pathl6:folder7:one.bine")) {
			t.Errorf("missing path list: %q", truncate(out, 120))
		}
		if !bytes.Contains(out, []byte("7:two.bin")) {
			t.Errorf("missing second file: %q", truncate(out, 120))
		}
	})
	t.Run("announce list", func(t *testing.T) {
		torrent := tr.Torrent{
			Name: new("fixture-tiered"),
			Trackers: []tr.Tracker{
				{Announce: "http://one.example/announce"},
				{Announce: "http://two.example/announce"},
			},
		}
		out := buildTorrentFile(torrent)
		if !bytes.Contains(out, []byte("13:announce-list")) {
			t.Errorf("missing announce-list: %q", truncate(out, 120))
		}
	})
}

func truncate(b []byte, n int) string {
	if len(b) > n {
		return string(b[:n]) + "…"
	}
	return string(b)
}

// ---------------------------------------------------------------------------
// Sorting
// ---------------------------------------------------------------------------

func TestSortTR(t *testing.T) {
	rows := []*qbt.Torrent{
		{Name: "fixture-c", Hash: "ccc"},
		{Name: "fixture-a", Hash: "aaa"},
		{Name: "fixture-b", Hash: "bbb"},
	}
	sortTR(rows, "name", false)
	if rows[0].Name != "fixture-a" || rows[1].Name != "fixture-b" || rows[2].Name != "fixture-c" {
		t.Errorf("name asc = %v", []string{rows[0].Name, rows[1].Name, rows[2].Name})
	}
	sortTR(rows, "name", true)
	if rows[0].Name != "fixture-c" || rows[2].Name != "fixture-a" {
		t.Errorf("name desc = %v", []string{rows[0].Name, rows[1].Name, rows[2].Name})
	}

	// Unknown column falls back to name.
	rows2 := []*qbt.Torrent{
		{Name: "fixture-z", Hash: "zzz"},
		{Name: "fixture-y", Hash: "yyy"},
	}
	sortTR(rows2, "no-such-column", false)
	if rows2[0].Name != "fixture-y" {
		t.Errorf("fallback sort failed: %v", rows2[0].Name)
	}
}

// ---------------------------------------------------------------------------
// Unit conversion helpers
// ---------------------------------------------------------------------------

func TestFormatRatio(t *testing.T) {
	if got := formatRatio(1.5); got != "1.50" {
		t.Errorf("formatRatio(1.5) = %q, want 1.50", got)
	}
	if got := formatRatio(math.Inf(1)); got != "∞" {
		t.Errorf("formatRatio(+Inf) = %q, want ∞", got)
	}
}

func TestUnixTime(t *testing.T) {
	now := time.Unix(1700000000, 0)
	if got := unixTime(new(now)); got != 1700000000 {
		t.Errorf("unixTime = %d, want 1700000000", got)
	}
	if got := unixTime(nil); got != 0 {
		t.Errorf("unixTime(nil) = %d, want 0", got)
	}
}

func TestDerefString(t *testing.T) {
	if got := derefString(new("x")); got != "x" {
		t.Errorf("derefString = %q, want x", got)
	}
	if got := derefString(nil); got != "" {
		t.Errorf("derefString(nil) = %q, want empty", got)
	}
}
