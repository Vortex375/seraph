// Copyright © 2024 Benjamin Schmitz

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

package galleryai_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
	"umbasa.net/seraph/events"
	"umbasa.net/seraph/gallery-ai/galleryai"
	"umbasa.net/seraph/logging"
	"umbasa.net/seraph/tracing"
)

var (
	setupOnce   sync.Once
	setupErr    error
	natsServer  *server.Server
	pgContainer testcontainers.Container
	dbURL       string
)

func TestMain(m *testing.M) {
	code := m.Run()
	if natsServer != nil {
		natsServer.Shutdown()
	}
	if pgContainer != nil {
		testcontainers.TerminateContainer(pgContainer)
	}
	os.Exit(code)
}

// requireIntegration starts embedded NATS and a pgvector Postgres once, and
// skips the calling test when Docker is unavailable.
func requireIntegration(t *testing.T) {
	t.Helper()
	setupOnce.Do(func() { setupErr = setup() })
	if setupErr != nil {
		t.Skipf("integration environment unavailable: %v", setupErr)
	}
}

func setup() error {
	var err error
	natsServer, err = server.NewServer(&server.Options{JetStream: true, StoreDir: os.TempDir() + "/gallery-ai-test-nats", Port: server.RANDOM_PORT})
	if err != nil {
		return fmt.Errorf("embedded NATS: %w", err)
	}
	natsServer.Start()
	if !natsServer.ReadyForConnections(10 * time.Second) {
		return fmt.Errorf("embedded NATS server did not become ready")
	}

	pgContainer, err = testcontainers.GenericContainer(context.Background(), testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			Image:        "agnohq/pgvector:18",
			ExposedPorts: []string{"5432/tcp"},
			Env:          map[string]string{"POSTGRES_USER": "ai", "POSTGRES_PASSWORD": "ai", "POSTGRES_DB": "gallery_ai_test"},
			WaitingFor:   wait.ForLog("database system is ready to accept connections").WithOccurrence(2).WithStartupTimeout(2 * time.Minute),
		},
		Started: true,
	})
	if err != nil {
		return fmt.Errorf("starting postgres testcontainer (is Docker available?): %w", err)
	}
	endpoint, err := pgContainer.Endpoint(context.Background(), "")
	if err != nil {
		return err
	}
	dbURL = fmt.Sprintf("postgres://ai:ai@%s/gallery_ai_test?sslmode=disable", endpoint)
	// the readiness log line can precede the first accepted connection
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(500 * time.Millisecond) {
		if err = galleryai.ApplyMigrations(dbURL); err == nil || time.Now().After(deadline) {
			return err
		}
	}
}

// fakeML is an httptest stand-in for the Immich machine-learning container.
type fakeML struct {
	srv     *httptest.Server
	calls   atomic.Int32
	status  atomic.Int32
	entries atomic.Value // last "entries" form field

	textStatus atomic.Int32 // status for text (tag prompt) requests
	visual     atomic.Int32 // image requests seen

	faces sync.Map // photo path -> []string face embeddings (vec JSON); default one face vec(2)
}

func vec(first float32) string {
	v := make([]float32, 512)
	v[0] = first
	b, _ := json.Marshal(v)
	return string(b)
}

// vec2 is a 512-d vector with only the first two components set.
func vec2(a, b float32) string {
	v := make([]float32, 512)
	v[0], v[1] = a, b
	out, _ := json.Marshal(v)
	return string(out)
}

func newFakeML(t *testing.T) *fakeML {
	f := &fakeML{}
	f.status.Store(200)
	f.textStatus.Store(200)
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.calls.Add(1)
		if s := int(f.status.Load()); s != 200 {
			http.Error(w, "boom", s)
			return
		}
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		f.entries.Store(r.FormValue("entries"))
		w.Header().Set("Content-Type", "application/json")
		if text := r.FormValue("text"); text != "" {
			if s := int(f.textStatus.Load()); s != 200 {
				http.Error(w, "boom", s)
				return
			}
			// prompt "match" is parallel to the fake image embedding, anything else orthogonal
			emb := vec2(0, 1)
			if text == "match" {
				emb = vec2(1, 0)
			}
			json.NewEncoder(w).Encode(map[string]any{"clip": emb})
			return
		}
		f.visual.Add(1)
		embs := []string{vec(2)}
		if img, _, err := r.FormFile("image"); err == nil {
			path, _ := io.ReadAll(img)
			if v, ok := f.faces.Load(string(path)); ok {
				embs = v.([]string)
			}
		}
		faces := []map[string]any{}
		for _, emb := range embs {
			faces = append(faces, map[string]any{
				"boundingBox": map[string]int{"x1": 100, "y1": 50, "x2": 200, "y2": 150},
				"embedding":   emb,
				"score":       0.9,
			})
		}
		json.NewEncoder(w).Encode(map[string]any{
			"clip":               vec(1),
			"facial-recognition": faces,
			"imageWidth":         400,
			"imageHeight":        200,
		})
	}))
	t.Cleanup(f.srv.Close)
	return f
}

type fakeThumbs struct {
	err   error
	calls atomic.Int32
}

