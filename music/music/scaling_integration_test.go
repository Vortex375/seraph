//go:build scaling

// Copyright © 2026 Benjamin Schmitz

// This file is part of Seraph <https://github.com/Vortex375/seraph>.

// Seraph is free software: you can redistribute it and/or modify
// it under the terms of the GNU Affero General Public License
// as published by the Free Software Foundation,
// either version 3 of the License, or (at your option)
// any later version.

// Seraph is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
// GNU Affero General Public License for more details.

// You should have received a copy of the GNU Affero General Public License
// along with Seraph.  If not, see <http://www.gnu.org/licenses/>.

package music_test

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"path"
	"regexp"
	"sort"
	"testing"
	"time"
	"umbasa.net/seraph/music/musicapi"

	"github.com/google/uuid"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"umbasa.net/seraph/audio-metadata/audiometadata"
	"umbasa.net/seraph/events"
	"umbasa.net/seraph/music/music"
	"umbasa.net/seraph/subsonic/specid"
)

// scalingSizes are the library sizes the benchmark measures at: 1k, 10k
// and 100k synthetic tracks.
var scalingSizes = []int{1_000, 10_000, 100_000}

const (
	// scalingUser is the benchmark user; scalingProviderId/scalingRoot are
	// the physical coordinates its Music Folder resolves to under the stub
	// Space resolver (spaceProviderId "music" -> physical-music at
	// /mounted/music).
	scalingUser         = "pino"
	scalingProviderId   = "physical-music"
	scalingRoot         = "/mounted/music"
	scalingInsertChunks = 5_000

	// scalingSubUser has a Music Folder on one artist's subtree only
	// (about 1.5k of the 100k tracks).
	scalingSubUser = "subfolder-user"
)

// scalingSearchQuery matches exactly one seeded album (~10 tracks) whatever
// the library size, so search3's result page stays constant across sizes
// and only the scan/grouping cost can move the latency.
const scalingSearchQuery = "synthetic album 000042"

// scalingNames returns the (title, artist, album) tags of synthetic track i.
// Every 10th track forms one album; albums cycle over 64 artists, so the
// artist count stays bounded while albums grow linearly with the library.
func scalingNames(i int) (title, artist, album string) {
	albumGlobal := i / 10
	artistIdx := albumGlobal % 64
	return fmt.Sprintf("Synthetic Track %06d", i),
		fmt.Sprintf("Synthetic Artist %03d", artistIdx),
		fmt.Sprintf("Synthetic Album %06d", albumGlobal)
}

// scalingTrackDir returns the physical directory synthetic track i lives in.
func scalingTrackDir(i int) string {
	albumGlobal := i / 10
	artistIdx := albumGlobal % 64
	return path.Join(scalingRoot,
		fmt.Sprintf("artist%03d", artistIdx),
		fmt.Sprintf("album%06d", albumGlobal))
}

// scalingTrackID returns the deterministic ObjectID of synthetic track i, so
// fixtures seeded in different places (or re-seeded) agree on the id.
func scalingTrackID(i int) bson.ObjectID {
	id, err := bson.ObjectIDFromHex(fmt.Sprintf("%024x", int64(i)+1))
	if err != nil {
		panic(err)
	}
	return id
}