func (f *fakeThumbs) Thumbnail(ctx context.Context, providerID, path string) ([]byte, error) {
	f.calls.Add(1)
	if f.err != nil {
		return nil, f.err
	}
	return []byte(path), nil
}

type env struct {
	pool   *pgxpool.Pool
	js     jetstream.JetStream
	nc     *nats.Conn
	ml     *fakeML
	thumbs *fakeThumbs
	svc    *galleryai.Service
	stop   func()
	jobs   *jobLog
}

// jobLog records every JobEvent published on seraph.jobs.>, in order per key.
type jobLog struct {
	mu     sync.Mutex
	events map[string][]events.JobEvent
}

func subscribeJobs(t *testing.T, nc *nats.Conn) *jobLog {
	l := &jobLog{events: map[string][]events.JobEvent{}}
	sub, err := nc.Subscribe(events.JobsTopic, func(m *nats.Msg) {
		ev := events.JobEvent{}
		if ev.Unmarshal(m.Data) == nil {
			l.mu.Lock()
			l.events[ev.Key] = append(l.events[ev.Key], ev)
			l.mu.Unlock()
		}
	})
	require.NoError(t, err)
	require.NoError(t, nc.Flush())
	t.Cleanup(func() { sub.Unsubscribe() })
	return l
}

func (l *jobLog) history(key string) []events.JobEvent {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]events.JobEvent(nil), l.events[key]...)
}

// last is the latest event of key, or the zero event.
func (l *jobLog) last(key string) events.JobEvent {
	h := l.history(key)
	if len(h) == 0 {
		return events.JobEvent{}
	}
	return h[len(h)-1]
}

func start(t *testing.T) *env { return startSeeded(t, "") }

// startSeeded runs seedSQL (if any) before the service starts.
func startSeeded(t *testing.T, seedSQL string) *env {
	return startWith(t, startOpts{seed: seedSQL})
}

type startOpts struct {
	seed     string
	keep     bool // keep the database content of a previous start (no truncate)
	tags     []galleryai.TagConfig
	hook     func(*pgxpool.Pool) // runs once before the re-tag pass records its result
	down     bool                // ML text requests fail until fakeML.textStatus is reset
	minScore float64             // Config.SearchMinScore
}

func startWith(t *testing.T, o startOpts) *env {
	seedSQL := o.seed
	requireIntegration(t)

	pool, err := pgxpool.New(context.Background(), dbURL)
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	if !o.keep {
		_, err = pool.Exec(context.Background(), `TRUNCATE photos, persons, faces, photo_embeddings, photo_tags CASCADE; UPDATE tag_state SET config_hash = ''`)
		require.NoError(t, err)
	}
	if seedSQL != "" {
		_, err = pool.Exec(context.Background(), seedSQL)
		require.NoError(t, err)
	}

	nc, err := nats.Connect(natsServer.ClientURL())
	require.NoError(t, err)
	t.Cleanup(nc.Close)
	js, err := jetstream.New(nc)
	require.NoError(t, err)

	e := &env{pool: pool, js: js, nc: nc, ml: newFakeML(t), thumbs: &fakeThumbs{}}
	if o.down {
		e.ml.textStatus.Store(503)
	}
	cfg := galleryai.Config{MLURL: e.ml.srv.URL, ClipModel: "clip-test", FaceModel: "buffalo_l", FaceMinScore: 0.7, MaxDistance: 0.5, MinFaces: 3, DeferredInterval: time.Hour, MaxAckPending: 2, Tags: o.tags, SearchMinScore: o.minScore}
	svc := galleryai.New(galleryai.Params{
		Config: cfg, Pool: pool, ML: galleryai.NewMLClient(cfg), Thumbs: e.thumbs, Js: js, Nc: nc,
		Logger: logging.New(logging.Params{}), Tracing: tracing.NewNoopTracing(),
	})
	e.svc = svc
	e.jobs = subscribeJobs(t, nc)
	galleryai.SetPollInterval(svc, 100*time.Millisecond)
	galleryai.SetRetryDelay(svc, 200*time.Millisecond)
	galleryai.SetTagRetryDelay(svc, 50*time.Millisecond)
	if o.hook != nil {
		var once sync.Once
		galleryai.SetBeforeTagStateWrite(svc, func() { once.Do(func() { o.hook(pool) }) })
	}
	require.NoError(t, svc.Start())
	var stopOnce sync.Once
	e.stop = func() { stopOnce.Do(svc.Stop) }
	t.Cleanup(func() {
		e.stop()
		js.DeleteStream(context.Background(), events.GalleryPhotoChangedStream)
	})
	return e
}

func (e *env) publish(t *testing.T, change string, seq int64) {
	e.publishEvent(t, events.GalleryPhotoChangedEvent{ProviderID: "p", Path: "/a.jpg", Change: change, Seq: seq})
}

func (e *env) publishEvent(t *testing.T, ev events.GalleryPhotoChangedEvent) {
	data, _ := json.Marshal(ev)
	_, err := e.js.Publish(context.Background(), events.GalleryPhotoChangedTopic, data)
	require.NoError(t, err)
}