// scalingTrackDoc builds the production Track document for synthetic track i
// (same shape the ingest consumer writes: derived ids, fingerprint, normalized
// search string, live flags).
func scalingTrackDoc(i int) music.Track {
	title, artist, album := scalingNames(i)
	dir := scalingTrackDir(i)
	albumId, artistId := libraryTrackIds("", artist, album, false)
	base := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC).UnixMilli()

	return music.Track{
		Id:           scalingTrackID(i),
		ProviderId:   scalingProviderId,
		Path:         dir + fmt.Sprintf("/track%06d.mp3", i),
		Dir:          dir,
		Size:         4_711_000 + int64(i),
		ModTime:      base + int64(i)*1000,
		Mime:         "audio/mpeg",
		Suffix:       "mp3",
		Title:        title,
		Artist:       artist,
		Album:        album,
		AlbumArtist:  artist,
		Genre:        []string{"Electronic", "Rock", "Jazz"}[i%3],
		Year:         2000 + i%20,
		Track:        i%10 + 1,
		Disc:         1,
		DurationMs:   200_000 + int64(i%50_000),
		BitRateKbps:  320,
		SampleRateHz: 44_100,
		Channels:     2,
		Compilation:  false,
		AlbumId:      albumId,
		ArtistId:     artistId,
		Fingerprint:  fmt.Sprintf("%040x", int64(i)+1),
		SearchTokens: music.SearchTokensFor(title, artist, album, artist),
		CreatedAt:    base + int64(i)*1000,
		TagVersion:   1,
		TagError:     "",
		Deleted:      false,
		DeletedAt:    0,
	}
}

// bulkSeedScalingTracks direct-inserts the synthetic tracks [from, to) into
// the tracks collection - production Track shapes, no ingest shortcuts - and
// returns how long the seeding took. Used for the page-cost/explain fixtures;
// the indexing-linearity measurement goes through the real ingest path
// instead (see TestScalingIndexingGrowsRoughlyLinearly).
func bulkSeedScalingTracks(t *testing.T, db *mongo.Database, from, to int) time.Duration {
	t.Helper()

	_, err := db.Collection("tracks").DeleteMany(context.Background(), bson.M{"providerId": scalingProviderId})
	require.NoError(t, err)
	for _, name := range []string{"albums", "artists"} {
		_, err = db.Collection(name).DeleteMany(context.Background(), bson.M{})
		require.NoError(t, err)
	}

	start := time.Now()
	for batchStart := from; batchStart < to; batchStart += scalingInsertChunks {
		batchEnd := min(batchStart+scalingInsertChunks, to)
		docs := make([]any, 0, batchEnd-batchStart)
		for i := batchStart; i < batchEnd; i++ {
			docs = append(docs, scalingTrackDoc(i))
		}
		_, err := db.Collection("tracks").InsertMany(context.Background(), docs)
		require.NoError(t, err)
	}
	// The album and artist views are derived from the tracks; build them the
	// way the service's start-up rebuild does.
	require.NoError(t, music.RebuildViews(context.Background(), db))
	return time.Since(start)
}

// ---------------------------------------------------------------------------
// Indexing linearity (SC-001): the REAL ingest path.
// ---------------------------------------------------------------------------

// publishScalingEvents publishes `count` synthetic FileChanged "created"
// events for tracks [from, from+count) onto the durable file-change stream,
// flushing in chunks rather than per message. It returns how long the
// publishing itself took.
func publishScalingEvents(t *testing.T, nc *nats.Conn, from, count int) time.Duration {
	t.Helper()

	start := time.Now()
	for batchStart := from; batchStart < from+count; batchStart += 500 {
		batchEnd := min(batchStart+500, from+count)
		for i := batchStart; i < batchEnd; i++ {
			ev := events.FileChangedEvent{
				Event:      events.Event{ID: uuid.NewString(), Version: 1},
				FileID:     uuid.NewString(),
				ProviderID: scalingProviderId,
				Change:     events.FileChangedEventCreated,
				Path:       scalingTrackDoc(i).Path,
				Size:       4_711_000,
				ModTime:    time.Now().Unix(),
				Mime:       "audio/mpeg",
			}
			data, err := ev.Marshal()
			require.NoError(t, err)
			require.NoError(t, nc.Publish(fmt.Sprintf(events.FileChangedTopicPattern, ev.FileID), data))
		}
		require.NoError(t, nc.Flush())
	}
	return time.Since(start)
}