// waitAcked waits until the work-queue stream is empty, i.e. everything was acked.
func (e *env) waitAcked(t *testing.T) {
	t.Helper()
	require.Eventually(t, func() bool {
		s, err := e.js.Stream(context.Background(), events.GalleryPhotoChangedStream)
		if err != nil {
			return false
		}
		info, err := s.Info(context.Background())
		return err == nil && info.State.Msgs == 0
	}, 10*time.Second, 50*time.Millisecond)
}

func (e *env) count(t *testing.T, table string) int {
	var n int
	require.NoError(t, e.pool.QueryRow(context.Background(), `SELECT count(*) FROM `+table).Scan(&n))
	return n
}

func (e *env) photo(t *testing.T) (seq int64, deleted bool, errText *string) {
	require.NoError(t, e.pool.QueryRow(context.Background(), `SELECT seq, deleted, error FROM photos WHERE provider_id='p' AND path='/a.jpg'`).Scan(&seq, &deleted, &errText))
	return
}

func TestUpsertedStoresEmbeddingAndNormalisedFaces(t *testing.T) {
	e := start(t)
	e.publish(t, events.GalleryPhotoUpserted, 5)
	e.waitAcked(t)

	seq, deleted, errText := e.photo(t)
	assert.EqualValues(t, 5, seq)
	assert.False(t, deleted)
	assert.Nil(t, errText)
	assert.Equal(t, 1, e.count(t, "photo_embeddings"))
	assert.Equal(t, 1, e.count(t, "faces"))

	var x1, y1, x2, y2, score float32
	require.NoError(t, e.pool.QueryRow(context.Background(), `SELECT box_x1, box_y1, box_x2, box_y2, score FROM faces`).Scan(&x1, &y1, &x2, &y2, &score))
	assert.Equal(t, []float32{0.25, 0.25, 0.5, 0.75}, []float32{x1, y1, x2, y2})
	assert.InDelta(t, 0.9, score, 1e-6)

	var model string
	require.NoError(t, e.pool.QueryRow(context.Background(), `SELECT model FROM photos`).Scan(&model))
	assert.Equal(t, "clip-test", model)
	assert.Contains(t, e.ml.entries.Load(), `"modelName":"clip-test"`)
}

func TestStaleAndReplayedUpsertedAckedWithoutML(t *testing.T) {
	e := start(t)
	e.publish(t, events.GalleryPhotoUpserted, 5)
	e.waitAcked(t)
	require.EqualValues(t, 1, e.ml.calls.Load())

	e.publish(t, events.GalleryPhotoUpserted, 5) // replay
	e.publish(t, events.GalleryPhotoUpserted, 3) // stale
	e.waitAcked(t)

	assert.EqualValues(t, 1, e.ml.calls.Load())
	assert.EqualValues(t, 1, e.thumbs.calls.Load())
	seq, _, _ := e.photo(t)
	assert.EqualValues(t, 5, seq)
}

func TestDeletedRemovesResultsAndStaleUpsertDoesNotResurrect(t *testing.T) {
	e := start(t)
	e.publish(t, events.GalleryPhotoUpserted, 5)
	e.waitAcked(t)

	_, err := e.pool.Exec(context.Background(), `INSERT INTO photo_tags VALUES ('p', '/a.jpg', 'pet', 0.9)`)
	require.NoError(t, err)
	_, err = e.pool.Exec(context.Background(), `
		WITH p AS (INSERT INTO persons DEFAULT VALUES RETURNING id)
		UPDATE faces SET person_id = (SELECT id FROM p)`)
	require.NoError(t, err)

	e.publish(t, events.GalleryPhotoDeleted, 6)
	e.waitAcked(t)

	seq, deleted, _ := e.photo(t)
	assert.EqualValues(t, 6, seq)
	assert.True(t, deleted)
	for _, table := range []string{"photo_embeddings", "photo_tags", "faces", "persons"} {
		assert.Equal(t, 0, e.count(t, table), table)
	}

	calls := e.ml.calls.Load()
	e.publish(t, events.GalleryPhotoUpserted, 4)
	e.waitAcked(t)
	assert.Equal(t, calls, e.ml.calls.Load())
	assert.Equal(t, 0, e.count(t, "photo_embeddings"))
	_, deleted, _ = e.photo(t)
	assert.True(t, deleted)
}

func TestUnsupportedThumbnailRecordsErrorAndAcks(t *testing.T) {
	e := start(t)
	e.thumbs.err = galleryai.PermanentForTest(fmt.Errorf("thumbnailer: unsupported"))
	e.publish(t, events.GalleryPhotoUpserted, 2)
	e.waitAcked(t)

	seq, _, errText := e.photo(t)
	assert.EqualValues(t, 2, seq)
	require.NotNil(t, errText)
	assert.True(t, strings.Contains(*errText, "unsupported"))
	assert.EqualValues(t, 0, e.ml.calls.Load())
	assert.Equal(t, 0, e.count(t, "photo_embeddings"))
}

func TestML503LeavesMessageUnackedUntilRecovery(t *testing.T) {
	e := start(t)
	e.ml.status.Store(503)
	e.publish(t, events.GalleryPhotoUpserted, 1)

	require.Eventually(t, func() bool { return e.ml.calls.Load() >= 2 }, 10*time.Second, 50*time.Millisecond, "message must be redelivered")
	assert.Equal(t, 0, e.count(t, "photos"))
	s, err := e.js.Stream(context.Background(), events.GalleryPhotoChangedStream)
	require.NoError(t, err)
	info, err := s.Info(context.Background())
	require.NoError(t, err)
	assert.EqualValues(t, 1, info.State.Msgs)

	e.ml.status.Store(200)
	e.waitAcked(t)
	assert.Equal(t, 1, e.count(t, "photo_embeddings"))
}

// With ML down every message is NAK'd for redelivery; the analysis Job must keep
// reporting that backlog, then go idle once everything is analysed.
func TestAnalysisJobReportsBacklogThroughMLOutageThenIdle(t *testing.T) {
	e := start(t)
	e.ml.status.Store(503)
	const n = 6
	for i := range n {
		data, _ := json.Marshal(events.GalleryPhotoChangedEvent{ProviderID: "p", Path: fmt.Sprintf("/%d.jpg", i), Change: events.GalleryPhotoUpserted, Seq: 1})
		_, err := e.js.Publish(context.Background(), events.GalleryPhotoChangedTopic, data)
		require.NoError(t, err)
	}

	require.Eventually(t, func() bool { return e.jobs.last("gallery-ai.analysis").Pending == n }, 10*time.Second, 20*time.Millisecond)
	// let several NAK/redelivery rounds (200 ms) and polls (100 ms) pass
	calls := e.ml.calls.Load()
	require.Eventually(t, func() bool { return e.ml.calls.Load() >= calls+n }, 10*time.Second, 20*time.Millisecond)
	last := e.jobs.last("gallery-ai.analysis")
	assert.Equal(t, "running", last.State)
	assert.EqualValues(t, n, last.Pending)
	assert.Equal(t, "0 analysed, 6 waiting", last.StatusMessage)
	assert.Equal(t, "AI classification", last.Description)

	e.ml.status.Store(200)
	require.Eventually(t, func() bool { return e.jobs.last("gallery-ai.analysis").State == "idle" }, 10*time.Second, 20*time.Millisecond)
	last = e.jobs.last("gallery-ai.analysis")
	assert.EqualValues(t, 0, last.Pending)
	assert.Equal(t, "6 analysed, 0 waiting", last.StatusMessage)

	// the backlog only ever falls once all events are queued
	prev, full := int64(n), false
	for _, ev := range e.jobs.history("gallery-ai.analysis") {
		full = full || ev.Pending == n
		if full {
			assert.LessOrEqual(t, ev.Pending, prev)
			prev = ev.Pending
		}
	}
}

func TestGroupDigits(t *testing.T) {
	for in, want := range map[int64]string{0: "0", 12: "12", 4210: "4,210", 12876: "12,876", 1234567: "1,234,567"} {
		assert.Equal(t, want, galleryai.GroupDigits(in))
	}
}

func TestModelSweepReanalysesOnlyStaleLivePhotos(t *testing.T) {
	e := startSeeded(t, `INSERT INTO photos (provider_id, path, seq, deleted, model) VALUES
		('p', '/old1.jpg', 7, false, 'old'),
		('p', '/old2.jpg', 8, false, NULL),
		('p', '/current.jpg', 9, false, 'clip-test'),
		('p', '/gone.jpg', 10, true, NULL)`)

	require.Eventually(t, func() bool { return e.count(t, "photo_embeddings") == 2 }, 10*time.Second, 50*time.Millisecond)
	assert.EqualValues(t, 2, e.ml.calls.Load())
	assert.EqualValues(t, 2, e.thumbs.calls.Load())

	rows, err := e.pool.Query(context.Background(), `SELECT path, seq, deleted, model FROM photos ORDER BY path`)
	require.NoError(t, err)
	type row struct {
		path    string
		seq     int64
		deleted bool
		model   *string
	}
	var got []row
	for rows.Next() {
		var r row
		require.NoError(t, rows.Scan(&r.path, &r.seq, &r.deleted, &r.model))
		got = append(got, r)
	}
	rows.Close()
	m := "clip-test"
	assert.Equal(t, []row{
		{"/current.jpg", 9, false, &m},
		{"/gone.jpg", 10, true, nil},
		{"/old1.jpg", 7, false, &m},
		{"/old2.jpg", 8, false, &m},
	}, got)
	assert.Equal(t, 0, e.count(t, "photo_embeddings WHERE path IN ('/current.jpg', '/gone.jpg')"))
}

// tag fixtures: the fake image embedding is (1,0); prompt "match" embeds to (1,0), anything else to (0,1)
func tagSet(mixedThreshold float64) []galleryai.TagConfig {
	return []galleryai.TagConfig{
		{Tag: "hit", Prompts: []string{"match"}, Threshold: 0.9},
		{Tag: "miss", Prompts: []string{"other"}, Threshold: 0.1},
		{Tag: "mixed", Prompts: []string{"match", "other"}, Threshold: mixedThreshold}, // cosine 0.7071
	}
}