// scalingTags builds the fake audio-metadata responses for tracks
// [from, from+count): the same tags the synthetic fixture carries, so
// ingested tracks become visible Tracks like the bulk fixtures do.
func scalingTags(from, count int) map[string]audiometadata.TagsResponse {
	tags := make(map[string]audiometadata.TagsResponse, count)
	for i := from; i < from+count; i++ {
		title, artist, album := scalingNames(i)
		doc := scalingTrackDoc(i)
		tags[tagsKey(scalingProviderId, doc.Path)] = audiometadata.TagsResponse{
			Title:        title,
			Artist:       artist,
			Album:        album,
			AlbumArtist:  artist,
			Genre:        doc.Genre,
			Year:         doc.Year,
			TrackNumber:  doc.Track,
			DiscNumber:   doc.Disc,
			DurationMs:   doc.DurationMs,
			BitRateKbps:  doc.BitRateKbps,
			SampleRateHz: doc.SampleRateHz,
			Channels:     doc.Channels,
		}
	}
	return tags
}

// waitForTrackCount polls until the tracks collection holds at least `want`
// documents for the benchmark provider, failing after the deadline. Ingestion
// is asynchronous, so callers wait rather than assert immediately.
func waitForTrackCount(t *testing.T, db *mongo.Database, want int64, timeout time.Duration) {
	t.Helper()

	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		n := countTracks(t, db, scalingProviderId)
		if n >= want {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	n := countTracks(t, db, scalingProviderId)
	t.Fatalf("only %d of %d tracks ingested within %v", n, want, timeout)
}

// TestScalingIndexingGrowsRoughlyLinearly measures the genuine ingest path:
// FileChanged events (as file-indexer publishes them in production) plus the
// fake audio-metadata responder, processed by the service's real consumer.
// It ingests a first batch of 1k tracks, then 9k more, and checks the marginal
// per-track cost stays roughly constant (linear overall growth), projecting
// the 100k figure rather than firing a 100k event storm at dev hardware.
func TestScalingIndexingGrowsRoughlyLinearly(t *testing.T) {
	requireIntegration(t)

	nc, db := startIngestProvider(t, accessibleMusic(), musicFolderSeed{
		userId:          scalingUser,
		spaceProviderId: "music",
		path:            "/",
	})

	total := scalingSizes[1] // 10k = 1k batch + 9k marginal batch
	allTags := scalingTags(0, total)

	// Warm-up: ingest a small probe batch first so NATS/Mongo connections,
	// the worker pool and the storage cache are hot before the measured
	// batches start - a cold first batch otherwise distorts the marginal-rate
	// comparison badly on dev hardware. The probes live at synthetic indices
	// far above the measured range and are deleted again afterwards.
	const (
		probeCount = 200
		probeFrom  = 1_000_000
		firstBatch = 1_000
	)
	for k, tag := range scalingTags(probeFrom, probeCount) {
		allTags[k] = tag
	}
	fakeAudioTags(t, nc, allTags)

	publishScalingEvents(t, nc, probeFrom, probeCount)
	waitForTrackCount(t, db, probeCount, 2*time.Minute)
	_, err := db.Collection("tracks").DeleteMany(context.Background(), bson.M{"providerId": scalingProviderId})
	require.NoError(t, err)

	marginal := total - firstBatch

	t0 := time.Now()
	pubDur1 := publishScalingEvents(t, nc, 0, firstBatch)
	waitForTrackCount(t, db, firstBatch, 5*time.Minute)
	drainDur1 := time.Since(t0)

	t1 := time.Now()
	pubDur2 := publishScalingEvents(t, nc, firstBatch, marginal)
	waitForTrackCount(t, db, int64(total), 10*time.Minute)
	drainDur2 := time.Since(t1)

	rate1 := float64(firstBatch) / drainDur1.Seconds()
	rate2 := float64(marginal) / drainDur2.Seconds()
	projected100k := float64(scalingSizes[2]) / rate2

	t.Logf("SCALING indexing batch1: tracks=%d publish=%v wall=%v rate=%.0f tracks/s",
		firstBatch, pubDur1.Round(time.Millisecond), drainDur1.Round(time.Millisecond), rate1)
	t.Logf("SCALING indexing batch2: tracks=%d publish=%v wall=%v rate=%.0f tracks/s",
		marginal, pubDur2.Round(time.Millisecond), drainDur2.Round(time.Millisecond), rate2)
	t.Logf("SCALING indexing projected 100k ingest: %.0fs at batch2 rate (%.1f ms/track)",
		projected100k, 1000/rate2)

	// Roughly linear means the marginal per-track cost of the 9x-larger batch
	// stays in the same ballpark: allow a factor 5 in either direction (dev
	// hardware, worker-pool ramp-up, JetStream delivery jitter) and fail only
	// on genuinely superlinear blowup.
	ratio := rate2 / rate1
	t.Logf("SCALING indexing marginal throughput ratio (batch2/batch1): %.2f (linear ~= 1.0)", ratio)
	assert.GreaterOrEqual(t, ratio, 0.2, "marginal ingest throughput collapsed superlinearly")
	assert.LessOrEqual(t, ratio, 5.0, "marginal ingest throughput improved implausibly; measurement suspect")
}

// ---------------------------------------------------------------------------
// Page cost flatness + index verification (SC-002/SC-004/SC-005).
// ---------------------------------------------------------------------------

// measureMedianLatency runs call once as a warm-up, then repeatedly within
// budget/maxIters, and returns the median sample; every sample is logged.
func measureMedianLatency(t *testing.T, name string, budget time.Duration, maxIters int, call func()) time.Duration {
	t.Helper()

	call() // warm-up: first-call planning/caching must not pollute the samples

	var samples []time.Duration
	deadline := time.Now().Add(budget)
	for len(samples) < maxIters && time.Now().Before(deadline) {
		start := time.Now()
		call()
		samples = append(samples, time.Since(start))
	}
	require.NotEmpty(t, samples, "%s: no samples measured", name)

	sorted := append([]time.Duration(nil), samples...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	median := sorted[len(sorted)/2]

	t.Logf("SCALING latency %s: median=%v min=%v max=%v iters=%d",
		name, median.Round(time.Microsecond), sorted[0].Round(time.Microsecond),
		sorted[len(sorted)-1].Round(time.Microsecond), len(samples))
	return median
}

// TestScalingPageCostFlatAndIndexed seeds the synthetic library at 1k, 10k
// and 100k tracks by direct bulk insert (production Track shapes), measures
// one fixed-size page of getAlbumList2, getArtists, getMusicDirectory and
// search3 - plus getSong and the playback resolve path (SC-004) - at every
// size, and verifies via explain that the query paths stay index-backed.
// Assertions are deliberately loose regression guards (they catch
// superlinear degradation, they do not certify flatness); the measured
// per-size latencies are what the handoff reports on the R5 question.
func TestScalingPageCostFlatAndIndexed(t *testing.T) {
	requireIntegration(t)

	accessible := accessibleMusic()
	accessible[scalingSubUser] = []string{"music"}
	nc, db := startIngestProvider(t, accessible, musicFolderSeed{
		userId:          scalingUser,
		spaceProviderId: "music",
		path:            "/",
	}, musicFolderSeed{
		userId:          scalingSubUser,
		spaceProviderId: "music",
		path:            "/artist000",
	})

	// The seeded Music Folder's ObjectID hex is the folder half of every
	// directory id.
	var folderDoc struct {
		ID bson.ObjectID `bson:"_id"`
	}
	require.NoError(t, db.Collection("musicFolders").FindOne(context.Background(), bson.M{"userId": scalingUser}).Decode(&folderDoc))
	folderHex := folderDoc.ID.Hex()

	// Constant targets across sizes: the queried album always exists.
	const probeAlbum = 42
	probeDirRel := fmt.Sprintf("artist%03d/album%06d", (probeAlbum/10)%64, probeAlbum)
	dirID, err := specid.NewDirectoryID(folderHex, probeDirRel)
	require.NoError(t, err)
	rootID, err := specid.NewDirectoryID(folderHex, "")
	require.NoError(t, err)

	type result struct {
		name   string
		median time.Duration
	}
	medians := map[string][]time.Duration{} // name -> per-size medians
	record := func(name string, d time.Duration) {
		medians[name] = append(medians[name], d)
	}

	queries := func(size int) {
		t.Helper()

		seedDur := bulkSeedScalingTracks(t, db, 0, size)
		t.Logf("SCALING seeding size=%d: bulk insert took %v", size, seedDur.Round(time.Millisecond))

		// ---- explain: index usage of every query path -------------------
		scalingAssertExplainPlans(t, db, size)

		// ---- the four named page queries --------------------------------
		record("getAlbumList2", measureMedianLatency(t, fmt.Sprintf("getAlbumList2@%d", size),
			2*time.Second, 5, func() {
				res := subsonicCall(t, nc, scalingUser, "getAlbumList2", map[string][]string{
					"type": {"newest"}, "offset": {"0"}, "size": {"20"},
				})
				require.Nil(t, res.Error, "getAlbumList2 failed")
			}))

		record("getArtists", measureMedianLatency(t, fmt.Sprintf("getArtists@%d", size),
			2*time.Second, 5, func() {
				res := subsonicCall(t, nc, scalingUser, "getArtists", map[string][]string{
					"offset": {"0"}, "size": {"20"},
				})
				require.Nil(t, res.Error, "getArtists failed")
			}))

		record("getMusicDirectory", measureMedianLatency(t, fmt.Sprintf("getMusicDirectory@%d", size),
			2*time.Second, 5, func() {
				res := subsonicCall(t, nc, scalingUser, "getMusicDirectory", map[string][]string{
					"id": {dirID.String()},
				})
				require.Nil(t, res.Error, "getMusicDirectory failed")
			}))

		record("getMusicDirectory(root)", measureMedianLatency(t, fmt.Sprintf("getMusicDirectory(root)@%d", size),
			2*time.Second, 5, func() {
				res := subsonicCall(t, nc, scalingUser, "getMusicDirectory", map[string][]string{
					"id": {rootID.String()},
				})
				require.Nil(t, res.Error, "getMusicDirectory(root) failed")
			}))

		record("getIndexes", measureMedianLatency(t, fmt.Sprintf("getIndexes@%d", size),
			2*time.Second, 5, func() {
				res := subsonicCall(t, nc, scalingUser, "getIndexes", map[string][]string{})
				require.Nil(t, res.Error, "getIndexes failed")
			}))

		record("search3", measureMedianLatency(t, fmt.Sprintf("search3@%d", size),
			2*time.Second, 5, func() {
				res := subsonicCall(t, nc, scalingUser, "search3", map[string][]string{
					"query":       {scalingSearchQuery},
					"songCount":   {"20"},
					"artistCount": {"20"},
					"albumCount":  {"20"},
				})
				require.Nil(t, res.Error, "search3 failed")
			}))

		// ---- SC-004 indirect: playback resolve + getSong point lookups --
		probe := findTrackById(t, db, scalingTrackID(probeAlbum*10+7))
		require.NotNil(t, probe, "probe track missing at size %d", size)
		songID := probe.Id.Hex()

		record("getSong", measureMedianLatency(t, fmt.Sprintf("getSong@%d", size),
			2*time.Second, 5, func() {
				res := subsonicCall(t, nc, scalingUser, "getSong", map[string][]string{
					"id": {songID},
				})
				require.Nil(t, res.Error, "getSong failed")
			}))

		record("resolve(audio)", measureMedianLatency(t, fmt.Sprintf("resolve(audio)@%d", size),
			2*time.Second, 5, func() {
				res := resolveCall(t, nc, scalingUser, songID, musicapi.MusicResolvePurposeAudio)
				require.Nil(t, res.Error, "resolve failed")
			}))
	}

	for _, size := range scalingSizes {
		queries(size)
	}

	// ---- a folder that is a small subtree of a big provider ------------
	// The albums/artists views are indexed by provider, so a user whose
	// folder covers one artist's directory must not pay for the whole
	// provider (data is still the 100k library here).
	for _, c := range []struct {
		method string
		params map[string][]string
	}{
		{"getAlbumList2", map[string][]string{"type": {"newest"}, "size": {"20"}}},
		{"getAlbumList2", map[string][]string{"type": {"alphabeticalByName"}, "size": {"20"}}},
		{"getArtists", map[string][]string{"size": {"20"}}},
	} {
		name := c.method + "(subfolder)"
		if t, ok := c.params["type"]; ok {
			name = c.method + "(subfolder," + t[0] + ")"
		}
		m := measureMedianLatency(t, name+"@100000", 2*time.Second, 5, func() {
			res := subsonicCall(t, nc, scalingSubUser, c.method, c.params)
			require.Nil(t, res.Error, "%s failed", name)
		})
		t.Logf("SCALING subfolder %s: %v", name, m.Round(time.Microsecond))
	}

	// ---- verdicts -------------------------------------------------------
	// Regression guard: no query may degrade superlinearly. Each step grows
	// the data 10x; allow up to 100x latency growth per step (generous: a
	// perfectly linear full-library aggregation already grows 10x per step,
	// and the guard only catches pathological blowup like O(n^2)).
	guardStepGrowth := 100.0
	for _, name := range []string{"getAlbumList2", "getArtists", "getMusicDirectory", "getMusicDirectory(root)", "getIndexes", "search3"} {
		values := medians[name]
		require.Len(t, values, len(scalingSizes), "missing measurements for %s", name)
		g1 := values[1].Seconds() / math.Max(values[0].Seconds(), 1e-6)
		g2 := values[2].Seconds() / math.Max(values[1].Seconds(), 1e-6)
		t.Logf("SCALING page-cost growth %s: %.1fx (1k->10k), %.1fx (10k->100k), total %.0fx (1k->100k)",
			name, g1, g2, values[2].Seconds()/math.Max(values[0].Seconds(), 1e-6))
		assert.LessOrEqual(t, g1, guardStepGrowth, "%s degraded superlinearly from 1k to 10k", name)
		assert.LessOrEqual(t, g2, guardStepGrowth, "%s degraded superlinearly from 10k to 100k", name)
	}

	// R5 verdict input: whether page cost grew materially (>=10x) from 1k to
	// 100k for any of the four queries. Logged, not asserted - the follow-up
	// decision belongs to the work-package review, not to this benchmark.
	for _, name := range []string{"getAlbumList2", "getArtists", "getMusicDirectory", "getMusicDirectory(root)", "getIndexes", "search3"} {
		values := medians[name]
		growth := values[2].Seconds() / math.Max(values[0].Seconds(), 1e-6)
		verdict := "flat"
		if growth >= 10 {
			verdict = "GREW -> R5 materialized projection recommended"
		}
		t.Logf("SCALING R5 verdict for %s: %.1fx page-cost growth 1k->100k: %s", name, growth, verdict)
	}
}

// ---------------------------------------------------------------------------
// explain plumbing (pattern: file-indexer/fileindexer/list_integration_test.go)
// ---------------------------------------------------------------------------

// scalingVisibleFilter mirrors library.go's visibleTracksFilter composition
// for the benchmark user's single folder (pino's "/" folder resolving to
// physical-music at /mounted/music): not deleted, no tag error, under the
// folder's physical root. Kept in sync with access.go by hand; the explain
// assertions below only prove the DATA-ACCESS leaf of the production queries.
func scalingVisibleFilter() bson.M {
	return bson.M{"$and": bson.A{
		bson.M{"deleted": bson.M{"$ne": true}},
		bson.M{"tagError": bson.M{"$in": bson.A{"", nil}}},
		bson.M{
			"providerId": scalingProviderId,
			"path":       bson.M{"$gte": scalingRoot + "/", "$lt": scalingRoot + "0"},
		},
	}}
}

// scalingExplainRuns explains one command and returns the decoded result
// with default-document decoding (nested maps, like the file-indexer test).
func scalingExplainRuns(t *testing.T, db *mongo.Database, label string, command bson.D) bson.M {
	t.Helper()

	wrapped := bson.D{
		{Key: "explain", Value: command},
		{Key: "verbosity", Value: "executionStats"},
	}
	raw, err := db.RunCommand(context.Background(), wrapped).Raw()
	require.NoError(t, err, "explain %s", label)

	var out bson.M
	dec := bson.NewDecoder(bson.NewDocumentReader(bytes.NewReader(raw)))
	dec.DefaultDocumentM()
	require.NoError(t, dec.Decode(&out), "decode explain %s", label)
	return out
}

// scalingFindLeafStages walks a winning plan tree and returns the stage name
// of every data-access leaf (IXSCAN/COLLSCAN), following wrapper stages and
// $or branches (inputStage/inputStages).
func scalingFindLeafStages(plan bson.M) []string {
	stage, _ := plan["stage"].(string)
	if stage == "IXSCAN" || stage == "COLLSCAN" {
		return []string{stage}
	}

	var stages []string
	if inputStage, ok := plan["inputStage"].(bson.M); ok {
		stages = append(stages, scalingFindLeafStages(inputStage)...)
	}
	if inputStages, ok := plan["inputStages"].(bson.A); ok {
		for _, s := range inputStages {
			if sub, ok := s.(bson.M); ok {
				stages = append(stages, scalingFindLeafStages(sub)...)
			}
		}
	}
	return stages
}

// scalingFindIndexNames collects every indexName in a plan tree.
func scalingFindIndexNames(plan bson.M) []string {
	var names []string
	if name, ok := plan["indexName"].(string); ok {
		names = append(names, name)
	}
	if inputStage, ok := plan["inputStage"].(bson.M); ok {
		names = append(names, scalingFindIndexNames(inputStage)...)
	}
	if inputStages, ok := plan["inputStages"].(bson.A); ok {
		for _, s := range inputStages {
			if sub, ok := s.(bson.M); ok {
				names = append(names, scalingFindIndexNames(sub)...)
			}
		}
	}
	return names
}

// scalingRequireIndexed explains one command and asserts that EVERY
// data-access leaf of the winning plan is an IXSCAN (never a COLLSCAN), and
// that each of wantIndexes appears among the plan's index names. Logs the
// leaves and index names for the handoff report.
func scalingRequireIndexed(t *testing.T, db *mongo.Database, label string, size int, command bson.D, wantIndexes ...string) {
	t.Helper()

	plan := scalingExplainRuns(t, db, label, command)
	queryPlanner, ok := plan["queryPlanner"].(bson.M)
	require.True(t, ok, "explain %s missing queryPlanner: %v", label, plan)
	winningPlan, ok := queryPlanner["winningPlan"].(bson.M)
	require.True(t, ok, "explain %s missing winningPlan: %v", label, plan)

	leaves := scalingFindLeafStages(winningPlan)
	names := scalingFindIndexNames(winningPlan)
	t.Logf("SCALING plan %-40s size=%-6d leaves=%v indexes=%v", label, size, leaves, names)

	require.NotEmpty(t, leaves, "%s: no data-access stage in plan: %v", label, winningPlan)
	for _, leaf := range leaves {
		assert.NotEqual(t, "COLLSCAN", leaf, "%s degraded to a collection scan at size %d; plan: %v", label, size, winningPlan)
		assert.Equal(t, "IXSCAN", leaf, "%s: unexpected data-access stage %s at size %d; plan: %v", label, leaf, size, winningPlan)
	}
	for _, want := range wantIndexes {
		assert.Contains(t, names, want, "%s: expected index %s at size %d; plan: %v", label, want, size, winningPlan)
	}
}

// scalingAssertExplainPlans verifies the data-access leaves of the query
// paths at the given library size (pattern:
// file-indexer/fileindexer/list_integration_test.go). Every leaf must be an
// index scan; the album/artist list paths run on the derived views, so they
// are explained there.
//
//   - getMusicDirectory: the skip-scan step (one child lookup on the
//     {providerId, dir} range) and the direct-children Find on dir equality.
//   - album list: the views Find with the folder filter, sorted and limited.
//   - search3 songs: the token filter on tracks.
func scalingAssertExplainPlans(t *testing.T, db *mongo.Database, size int) {
	t.Helper()

	visible := scalingVisibleFilter()

	scalingRequireIndexed(t, db, "getMusicDirectory(child skip-scan)", size, bson.D{
		{Key: "find", Value: "tracks"},
		{Key: "filter", Value: bson.M{
			"providerId": scalingProviderId,
			"dir":        bson.M{"$gte": scalingRoot + "/", "$lt": scalingRoot + "0"},
			"deleted":    bson.M{"$ne": true},
			"tagError":   bson.M{"$in": bson.A{"", nil}},
		}},
		{Key: "sort", Value: bson.M{"dir": 1}},
		{Key: "limit", Value: 1},
	}, "tracks_providerId_dir_idx")

	scalingRequireIndexed(t, db, "getMusicDirectory(direct tracks)", size, bson.D{
		{Key: "find", Value: "tracks"},
		{Key: "filter", Value: bson.M{"$and": bson.A{visible, bson.M{"providerId": scalingProviderId, "dir": scalingTrackDir(0)}}}},
		{Key: "sort", Value: bson.M{"_id": 1}},
	}, "tracks_providerId_dir_idx")

	viewFilter := bson.M{"locations.providerId": scalingProviderId}
	scalingRequireIndexed(t, db, "getAlbumList2(albums view, newest)", size, bson.D{
		{Key: "find", Value: "albums"},
		{Key: "filter", Value: viewFilter},
		{Key: "sort", Value: bson.D{{Key: "createdAt", Value: -1}, {Key: "_id", Value: 1}}},
		{Key: "limit", Value: 20},
	}, "albums_provider_createdAt_idx")
	scalingRequireIndexed(t, db, "getArtists(artists view)", size, bson.D{
		{Key: "find", Value: "artists"},
		{Key: "filter", Value: viewFilter},
		{Key: "sort", Value: bson.D{{Key: "sortName", Value: 1}, {Key: "_id", Value: 1}}},
		{Key: "limit", Value: 20},
	}, "artists_provider_sortName_idx")

	var and bson.A
	for _, tok := range music.SearchTokensFor(scalingSearchQuery, "", "", "") {
		and = append(and, bson.M{"searchTokens": bson.M{"$regex": "^" + regexp.QuoteMeta(tok)}})
	}
	scalingRequireIndexed(t, db, "search3(songs)", size, bson.D{
		{Key: "find", Value: "tracks"},
		{Key: "filter", Value: bson.M{"$and": append(bson.A{visible}, and...)}},
		{Key: "sort", Value: bson.M{"_id": 1}},
		{Key: "limit", Value: 20},
	})
	scalingRequireIndexed(t, db, "search3(albums view)", size, bson.D{
		{Key: "find", Value: "albums"},
		{Key: "filter", Value: bson.M{"$and": append(bson.A{viewFilter}, and...)}},
		{Key: "sort", Value: bson.D{{Key: "sortName", Value: 1}, {Key: "_id", Value: 1}}},
		{Key: "limit", Value: 20},
	})
}