func (e *env) tags(t *testing.T) map[string]float64 {
	rows, err := e.pool.Query(context.Background(), `SELECT tag, score FROM photo_tags ORDER BY tag`)
	require.NoError(t, err)
	defer rows.Close()
	got := map[string]float64{}
	for rows.Next() {
		var tag string
		var score float64
		require.NoError(t, rows.Scan(&tag, &score))
		got[tag] = score
	}
	return got
}

func TestAnalysisStoresTagsAboveThresholdOnly(t *testing.T) {
	e := startWith(t, startOpts{tags: tagSet(0.7)})
	e.publish(t, events.GalleryPhotoUpserted, 1)
	e.waitAcked(t)
	require.Eventually(t, func() bool { return e.count(t, "photo_tags") > 0 }, 10*time.Second, 50*time.Millisecond)

	got := e.tags(t)
	assert.Len(t, got, 2)
	assert.InDelta(t, 1.0, got["hit"], 1e-5)
	assert.InDelta(t, 0.7071, got["mixed"], 1e-3)
}

// seeds one live photo per path with embedding (1,0), the current model and stale tags
const seedTagged = `
	INSERT INTO photos (provider_id, path, seq, model) VALUES ('p', '/1.jpg', 1, 'clip-test'), ('p', '/2.jpg', 2, 'clip-test');
	INSERT INTO photo_embeddings SELECT provider_id, path, ('[1,' || repeat('0,', 510) || '0]')::vector FROM photos;
	INSERT INTO photo_tags SELECT provider_id, path, 'stale', 1 FROM photos;`

func TestTagConfigChangeRetagsFromStoredEmbeddingsWithoutImageCalls(t *testing.T) {
	cfgHash := func(e *env) string {
		var h string
		require.NoError(t, e.pool.QueryRow(context.Background(), `SELECT config_hash FROM tag_state`).Scan(&h))
		return h
	}

	e1 := startWith(t, startOpts{seed: seedTagged, tags: tagSet(0.7)})
	require.Eventually(t, func() bool { return cfgHash(e1) != "" }, 10*time.Second, 50*time.Millisecond)
	assert.Equal(t, 4, e1.count(t, "photo_tags")) // hit + mixed on both photos, stale gone
	require.Eventually(t, func() bool { return e1.jobs.last("gallery-ai.tagging").State == "completed" }, 10*time.Second, 50*time.Millisecond)
	tagging := e1.jobs.last("gallery-ai.tagging")
	assert.EqualValues(t, 2, tagging.Total)
	assert.Equal(t, tagging.Total, tagging.Done)
	e1.stop()

	e2 := startWith(t, startOpts{keep: true, tags: tagSet(0.8)})
	require.Eventually(t, func() bool { return e2.count(t, "photo_tags") == 2 }, 10*time.Second, 50*time.Millisecond)
	assert.Equal(t, map[string]float64{"hit": 1}, roundTags(e2.tags(t)))
	assert.EqualValues(t, 0, e2.ml.visual.Load(), "re-tagging must not call the ML server for images")
	assert.EqualValues(t, 0, e2.thumbs.calls.Load())
	e2.stop()

	// unchanged config: no pass, so a hand-planted tag survives
	e3 := startWith(t, startOpts{keep: true, tags: tagSet(0.8)})
	_, err := e3.pool.Exec(context.Background(), `INSERT INTO photo_tags VALUES ('p', '/1.jpg', 'planted', 1)`)
	require.NoError(t, err)
	e3.stop()
	e4 := startWith(t, startOpts{keep: true, tags: tagSet(0.8)})
	time.Sleep(500 * time.Millisecond)
	assert.Equal(t, 3, e4.count(t, "photo_tags"))
}

func roundTags(m map[string]float64) map[string]float64 {
	for k, v := range m {
		m[k] = float64(int(v*100+0.5)) / 100
	}
	return m
}

func TestPhotosStoredBeforeTagEmbeddingsReadyGetTagged(t *testing.T) {
	// first run completes a pass, so only store's "tagging skipped" mark can trigger the next one
	e1 := startWith(t, startOpts{tags: tagSet(0.7)})
	require.Eventually(t, func() bool {
		var h string
		e1.pool.QueryRow(context.Background(), `SELECT config_hash FROM tag_state`).Scan(&h)
		return h != ""
	}, 10*time.Second, 50*time.Millisecond)
	e1.stop()

	e2 := startWith(t, startOpts{keep: true, tags: tagSet(0.7), down: true})
	e2.publish(t, events.GalleryPhotoUpserted, 1)
	e2.waitAcked(t)
	assert.Equal(t, 1, e2.count(t, "photo_embeddings"))
	assert.Equal(t, 0, e2.count(t, "photo_tags"))

	e2.ml.textStatus.Store(200) // ML text endpoint recovers; the background retry picks it up
	require.Eventually(t, func() bool { return e2.count(t, "photo_tags") == 2 }, 10*time.Second, 50*time.Millisecond)
}

// A store that skipped tagging commits after the re-tag pass processed its batches
// but before the pass records its result: the pass must notice and run again.
func TestRetagRerunsWhenTaggingWasSkippedDuringPass(t *testing.T) {
	e := startWith(t, startOpts{seed: seedTagged, tags: tagSet(0.7), hook: func(pool *pgxpool.Pool) {
		_, err := pool.Exec(context.Background(), `
			INSERT INTO photos (provider_id, path, seq, model) VALUES ('p', '/late.jpg', 3, 'clip-test');
			INSERT INTO photo_embeddings VALUES ('p', '/late.jpg', ('[1,' || repeat('0,', 510) || '0]')::vector);
			UPDATE tag_state SET config_hash = 'pending:' || gen_random_uuid()`)
		assert.NoError(t, err)
	}})
	require.Eventually(t, func() bool {
		return e.count(t, "photo_tags WHERE path = '/late.jpg'") == 2
	}, 10*time.Second, 50*time.Millisecond)
	assert.Equal(t, 6, e.count(t, "photo_tags"))
	require.Eventually(t, func() bool {
		var h string
		e.pool.QueryRow(context.Background(), `SELECT config_hash FROM tag_state`).Scan(&h)
		return h != "" && !strings.HasPrefix(h, "pending:")
	}, 10*time.Second, 50*time.Millisecond)
}

func TestEnsureDatabaseCreatesMissingDatabaseIdempotently(t *testing.T) {
	requireIntegration(t)
	url := strings.Replace(dbURL, "/gallery_ai_test?", "/gallery_ai_created?", 1)
	require.NoError(t, galleryai.EnsureDatabase(context.Background(), url))
	require.NoError(t, galleryai.EnsureDatabase(context.Background(), url))
	require.NoError(t, galleryai.ApplyMigrations(url))
}

// --- photo metadata (Capture Date and Place) storage -------------------------

// photoMeta holds the metadata columns of one photos row; nil fields are SQL NULL.
type photoMeta struct {
	capturedAt       *int64
	capturedAtOffset *int
	countryCode      *string
	country          *string
	admin1Code       *string
	admin1           *string
	localityId       *int64
	locality         *string
	metaSeq          *int64
}

func (e *env) photoMeta(t *testing.T, path string) photoMeta {
	t.Helper()
	var m photoMeta
	require.NoError(t, e.pool.QueryRow(context.Background(), `
		SELECT captured_at, captured_at_offset, country_code, country, admin1_code, admin1, locality_id, locality, meta_seq
		FROM photos WHERE provider_id = 'p' AND path = $1`, path).Scan(
		&m.capturedAt, &m.capturedAtOffset, &m.countryCode, &m.country, &m.admin1Code, &m.admin1, &m.localityId, &m.locality, &m.metaSeq))
	return m
}

func lisbonPlace() *events.GalleryPhotoPlace {
	return &events.GalleryPhotoPlace{
		CountryCode: "PT", Country: "Portugal",
		Admin1Code: "14", Admin1: "Lisbon",
		LocalityId: 2267057, Locality: "Lisbon",
	}
}

func testMeta(capturedAt int64, offset *int, place *events.GalleryPhotoPlace) *events.GalleryPhotoMeta {
	return &events.GalleryPhotoMeta{CapturedAt: capturedAt, CapturedAtOffset: offset, Place: place}
}

// faces lists a photo's faces in a stable order, as strings including the manual flag.
func (e *env) faces(t *testing.T) []string {
	t.Helper()
	rows, err := e.pool.Query(context.Background(), `
		SELECT box_x1::text, box_y1::text, box_x2::text, box_y2::text, score::text, manual, deferred, clustered, embedding::text
		FROM faces WHERE provider_id = 'p' AND path = '/a.jpg'`)
	require.NoError(t, err)
	defer rows.Close()
	var out []string
	for rows.Next() {
		var x1, y1, x2, y2, score, emb string
		var manual, deferred, clustered bool
		require.NoError(t, rows.Scan(&x1, &y1, &x2, &y2, &score, &manual, &deferred, &clustered, &emb))
		out = append(out, fmt.Sprintf("%s %s %s %s %s %v %v %v %s", x1, y1, x2, y2, score, manual, deferred, clustered, emb))
	}
	sort.Strings(out)
	return out
}

// row dumps every photos column of /a.jpg as one comparable string.
func (e *env) row(t *testing.T) string {
	t.Helper()
	var seq int64
	var deleted bool
	var model, errText *string
	var analysedAt *time.Time
	var capAt, capOff, lid, mseq *int64
	var cc, country, ac, a1, loc *string
	require.NoError(t, e.pool.QueryRow(context.Background(), `
		SELECT seq, deleted, model, error, analysed_at, captured_at, captured_at_offset,
		       country_code, country, admin1_code, admin1, locality_id, locality, meta_seq
		FROM photos WHERE provider_id = 'p' AND path = '/a.jpg'`).Scan(
		&seq, &deleted, &model, &errText, &analysedAt, &capAt, &capOff, &cc, &country, &ac, &a1, &lid, &loc, &mseq))
	return strings.Join([]string{
		fmt.Sprintf("%d", seq), fmt.Sprintf("%v", deleted), derefPtr(model), derefPtr(errText), derefPtr(analysedAt),
		derefPtr(capAt), derefPtr(capOff), derefPtr(cc), derefPtr(country), derefPtr(ac), derefPtr(a1), derefPtr(lid), derefPtr(loc), derefPtr(mseq),
	}, " ")
}

func derefPtr[T any](p *T) string {
	if p == nil {
		return "NULL"
	}
	return fmt.Sprintf("%v", *p)
}

// (a) an upserted event with meta stores the metadata columns with meta_seq = seq
func TestUpsertedWithMetaStoresMetadataColumns(t *testing.T) {
	e := start(t)
	offset := 7200
	e.publishEvent(t, events.GalleryPhotoChangedEvent{ProviderID: "p", Path: "/a.jpg", Change: events.GalleryPhotoUpserted, Seq: 5,
		Meta: testMeta(1719835200, &offset, lisbonPlace())})
	e.publishEvent(t, events.GalleryPhotoChangedEvent{ProviderID: "p", Path: "/b.jpg", Change: events.GalleryPhotoUpserted, Seq: 6})
	e.waitAcked(t)

	m := e.photoMeta(t, "/a.jpg")
	require.NotNil(t, m.capturedAt)
	assert.EqualValues(t, 1719835200, *m.capturedAt)
	require.NotNil(t, m.capturedAtOffset)
	assert.Equal(t, 7200, *m.capturedAtOffset)
	require.NotNil(t, m.countryCode)
	assert.Equal(t, "PT", *m.countryCode)
	require.NotNil(t, m.country)
	assert.Equal(t, "Portugal", *m.country)
	require.NotNil(t, m.admin1Code)
	assert.Equal(t, "14", *m.admin1Code)
	require.NotNil(t, m.admin1)
	assert.Equal(t, "Lisbon", *m.admin1)
	require.NotNil(t, m.localityId)
	assert.EqualValues(t, 2267057, *m.localityId)
	require.NotNil(t, m.locality)
	assert.Equal(t, "Lisbon", *m.locality)
	require.NotNil(t, m.metaSeq)
	assert.EqualValues(t, 5, *m.metaSeq)

	// an upserted without meta stores no metadata at all
	assert.Equal(t, photoMeta{}, e.photoMeta(t, "/b.jpg"))
}

// (b) a metadata event updates only the metadata columns; analysis, embeddings
// and faces (including a manual face) are untouched, and no ML call is made
func TestMetadataEventUpdatesOnlyMetadata(t *testing.T) {
	e := start(t)
	offset := 3600
	e.publishEvent(t, events.GalleryPhotoChangedEvent{ProviderID: "p", Path: "/a.jpg", Change: events.GalleryPhotoUpserted, Seq: 5,
		Meta: testMeta(1719835200, &offset, lisbonPlace())})
	e.waitAcked(t)
	require.EqualValues(t, 1, e.ml.calls.Load())

	// a manually assigned face must survive untouched
	_, err := e.pool.Exec(context.Background(), `
		INSERT INTO faces (provider_id, path, box_x1, box_y1, box_x2, box_y2, score, manual, embedding)
		VALUES ('p', '/a.jpg', 0, 0, 1, 1, 1, true, ('[1,' || repeat('0,', 510) || '0]')::vector)`)
	require.NoError(t, err)

	var seqBefore int64
	var modelBefore string
	var analysedAtBefore time.Time
	var embeddingBefore string
	require.NoError(t, e.pool.QueryRow(context.Background(),
		`SELECT seq, model, analysed_at FROM photos WHERE provider_id = 'p' AND path = '/a.jpg'`).Scan(&seqBefore, &modelBefore, &analysedAtBefore))
	require.NoError(t, e.pool.QueryRow(context.Background(),
		`SELECT embedding::text FROM photo_embeddings WHERE provider_id = 'p' AND path = '/a.jpg'`).Scan(&embeddingBefore))
	facesBefore := e.faces(t)
	require.Len(t, facesBefore, 2, "the ML face plus the manual face")
	mlCalls, thumbsCalls := e.ml.calls.Load(), e.thumbs.calls.Load()

	newOffset := -18000
	e.publishEvent(t, events.GalleryPhotoChangedEvent{ProviderID: "p", Path: "/a.jpg", Change: events.GalleryPhotoMetadata, Seq: 6,
		Meta: testMeta(1751328000, &newOffset, nil)})
	e.waitAcked(t)

	// the metadata columns now carry the new values; a nil place clears the old ones
	m := e.photoMeta(t, "/a.jpg")
	require.NotNil(t, m.capturedAt)
	assert.EqualValues(t, 1751328000, *m.capturedAt)
	require.NotNil(t, m.capturedAtOffset)
	assert.Equal(t, -18000, *m.capturedAtOffset)
	assert.Nil(t, m.countryCode)
	assert.Nil(t, m.country)
	assert.Nil(t, m.admin1Code)
	assert.Nil(t, m.admin1)
	assert.Nil(t, m.localityId)
	assert.Nil(t, m.locality)
	require.NotNil(t, m.metaSeq)
	assert.EqualValues(t, 6, *m.metaSeq)

	// seq, model, analysed_at, embeddings and faces are unchanged
	var seqAfter int64
	var modelAfter string
	var analysedAtAfter time.Time
	var embeddingAfter string
	require.NoError(t, e.pool.QueryRow(context.Background(),
		`SELECT seq, model, analysed_at FROM photos WHERE provider_id = 'p' AND path = '/a.jpg'`).Scan(&seqAfter, &modelAfter, &analysedAtAfter))
	require.NoError(t, e.pool.QueryRow(context.Background(),
		`SELECT embedding::text FROM photo_embeddings WHERE provider_id = 'p' AND path = '/a.jpg'`).Scan(&embeddingAfter))
	assert.Equal(t, seqBefore, seqAfter)
	assert.Equal(t, modelBefore, modelAfter)
	assert.Equal(t, analysedAtBefore, analysedAtAfter)
	assert.Equal(t, embeddingBefore, embeddingAfter)
	assert.Equal(t, facesBefore, e.faces(t))
	assert.Equal(t, mlCalls, e.ml.calls.Load(), "a metadata event must not call the ML server")
	assert.Equal(t, thumbsCalls, e.thumbs.calls.Load(), "a metadata event must not fetch a thumbnail")
}

// (c) metadata at seq N+1, then a late upserted at seq N: the N+1 metadata
// stays and N's analysis remains stored
func TestLateUpsertedKeepsNewerMetadata(t *testing.T) {
	e := start(t)
	e.publish(t, events.GalleryPhotoUpserted, 5) // analysed at seq 5, no metadata yet
	e.waitAcked(t)

	offset := 3600
	e.publishEvent(t, events.GalleryPhotoChangedEvent{ProviderID: "p", Path: "/a.jpg", Change: events.GalleryPhotoMetadata, Seq: 6,
		Meta: testMeta(1719835200, &offset, lisbonPlace())})
	e.waitAcked(t)

	// the seq-5 upserted is redelivered late, carrying the metadata it had then
	e.publishEvent(t, events.GalleryPhotoChangedEvent{ProviderID: "p", Path: "/a.jpg", Change: events.GalleryPhotoUpserted, Seq: 5,
		Meta: testMeta(1600000000, nil, nil)})
	e.waitAcked(t)

	// the late upserted is stale: no analysis and no thumbnail, and the newer metadata stays
	assert.EqualValues(t, 1, e.ml.calls.Load())
	assert.EqualValues(t, 1, e.thumbs.calls.Load())
	m := e.photoMeta(t, "/a.jpg")
	require.NotNil(t, m.capturedAt)
	assert.EqualValues(t, 1719835200, *m.capturedAt)
	require.NotNil(t, m.capturedAtOffset)
	assert.Equal(t, 3600, *m.capturedAtOffset)
	require.NotNil(t, m.countryCode)
	assert.Equal(t, "PT", *m.countryCode)
	require.NotNil(t, m.metaSeq)
	assert.EqualValues(t, 6, *m.metaSeq)

	// seq 5's analysis is still stored
	seq, deleted, errText := e.photo(t)
	assert.EqualValues(t, 5, seq)
	assert.False(t, deleted)
	assert.Nil(t, errText)
	assert.Equal(t, 1, e.count(t, "photo_embeddings"))
	assert.Equal(t, 1, e.count(t, "faces"))
}

// (d) metadata for an unknown photo is acked and inserts nothing
func TestMetadataForUnknownPhotoIsAckedAndInsertsNothing(t *testing.T) {
	e := start(t)
	offset := 3600
	e.publishEvent(t, events.GalleryPhotoChangedEvent{ProviderID: "p", Path: "/ghost.jpg", Change: events.GalleryPhotoMetadata, Seq: 3,
		Meta: testMeta(1719835200, &offset, lisbonPlace())})
	e.waitAcked(t)

	assert.Equal(t, 0, e.count(t, "photos"))
	assert.Equal(t, 0, e.count(t, "faces"))
	assert.EqualValues(t, 0, e.ml.calls.Load())
	assert.EqualValues(t, 0, e.thumbs.calls.Load())
}

// (e) replaying the same metadata event twice gives the same row
func TestMetadataReplayIsIdempotent(t *testing.T) {
	e := start(t)
	e.publish(t, events.GalleryPhotoUpserted, 5)
	e.waitAcked(t)

	offset := 3600
	ev := events.GalleryPhotoChangedEvent{ProviderID: "p", Path: "/a.jpg", Change: events.GalleryPhotoMetadata, Seq: 7,
		Meta: testMeta(1719835200, &offset, lisbonPlace())}
	e.publishEvent(t, ev)
	e.waitAcked(t)
	afterFirst := e.row(t)
	require.Contains(t, afterFirst, "Lisbon", "metadata was stored")

	e.publishEvent(t, ev) // replay
	e.waitAcked(t)
	assert.Equal(t, afterFirst, e.row(t))
}
