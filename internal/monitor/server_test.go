package monitor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AobaIwaki123/taite-board/internal/candidate"
	"github.com/AobaIwaki123/taite-board/internal/gcs"
	"github.com/AobaIwaki123/taite-board/internal/parser"
	"github.com/AobaIwaki123/taite-board/internal/raw"
	"github.com/AobaIwaki123/taite-board/internal/schedule"
)

type mockFetcher struct {
	post *raw.Post
	err  error
}

func (m *mockFetcher) FetchPost(ctx context.Context, postURL string) (*raw.Post, error) {
	if m.err != nil {
		return nil, m.err
	}
	return m.post, nil
}

type mockResolver struct {
	cand      candidate.EventCandidate
	evidences []candidate.Evidence
	needsAI   bool
}

func (m *mockResolver) Resolve(text string, images []string) (candidate.EventCandidate, []candidate.Evidence, bool) {
	return m.cand, m.evidences, m.needsAI
}

func TestServer_Healthz(t *testing.T) {
	collector := NewCollector("test-v1")
	handler := NewHandler(collector)

	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d", rec.Code)
	}
	if rec.Body.String() != "ok\n" {
		t.Fatalf("expected 'ok\n', got %q", rec.Body.String())
	}
}

func TestServer_Intake_Success(t *testing.T) {
	collector := NewCollector("test-v1")
	fetcher := &mockFetcher{
		post: &raw.Post{
			Source:   "x",
			SourceID: "99887766",
			URL:      "https://x.com/Ribbon_Clock/status/99887766",
			Author:   "Ribbon Clock",
			Text:     "11/07 渋谷RING LIVE 18:30-19:00",
			Images:   []string{"https://pbs.twimg.com/media/test.jpg"},
		},
	}
	resolver := &mockResolver{
		cand: candidate.EventCandidate{
			Date:             "2026-11-07",
			VenueRaw:         "渋谷RING",
			VenueCanonicalID: "venue:shibuya-ring",
			GroupCanonicalID: "group:ribbon-clock",
			LiveStartRaw:     "18:30",
			LiveEndRaw:       "19:00",
		},
		needsAI: false,
	}

	handler := NewHandlerWithDependencies(collector, fetcher, resolver)

	body, _ := json.Marshal(map[string]string{
		"url": "https://x.com/Ribbon_Clock/status/99887766",
	})
	req := httptest.NewRequest(http.MethodPost, "/api/intake", bytes.NewReader(body))
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var res candidate.IntakeResult
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}

	if res.SourceID != "99887766" {
		t.Errorf("expected source_id 99887766, got %s", res.SourceID)
	}
	if res.NeedsAI != false {
		t.Errorf("expected needs_ai=false, got true")
	}
	if res.Candidate.VenueCanonicalID != "venue:shibuya-ring" {
		t.Errorf("expected venue:shibuya-ring, got %s", res.Candidate.VenueCanonicalID)
	}
	if len(res.RawFingerprint) != 64 {
		t.Errorf("expected 64-char fingerprint, got %s", res.RawFingerprint)
	}

	// Verify intake was recorded in collector
	recent := collector.RecentIntakes()
	if len(recent) != 1 {
		t.Fatalf("expected 1 recent intake in collector, got %d", len(recent))
	}
	if recent[0].SourceID != "99887766" {
		t.Errorf("expected recorded source_id 99887766, got %s", recent[0].SourceID)
	}
}

func TestServer_Intake_FetchError(t *testing.T) {
	collector := NewCollector("test-v1")
	fetcher := &mockFetcher{
		err: errors.New("oembed returned 404"),
	}
	resolver := &mockResolver{}

	handler := NewHandlerWithDependencies(collector, fetcher, resolver)

	body, _ := json.Marshal(map[string]string{
		"url": "https://x.com/invalid/status/123",
	})
	req := httptest.NewRequest(http.MethodPost, "/api/intake", bytes.NewReader(body))
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected status 422, got %d", rec.Code)
	}
}

func TestServer_AIParse_Mock(t *testing.T) {
	collector := NewCollector("test-v1")
	// Pre-populate an intake item waiting for AI
	collector.AddIntake(candidate.IntakeResult{
		Source:   "x",
		SourceID: "12345",
		Text:     "タイテ画像です",
		NeedsAI:  true,
		Status:   candidate.StatusNeedsReview,
	})

	handler := NewHandler(collector)

	body, _ := json.Marshal(map[string]any{
		"source_id": "12345",
		"text":      "タイテ画像です",
		"images":    []string{"https://pbs.twimg.com/media/test.jpg"},
	})
	req := httptest.NewRequest(http.MethodPost, "/api/intake/ai-parse", bytes.NewReader(body))
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var res parser.ParseResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatalf("failed to parse response: %v", err)
	}

	if res.Candidate.LiveStartRaw != "18:30" {
		t.Errorf("expected 18:30, got %s", res.Candidate.LiveStartRaw)
	}
	if res.Status != candidate.StatusCompleted {
		t.Errorf("expected completed, got %s", res.Status)
	}

	// Verify intake in collector was updated with AI extracted parameters
	recent := collector.RecentIntakes()
	if len(recent) != 1 {
		t.Fatalf("expected 1 recent intake, got %d", len(recent))
	}
	if recent[0].Candidate.LiveStartRaw != "18:30" {
		t.Errorf("expected updated live start 18:30 in collector, got %s", recent[0].Candidate.LiveStartRaw)
	}
	if recent[0].NeedsAI != false {
		t.Errorf("expected needs_ai=false after AI parse")
	}
	if recent[0].Status != candidate.StatusCompleted {
		t.Errorf("expected status=completed after AI parse, got %s", recent[0].Status)
	}

	// Verify pipeline AI dispatched count
	snap := collector.Snapshot()
	if snap.Pipeline.AIDispatched != 1 {
		t.Errorf("expected AIDispatched=1 in snapshot pipeline, got %d", snap.Pipeline.AIDispatched)
	}
}

func TestServer_Intake_Promote(t *testing.T) {
	collector := NewCollector("test-v1")
	handler := NewHandler(collector)

	// Create temp schedule file
	tmpDir := t.TempDir()
	origWd, _ := os.Getwd()
	_ = os.Chdir(tmpDir)
	defer func() { _ = os.Chdir(origWd) }()

	_ = os.MkdirAll("data/generated", 0755)
	_ = os.WriteFile("data/generated/schedule.json", []byte(`{"target_group":{"name":"test"},"sessions":[]}`), 0644)

	body, _ := json.Marshal(map[string]any{
		"group":         "ribonclock",
		"source_id":     "11223344",
		"source_url":    "https://x.com/test/status/11223344",
		"title":         "Girls Face in RING",
		"date":          "2026-11-21",
		"venue":         "渋谷RING",
		"live_start":    "20:20",
		"live_end":      "20:40",
		"benefit_start": "21:10",
		"benefit_end":   "22:10",
	})
	req := httptest.NewRequest(http.MethodPost, "/api/intake/promote", bytes.NewReader(body))
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var res map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}
	if res["status"] != "success" {
		t.Errorf("expected status=success, got %v", res["status"])
	}
	if res["action"] != "created" {
		t.Errorf("expected created, got %v", res["action"])
	}
	if res["domain"] != "ribonclock.iorin.net" {
		t.Errorf("expected domain=ribonclock.iorin.net, got %v", res["domain"])
	}

	post := func(data map[string]any) *httptest.ResponseRecorder {
		t.Helper()
		b, err := json.Marshal(data)
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRecorder()
		handler.ServeHTTP(r, httptest.NewRequest(http.MethodPost, "/api/intake/promote", bytes.NewReader(b)))
		return r
	}
	merged := post(map[string]any{"date": "2026-11-21", "photo_rule": "撮影可能"})
	var mergedResponse map[string]any
	if err := json.Unmarshal(merged.Body.Bytes(), &mergedResponse); err != nil {
		t.Fatal(err)
	}
	if merged.Code != http.StatusOK || mergedResponse["action"] != "merged" || mergedResponse["session_id"] != res["session_id"] {
		t.Fatalf("unexpected merge: %d %s", merged.Code, merged.Body.String())
	}
	second := post(map[string]any{"date": "2026-11-21", "title": "別公演", "venue": "渋谷RING", "live_start": "23:00"})
	if second.Code != http.StatusOK {
		t.Fatalf("second event: %d %s", second.Code, second.Body.String())
	}
	conflict := post(map[string]any{"date": "2026-11-21", "photo_rule": "撮影可能"})
	if conflict.Code != http.StatusConflict {
		t.Fatalf("expected 409: %d %s", conflict.Code, conflict.Body.String())
	}
	patchBody, _ := json.Marshal(map[string]any{"date": "2026-11-21", "photo_rule": "撮影可能"})
	patchResponse := httptest.NewRecorder()
	handler.ServeHTTP(patchResponse, httptest.NewRequest(http.MethodPost, "/api/intake/patch", bytes.NewReader(patchBody)))
	if patchResponse.Code != http.StatusConflict {
		t.Fatalf("patch should require a target: %d %s", patchResponse.Code, patchResponse.Body.String())
	}
	targeted := post(map[string]any{"date": "2026-11-21", "target_session_id": res["session_id"], "photo_rule": "撮影可能"})
	if targeted.Code != http.StatusOK {
		t.Fatalf("targeted merge: %d %s", targeted.Code, targeted.Body.String())
	}
}

func TestServer_Intake_Patch(t *testing.T) {
	collector := NewCollector("test-v1")
	handler := NewHandler(collector)

	// Create temp schedule file
	tmpDir := t.TempDir()
	origWd, _ := os.Getwd()
	_ = os.Chdir(tmpDir)
	defer func() { _ = os.Chdir(origWd) }()

	_ = os.MkdirAll("data/generated", 0755)
	initialSchedule := `{
		"target_group": {"name": "test"},
		"current_next_id": "session-test-01",
		"sessions": [
			{
				"id": "session-test-01",
				"date": "2026-11-21",
				"title": "Girls Face in RING",
				"venue": {"name": "渋谷RING"},
				"live": {"start_time": "20:20"},
				"benefit": {"start_time": "21:10"},
				"ticket": {"platform": "", "prices": []}
			}
		]
	}`
	_ = os.WriteFile("data/generated/schedule.json", []byte(initialSchedule), 0644)

	body, _ := json.Marshal(map[string]any{
		"group":           "ribonclock",
		"date":            "2026-11-21",
		"source_url":      "https://x.com/Ribbon_Clock/status/999888",
		"admission_bonus": "指名入場特典：宿題チェキ券",
		"photo_song":      "未来へのファンファーレ",
		"photo_device":    "video_ok",
	})
	req := httptest.NewRequest(http.MethodPost, "/api/intake/patch", bytes.NewReader(body))
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var res map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}
	if res["status"] != "success" {
		t.Errorf("expected status=success, got %v", res["status"])
	}
	if res["session_id"] != "session-test-01" {
		t.Errorf("expected session_id=session-test-01, got %v", res["session_id"])
	}

	// Verify updated schedule contents
	updatedBytes, err := os.ReadFile("data/generated/schedule.json")
	if err != nil {
		t.Fatalf("failed to read updated schedule: %v", err)
	}
	var doc struct {
		Sessions []struct {
			ID             string `json:"id"`
			AdmissionBonus string `json:"admission_bonus"`
			Photo          struct {
				AllowedSongs []string `json:"allowed_songs"`
				Device       string   `json:"device"`
			} `json:"photo"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal(updatedBytes, &doc); err != nil {
		t.Fatalf("failed to parse updated json: %v", err)
	}
	if len(doc.Sessions) != 1 {
		t.Fatalf("expected 1 session, got %d", len(doc.Sessions))
	}
	sess := doc.Sessions[0]
	if sess.AdmissionBonus != "指名入場特典：宿題チェキ券" {
		t.Errorf("expected admission bonus '指名入場特典：宿題チェキ券', got %q", sess.AdmissionBonus)
	}
	if len(sess.Photo.AllowedSongs) == 0 || sess.Photo.AllowedSongs[0] != "未来へのファンファーレ" {
		t.Errorf("expected allowed song '未来へのファンファーレ', got %v", sess.Photo.AllowedSongs)
	}
	if sess.Photo.Device != "video_ok" {
		t.Errorf("expected photo device 'video_ok', got %q", sess.Photo.Device)
	}
}

type memoryObjectStore struct {
	mu      sync.Mutex
	objects map[string][]byte
	gens    map[string]int
}

func newMemoryObjectStore() *memoryObjectStore {
	return &memoryObjectStore{
		objects: make(map[string][]byte),
		gens:    make(map[string]int),
	}
}

func (m *memoryObjectStore) key(bucket, object string) string {
	return bucket + "/" + object
}

func (m *memoryObjectStore) GetObject(_ context.Context, bucket, object string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	b, ok := m.objects[m.key(bucket, object)]
	if !ok {
		return nil, gcs.ErrObjectNotFound
	}
	cp := make([]byte, len(b))
	copy(cp, b)
	return cp, nil
}

func (m *memoryObjectStore) PutObject(_ context.Context, bucket, object, _, _ string, data []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := m.key(bucket, object)
	cp := make([]byte, len(data))
	copy(cp, data)
	m.objects[k] = cp
	m.gens[k]++
	return nil
}

func (m *memoryObjectStore) GetObjectVersion(_ context.Context, bucket, object string) ([]byte, string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := m.key(bucket, object)
	b, ok := m.objects[k]
	if !ok {
		return nil, "", gcs.ErrObjectNotFound
	}
	gen := m.gens[k]
	if gen == 0 {
		gen = 1
	}
	cp := make([]byte, len(b))
	copy(cp, b)
	return cp, strconv.Itoa(gen), nil
}

func (m *memoryObjectStore) PutObjectIfGeneration(_ context.Context, bucket, object, _, _ string, data []byte, generation string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := m.key(bucket, object)
	_, exists := m.objects[k]
	curGen := m.gens[k]
	if exists && curGen == 0 {
		curGen = 1
	}
	if !exists && generation != "0" {
		return gcs.ErrGenerationMismatch
	}
	if exists && strconv.Itoa(curGen) != generation {
		return gcs.ErrGenerationMismatch
	}
	cp := make([]byte, len(data))
	copy(cp, data)
	m.objects[k] = cp
	m.gens[k] = curGen + 1
	return nil
}

func (m *memoryObjectStore) ListObjects(_ context.Context, bucket, prefix string) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	fullPrefix := bucket + "/" + prefix
	for k := range m.objects {
		if strings.HasPrefix(k, fullPrefix) {
			out = append(out, strings.TrimPrefix(k, bucket+"/"))
		}
	}
	return out, nil
}

func TestServer_GCS_PromotePatchAndSessions(t *testing.T) {
	store := newMemoryObjectStore()
	initial := `{
		"schema_version": 1,
		"generated_at": "2026-11-20T00:00:00Z",
		"timezone": "Asia/Tokyo",
		"target_group": {"name": "リボンクロック"},
		"sessions": []
	}`
	_ = store.PutObject(context.Background(), "taite-board-data", "data/groups/ribonclock/schedule.json", "", "", []byte(initial))

	collector := NewCollector("test-v1")
	collector.SetCloudStorage(store, "taite-board-data", "taite-board-state")
	handler := NewHandlerWithConfig(collector, &mockFetcher{}, &mockResolver{}, HandlerConfig{
		Store:       store,
		DataBucket:  "taite-board-data",
		StateBucket: "taite-board-state",
	})

	// 1. Promote new session -> writes to GCS primary + mirrors
	promoteBody, _ := json.Marshal(map[string]any{
		"group":         "ribonclock",
		"source_id":     "990011",
		"source_url":    "https://x.com/Ribbon_Clock/status/990011",
		"title":         "クラウドテスト公演",
		"date":          "2026-11-25",
		"venue":         "渋谷RING",
		"live_start":    "19:00",
		"live_end":      "19:20",
		"benefit_start": "19:30",
		"benefit_end":   "20:30",
		"booth":         "並行A",
	})
	req := httptest.NewRequest(http.MethodPost, "/api/intake/promote", bytes.NewReader(promoteBody))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("promote failed (%d): %s", rec.Code, rec.Body.String())
	}

	var promoteRes map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &promoteRes)
	if promoteRes["storage"] != "gcs" {
		t.Errorf("expected storage=gcs, got %v", promoteRes["storage"])
	}
	sessionID, _ := promoteRes["session_id"].(string)
	if sessionID != "20261125-1" {
		t.Errorf("expected session_id=20261125-1, got %s", sessionID)
	}

	// Verify canonical schedule object was updated and legacy root mirrors were not written
	b, err := store.GetObject(context.Background(), "taite-board-data", "data/groups/ribonclock/schedule.json")
	if err != nil {
		t.Fatalf("expected canonical schedule in GCS: %v", err)
	}
	if !strings.Contains(string(b), "クラウドテスト公演") {
		t.Errorf("canonical schedule missing promoted session")
	}
	for _, legacyObj := range []string{"schedule.json", "mock_schedule.json"} {
		if _, err := store.GetObject(context.Background(), "taite-board-data", legacyObj); err == nil {
			t.Errorf("expected legacy mirror %s not to be written", legacyObj)
		}
	}

	// Verify pipeline_state.json was persisted to state bucket
	stateBytes, err := store.GetObject(context.Background(), "taite-board-state", "pipeline_state.json")
	if err != nil {
		t.Fatalf("expected pipeline_state.json in state bucket: %v", err)
	}
	if !strings.Contains(string(stateBytes), `"promoted_sessions": 1`) {
		t.Errorf("expected promoted_sessions=1 in state bucket, got %s", string(stateBytes))
	}

	// 2. List sessions via /api/sessions
	req = httptest.NewRequest(http.MethodGet, "/api/sessions?group=ribonclock", nil)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("sessions list failed (%d): %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "20261125-1") {
		t.Errorf("expected session 20261125-1 in /api/sessions output: %s", rec.Body.String())
	}

	// 3. Patch session in GCS
	patchBody, _ := json.Marshal(map[string]any{
		"group":               "ribonclock",
		"session_id":          "20261125-1",
		"admission_bonus":     "サイン入りチェキ券",
		"photo_song":          "75秒の沈黙",
		"source_url":          "https://x.com/Ribbon_Clock/status/990022",
		"update_official_url": true,
	})
	req = httptest.NewRequest(http.MethodPost, "/api/intake/patch", bytes.NewReader(patchBody))
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("patch failed (%d): %s", rec.Code, rec.Body.String())
	}

	updatedBytes, _ := store.GetObject(context.Background(), "taite-board-data", "data/groups/ribonclock/schedule.json")
	if !strings.Contains(string(updatedBytes), "サイン入りチェキ券") || !strings.Contains(string(updatedBytes), "75秒の沈黙") {
		t.Errorf("expected patched bonus and photo song in GCS data/groups/ribonclock/schedule.json, got %s", string(updatedBytes))
	}

	// 4. Invalid schedule (end_time <= start_time) should return 422 and not overwrite GCS
	badPromoteBody, _ := json.Marshal(map[string]any{
		"group":      "ribonclock",
		"title":      "不正時刻テスト",
		"date":       "2026-11-26",
		"venue":      "渋谷RING",
		"live_start": "20:00",
		"live_end":   "19:30",
	})
	req = httptest.NewRequest(http.MethodPost, "/api/intake/promote", bytes.NewReader(badPromoteBody))
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("expected 422 for invalid live times, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestServer_UISplit_And_DiscordNotification(t *testing.T) {
	store := newMemoryObjectStore()
	initial := `{
		"schema_version": 1,
		"generated_at": "2026-11-20T00:00:00Z",
		"timezone": "Asia/Tokyo",
		"target_group": {"name": "リボンクロック"},
		"sessions": []
	}`
	_ = store.PutObject(context.Background(), "taite-board-data", "data/groups/ribonclock/schedule.json", "", "", []byte(initial))

	var mu sync.Mutex
	var webhookPayloads []string
	webhookSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		webhookPayloads = append(webhookPayloads, string(b))
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))
	defer webhookSrv.Close()

	collector := NewCollector("test-v1")
	collector.SetCloudStorage(store, "taite-board-data", "taite-board-state")
	handler := NewHandlerWithConfig(collector, &mockFetcher{}, &mockResolver{}, HandlerConfig{
		Store:            store,
		DataBucket:       "taite-board-data",
		StateBucket:      "taite-board-state",
		WebhookURL:       webhookSrv.URL,
		NotifyHTTPClient: webhookSrv.Client(),
		NotifySync:       true,
	})

	// 1. Legacy HTML routes (/, /register, /admin) are removed from monitor handler; /healthz remains active
	healthRec := httptest.NewRecorder()
	handler.ServeHTTP(healthRec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if healthRec.Code != http.StatusOK {
		t.Errorf("expected 200 on /healthz, got code=%d", healthRec.Code)
	}
	for _, path := range []string{"/", "/register", "/admin"} {
		legacyRec := httptest.NewRecorder()
		handler.ServeHTTP(legacyRec, httptest.NewRequest(http.MethodGet, path, nil))
		if legacyRec.Code != http.StatusNotFound {
			t.Errorf("expected 404 on removed legacy HTML route %s, got code=%d", path, legacyRec.Code)
		}
	}

	// 2. Promote with ticket_url triggers Discord webhook and records activity
	promoteBody, _ := json.Marshal(map[string]any{
		"group":         "ribonclock",
		"source_id":     "990088",
		"source_url":    "https://x.com/Ribbon_Clock/status/990088",
		"title":         "通知テスト公演",
		"date":          "2026-11-28",
		"venue":         "Spotify O-EAST",
		"live_start":    "18:00",
		"live_end":      "18:25",
		"benefit_start": "18:45",
		"benefit_end":   "19:45",
		"ticket_url":    "https://t.livepocket.jp/e/test990088",
	})
	promRec := httptest.NewRecorder()
	handler.ServeHTTP(promRec, httptest.NewRequest(http.MethodPost, "/api/intake/promote", bytes.NewReader(promoteBody)))
	if promRec.Code != http.StatusOK {
		t.Fatalf("promote failed (%d): %s", promRec.Code, promRec.Body.String())
	}

	schedBytes, _ := store.GetObject(context.Background(), "taite-board-data", "data/groups/ribonclock/schedule.json")
	if !strings.Contains(string(schedBytes), "https://t.livepocket.jp/e/test990088") {
		t.Errorf("expected ticket_url persisted in data/groups/ribonclock/schedule.json, got %s", string(schedBytes))
	}

	// 3. Patch triggers Discord webhook and records patch activity
	patchBody, _ := json.Marshal(map[string]any{
		"group":           "ribonclock",
		"session_id":      "20261128-1",
		"admission_bonus": "ランダムチェキ",
		"source_url":      "https://x.com/Ribbon_Clock/status/990089",
	})
	patchRec := httptest.NewRecorder()
	handler.ServeHTTP(patchRec, httptest.NewRequest(http.MethodPost, "/api/intake/patch", bytes.NewReader(patchBody)))
	if patchRec.Code != http.StatusOK {
		t.Fatalf("patch failed (%d): %s", patchRec.Code, patchRec.Body.String())
	}

	// 4. Stats snapshot returns both recent_activities and discord_notify_enabled=true
	statsRec := httptest.NewRecorder()
	handler.ServeHTTP(statsRec, httptest.NewRequest(http.MethodGet, "/api/stats", nil))
	if statsRec.Code != http.StatusOK {
		t.Fatalf("stats failed (%d)", statsRec.Code)
	}
	var snap StatsSnapshot
	if err := json.Unmarshal(statsRec.Body.Bytes(), &snap); err != nil {
		t.Fatalf("decode stats: %v", err)
	}
	if !snap.DiscordNotifyEnabled {
		t.Errorf("expected discord_notify_enabled=true")
	}
	if len(snap.RecentActivities) != 2 {
		t.Fatalf("expected 2 recent activities, got %d", len(snap.RecentActivities))
	}
	if snap.RecentActivities[0].Action != "patch" || snap.RecentActivities[0].NotificationStatus != "sent" {
		t.Errorf("expected latest activity=patch/sent, got %+v", snap.RecentActivities[0])
	}
	if snap.RecentActivities[1].Action != "promote" || snap.RecentActivities[1].NotificationStatus != "sent" {
		t.Errorf("expected older activity=promote/sent, got %+v", snap.RecentActivities[1])
	}

	// 5. Verify activities.json was persisted to state bucket
	actBytes, err := store.GetObject(context.Background(), "taite-board-state", "activities.json")
	if err != nil || !strings.Contains(string(actBytes), "通知テスト公演") {
		t.Errorf("expected activities.json in state bucket, err=%v", err)
	}

	// 6. Test notification endpoint (configured -> 200, unconfigured -> 400)
	testRec := httptest.NewRecorder()
	handler.ServeHTTP(testRec, httptest.NewRequest(http.MethodPost, "/api/notify/test", nil))
	if testRec.Code != http.StatusOK {
		t.Errorf("expected 200 on /api/notify/test, got %d: %s", testRec.Code, testRec.Body.String())
	}

	mu.Lock()
	payloadCount := len(webhookPayloads)
	var firstPayload, secondPayload string
	if payloadCount >= 2 {
		firstPayload = webhookPayloads[0]
		secondPayload = webhookPayloads[1]
	}
	mu.Unlock()
	if payloadCount != 3 {
		t.Fatalf("expected 3 webhook calls (promote, patch, test), got %d", payloadCount)
	}
	if !strings.Contains(firstPayload, "新規ライブ登録") || !strings.Contains(firstPayload, "通知テスト公演") {
		t.Errorf("unexpected promote webhook payload: %s", firstPayload)
	}
	if !strings.Contains(secondPayload, "ライブ情報更新") || !strings.Contains(secondPayload, "ランダムチェキ") {
		t.Errorf("unexpected patch webhook payload: %s", secondPayload)
	}

	unconfHandler := NewHandlerWithDependencies(NewCollector("test-v1"), &mockFetcher{}, &mockResolver{})
	unconfRec := httptest.NewRecorder()
	unconfHandler.ServeHTTP(unconfRec, httptest.NewRequest(http.MethodPost, "/api/notify/test", nil))
	if unconfRec.Code != http.StatusBadRequest {
		t.Errorf("expected 400 when DISCORD_WEBHOOK_URL is unset, got %d", unconfRec.Code)
	}
}

func TestDomainRoutingFetcher_And_TimeTreePromote(t *testing.T) {
	router := &DomainRoutingFetcher{
		X: &mockFetcher{
			post: &raw.Post{Source: "x", SourceID: "111", URL: "https://x.com/Ribbon_Clock/status/111", Author: "X Author", Text: "11/28 渋谷RING LIVE 18:00-18:20"},
		},
		TimeTree: &mockFetcher{
			post: &raw.Post{Source: "timetree", SourceID: "3093691568935820727", URL: "https://timetreeapp.com/public_calendars/ribbon_clock/events/3093691568935820727", Author: "リボンクロック 公式LIVE予定", Text: "11/28(土) 会場: LUMINE 0 出演: 10:45〜11:00"},
		},
	}

	xPost, err := router.FetchPost(context.Background(), "https://x.com/Ribbon_Clock/status/111")
	if err != nil || xPost.Source != "x" {
		t.Fatalf("expected x source, got post=%+v err=%v", xPost, err)
	}

	ttPost, err := router.FetchPost(context.Background(), "https://timetreeapp.com/public_calendars/ribbon_clock/events/3093691568935820727")
	if err != nil || ttPost.Source != "timetree" {
		t.Fatalf("expected timetree source, got post=%+v err=%v", ttPost, err)
	}

	ttShortPost, err := router.FetchPost(context.Background(), "https://timetr.ee/p/ribbon_clock/3093691568935820727")
	if err != nil || ttShortPost.Source != "timetree" {
		t.Fatalf("expected timetree source for timetr.ee, got post=%+v err=%v", ttShortPost, err)
	}

	if _, err := router.FetchPost(context.Background(), "https://example.com/live/123"); err == nil {
		t.Errorf("expected unsupported domain error for example.com")
	}

	// Verify promoting a TimeTree event passes schedule schema validation (source_tweet_url stays empty, source_refs records timetree_event)
	store := newMemoryObjectStore()
	_ = store.PutObject(context.Background(), "taite-board-data", "data/groups/ribonclock/schedule.json", "", "", []byte(`{
		"schema_version": 1, "generated_at": "2026-11-20T00:00:00Z", "timezone": "Asia/Tokyo",
		"target_group": {"name": "リボンクロック"}, "sessions": []
	}`))

	handler := NewHandlerWithConfig(NewCollector("test-v1"), router, &mockResolver{}, HandlerConfig{
		Store:       store,
		DataBucket:  "taite-board-data",
		StateBucket: "taite-board-state",
	})

	promBody, _ := json.Marshal(map[string]any{
		"group":      "ribonclock",
		"source_id":  "3093691568935820727",
		"source_url": "https://timetreeapp.com/public_calendars/ribbon_clock/events/3093691568935820727",
		"title":      "アイコレ",
		"date":       "2026-11-28",
		"venue":      "LUMINE 0",
		"live_start": "10:45",
		"live_end":   "11:00",
	})
	promRec := httptest.NewRecorder()
	handler.ServeHTTP(promRec, httptest.NewRequest(http.MethodPost, "/api/intake/promote", bytes.NewReader(promBody)))
	if promRec.Code != http.StatusOK {
		t.Fatalf("expected 200 promoting timetree event, got %d: %s", promRec.Code, promRec.Body.String())
	}
	saved, _ := store.GetObject(context.Background(), "taite-board-data", "data/groups/ribonclock/schedule.json")
	if !strings.Contains(string(saved), `"type": "timetree_event"`) || !strings.Contains(string(saved), `"source_tweet_url": ""`) {
		t.Errorf("expected timetree_event source_ref and empty source_tweet_url, got: %s", string(saved))
	}
}

func TestServer_FailureNotifications_IntakeAndPromote(t *testing.T) {
	store := newMemoryObjectStore()
	_ = store.PutObject(context.Background(), "taite-board-data", "data/groups/ribonclock/schedule.json", "", "", []byte(`{
		"schema_version": 1, "generated_at": "2026-11-20T00:00:00Z", "timezone": "Asia/Tokyo",
		"target_group": {"name": "リボンクロック"}, "sessions": []
	}`))

	var mu sync.Mutex
	var payloads []string
	webhookSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		payloads = append(payloads, string(b))
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))
	defer webhookSrv.Close()

	collector := NewCollector("test-v1")
	handler := NewHandlerWithConfig(collector, &mockFetcher{err: errors.New("fetch failed 404")}, &mockResolver{}, HandlerConfig{
		Store:            store,
		DataBucket:       "taite-board-data",
		StateBucket:      "taite-board-state",
		WebhookURL:       webhookSrv.URL,
		NotifyHTTPClient: webhookSrv.Client(),
		NotifySync:       true,
	})

	// 1. Intake fetch error -> 422 + Discord failure notification
	intakeReq, _ := json.Marshal(map[string]string{"url": "https://x.com/Ribbon_Clock/status/999"})
	intakeRec := httptest.NewRecorder()
	handler.ServeHTTP(intakeRec, httptest.NewRequest(http.MethodPost, "/api/intake", bytes.NewReader(intakeReq)))
	if intakeRec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 on intake failure, got %d", intakeRec.Code)
	}

	// 2. Promote validation error -> 422 + Discord failure notification
	badPromote, _ := json.Marshal(map[string]any{
		"group":      "ribonclock",
		"title":      "失敗テスト公演",
		"date":       "2026-11-28",
		"venue":      "渋谷RING",
		"live_start": "20:00",
		"live_end":   "19:00",
	})
	promRec := httptest.NewRecorder()
	handler.ServeHTTP(promRec, httptest.NewRequest(http.MethodPost, "/api/intake/promote", bytes.NewReader(badPromote)))
	if promRec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 on promote validation failure, got %d", promRec.Code)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(payloads) != 2 {
		t.Fatalf("expected 2 failure webhook notifications, got %d", len(payloads))
	}
	if !strings.Contains(payloads[0], "リンク取得・解析エラー") || !strings.Contains(payloads[0], "fetch failed 404") {
		t.Errorf("unexpected intake failure payload: %s", payloads[0])
	}
	if !strings.Contains(payloads[1], "新規ライブ登録エラー") || !strings.Contains(payloads[1], "失敗テスト公演") {
		t.Errorf("unexpected promote failure payload: %s", payloads[1])
	}

	acts := collector.RecentActivities()
	if len(acts) != 2 || acts[0].Action != "promote_error" || acts[1].Action != "intake_error" {
		t.Errorf("unexpected recorded failure activities: %+v", acts)
	}
}

func TestServer_NotifyStart(t *testing.T) {
	var mu sync.Mutex
	var payloads []string
	webhookSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		payloads = append(payloads, string(b))
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))
	defer webhookSrv.Close()

	collector := NewCollector("test-v1")
	handler := NewHandlerWithConfig(collector, &mockFetcher{}, &mockResolver{}, HandlerConfig{
		WebhookURL:       webhookSrv.URL,
		NotifyHTTPClient: webhookSrv.Client(),
		NotifySync:       true,
	})

	body, _ := json.Marshal(map[string]string{
		"action":     "intake_start",
		"group":      "ribonclock",
		"title":      "一括リンク取り込み",
		"summary":    "4件のURLを取得・解析開始",
		"source_url": "https://x.com/Ribbon_Clock/status/123",
	})
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/notify/start", bytes.NewReader(body)))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	mu.Lock()
	defer mu.Unlock()
	if len(payloads) != 1 || !strings.Contains(payloads[0], "リンク取得・解析開始") || !strings.Contains(payloads[0], "4件のURLを取得・解析開始") {
		t.Fatalf("unexpected start notification payload: %v", payloads)
	}
}

func TestServer_ReconcileEndpoint_CloudRunAndFallback(t *testing.T) {
	var mu sync.Mutex
	var discordPayloads []string
	webhookSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		discordPayloads = append(discordPayloads, string(b))
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))
	defer webhookSrv.Close()

	var triggeredGroup string
	var triggeredDryRun bool
	collector := NewCollector("test-v1")
	handler := NewHandlerWithConfig(collector, &mockFetcher{}, &mockResolver{}, HandlerConfig{
		WebhookURL:       webhookSrv.URL,
		NotifyHTTPClient: webhookSrv.Client(),
		NotifySync:       true,
		CloudRunJob:      "projects/taite-board/locations/asia-northeast1/jobs/taite-reconcile",
		TriggerReconcileJob: func(_ context.Context, group string, dryRun bool) (string, error) {
			triggeredGroup = group
			triggeredDryRun = dryRun
			return "projects/taite-board/locations/asia-northeast1/jobs/taite-reconcile/executions/exec-123", nil
		},
	})

	reqBody, _ := json.Marshal(map[string]any{"group": "all", "dry_run": true})
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/reconcile", bytes.NewReader(reqBody)))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("expected 202 Accepted, got %d: %s", rec.Code, rec.Body.String())
	}
	if triggeredGroup != "all" || !triggeredDryRun {
		t.Errorf("unexpected trigger args: group=%s dryRun=%v", triggeredGroup, triggeredDryRun)
	}

	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp["mode"] != "cloud_run_job" || !strings.Contains(resp["execution"].(string), "exec-123") {
		t.Errorf("unexpected response payload: %+v", resp)
	}

	mu.Lock()
	if len(discordPayloads) != 2 {
		t.Errorf("expected 2 discord notifications (start + triggered), got %d", len(discordPayloads))
	}
	mu.Unlock()

	// Fallback inline mode when CloudRunJob is unset
	mem := newMemoryObjectStore()
	_ = mem.PutObject(context.Background(), "taite-board-data", "data/groups/ribonclock/schedule.json", "application/json", "", []byte(`{
  "schema_version": 1,
  "generated_at": "2026-11-23T00:00:00+09:00",
  "timezone": "Asia/Tokyo",
  "target_group": { "name": "リボンクロック", "canonical_id": "group:ribbon-clock" },
  "sessions": [
    {
      "id": "20261123-1",
      "title": "🎀ギガ盛りMAX🎀",
      "date": "2026-11-23",
      "day_of_week": "月祝",
      "venue": { "canonical_id": "", "name": "ZEAL THEATER TOKYO" },
      "live": { "start_time": "--:--", "end_time": "", "stage": null },
      "benefit": { "type": "並行", "start_time": "--:--", "end_time": "", "booth": "ロビ-B" },
      "ticket": { "platform": "", "url": "https://livepocket.jp/e/x8-ap", "prices": [] },
      "source_tweet_url": "https://x.com/Ribbon_Clock/status/111"
    }
  ]
}`))
	inlineHandler := NewHandlerWithConfig(NewCollector("test-v1"), &mockFetcher{}, &mockResolver{}, HandlerConfig{
		Store:      mem,
		DataBucket: "taite-board-data",
	})
	rec2 := httptest.NewRecorder()
	inlineHandler.ServeHTTP(rec2, httptest.NewRequest(http.MethodPost, "/api/reconcile", bytes.NewReader([]byte(`{"group":"ribonclock","dry_run":false}`))))
	if rec2.Code != http.StatusOK {
		t.Fatalf("expected 200 on inline reconcile, got %d: %s", rec2.Code, rec2.Body.String())
	}
	updatedBytes, err := mem.GetObject(context.Background(), "taite-board-data", "data/groups/ribonclock/schedule.json")
	if err != nil {
		t.Fatalf("expected primary schedule in GCS store: %v", err)
	}
	updatedStr := string(updatedBytes)
	if !strings.Contains(updatedStr, "ZEAL THEATER 新橋") || !strings.Contains(updatedStr, "ロビーB") {
		t.Errorf("expected reconciled schedule in primary GCS store, got %s", updatedStr)
	}
	if _, err := mem.GetObject(context.Background(), "taite-board-data", "schedule.json"); !errors.Is(err, gcs.ErrObjectNotFound) {
		t.Errorf("expected legacy schedule.json mirror not to be written")
	}
}

func TestServer_ScrapePipelineEndpoints(t *testing.T) {
	mem := newMemoryObjectStore()
	statePath := filepath.Join(t.TempDir(), "scrape_state.json")

	fetcher := &mockFetcher{
		post: &raw.Post{
			Source:    "x",
			SourceID:  "2116002151944401001",
			URL:       "https://x.com/Ribbon_Clock/status/2116002151944401001",
			Author:    "リボンクロック",
			Text:      "ライブ出演告知\n11/28(土) 渋谷RING\n『スクレイプテスト公演』\n出演 18:30-18:55\n入場特典: 2S写メ券",
			Images:    []string{"https://pbs.twimg.com/media/scrape1.jpg?name=large"},
			FetchedAt: time.Now().UTC().Format(time.RFC3339),
		},
	}

	handler := NewHandlerWithConfig(NewCollector("test-v1"), fetcher, nil, HandlerConfig{
		Store:           mem,
		StateBucket:     "taite-board-state",
		ScrapeStatePath: statePath,
	})

	runBody := `{"group":"ribonclock","urls":["https://x.com/Ribbon_Clock/status/2116002151944401001"],"dry_run":false}`
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/scrape/run", bytes.NewReader([]byte(runBody))))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on /api/scrape/run, got %d: %s", rec.Code, rec.Body.String())
	}

	var runResp struct {
		PassedCount int `json:"passed_count"`
		StagedCount int `json:"staged_count"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &runResp); err != nil {
		t.Fatalf("decode run response: %v", err)
	}
	if runResp.PassedCount != 1 || runResp.StagedCount != 1 {
		t.Fatalf("expected passed=1 staged=1, got %+v", runResp)
	}

	// Verify pending item appears in GET /api/scrape/pending
	recGet := httptest.NewRecorder()
	handler.ServeHTTP(recGet, httptest.NewRequest(http.MethodGet, "/api/scrape/pending?group=ribonclock", nil))
	if recGet.Code != http.StatusOK {
		t.Fatalf("expected 200 on GET /api/scrape/pending, got %d", recGet.Code)
	}
	var listResp struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
	}
	if err := json.Unmarshal(recGet.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("decode pending list: %v", err)
	}
	if len(listResp.Items) != 1 || listResp.Items[0].ID != "ribonclock:2116002151944401001" {
		t.Fatalf("unexpected pending items: %+v", listResp.Items)
	}

	// Dismiss item via DELETE /api/scrape/pending
	recDel := httptest.NewRecorder()
	handler.ServeHTTP(recDel, httptest.NewRequest(http.MethodDelete, "/api/scrape/pending?id=ribonclock:2116002151944401001", nil))
	if recDel.Code != http.StatusOK {
		t.Fatalf("expected 200 on DELETE /api/scrape/pending, got %d: %s", recDel.Code, recDel.Body.String())
	}

	// Pending list should now be empty
	recGet2 := httptest.NewRecorder()
	handler.ServeHTTP(recGet2, httptest.NewRequest(http.MethodGet, "/api/scrape/pending?group=ribonclock", nil))
	_ = json.Unmarshal(recGet2.Body.Bytes(), &listResp)
	if len(listResp.Items) != 0 {
		t.Fatalf("expected 0 pending items after dismiss, got %+v", listResp.Items)
	}
}

func TestServer_ArchitectureDocEndpoints(t *testing.T) {
	docsDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(docsDir, "system-graph.json"), []byte(`{"schema_version":1,"nodes":[],"edges":[]}`), 0644)
	_ = os.WriteFile(filepath.Join(docsDir, "graph-overview.svg"), []byte(`<svg xmlns="http://www.w3.org/2000/svg"></svg>`), 0644)
	_ = os.WriteFile(filepath.Join(docsDir, "graph-dataflow.svg"), []byte(`<svg id="df"></svg>`), 0644)
	_ = os.WriteFile(filepath.Join(docsDir, "architecture.manifest.json"), []byte(`{"components":[]}`), 0644)

	handler := NewHandlerWithConfig(NewCollector("test-v1"), nil, nil, HandlerConfig{
		DocsDir: docsDir,
	})

	cases := []struct {
		path string
		ct   string
		body string
	}{
		{"/api/system-graph", "application/json", `"schema_version":1`},
		{"/api/graph-overview.svg", "image/svg+xml", `<svg xmlns=`},
		{"/api/graph-dataflow.svg", "image/svg+xml", `<svg id="df"`},
		{"/api/architecture-manifest", "application/json", `"components":[]`},
	}

	for _, tc := range cases {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tc.path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s returned %d: %s", tc.path, rec.Code, rec.Body.String())
		}
		if got := rec.Header().Get("Content-Type"); !strings.Contains(got, tc.ct) {
			t.Errorf("%s Content-Type = %q, want %q", tc.path, got, tc.ct)
		}
		if !strings.Contains(rec.Body.String(), tc.body) {
			t.Errorf("%s body mismatch: %s", tc.path, rec.Body.String())
		}
		postRec := httptest.NewRecorder()
		handler.ServeHTTP(postRec, httptest.NewRequest(http.MethodPost, tc.path, nil))
		if postRec.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s POST expected 405, got %d", tc.path, postRec.Code)
		}
	}
}

func TestServer_SecurityInputValidation(t *testing.T) {
	handler := NewHandlerWithConfig(NewCollector("test-v1"), nil, nil, HandlerConfig{})

	// 1. /api/scrape/run rejects fixture_path over HTTP with 403
	fixRec := httptest.NewRecorder()
	fixReq := httptest.NewRequest(http.MethodPost, "/api/scrape/run", strings.NewReader(`{"group":"ribonclock","fixture_path":"/etc/passwd"}`))
	handler.ServeHTTP(fixRec, fixReq)
	if fixRec.Code != http.StatusForbidden {
		t.Errorf("expected 403 when fixture_path is supplied over HTTP, got %d: %s", fixRec.Code, fixRec.Body.String())
	}

	// 2. Oversized JSON payload returns 413 Request Entity Too Large
	bigPayload := `{"url":"https://x.com/Ribbon_Clock/status/1` + strings.Repeat("a", maxMonitorJSONBytes+64) + `"}`
	bigRec := httptest.NewRecorder()
	bigReq := httptest.NewRequest(http.MethodPost, "/api/intake", strings.NewReader(bigPayload))
	handler.ServeHTTP(bigRec, bigReq)
	if bigRec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("expected 413 for oversized payload, got %d: %s", bigRec.Code, bigRec.Body.String())
	}
}

func TestServer_ConcurrentPromotePreservesAllSessions(t *testing.T) {
	store := newMemoryObjectStore()
	initial := `{"schema_version":1,"generated_at":"2026-11-20T00:00:00Z","timezone":"Asia/Tokyo","target_group":{"name":"リボンクロック"},"sessions":[]}`
	_ = store.PutObject(context.Background(), "taite-board-data", "data/groups/ribonclock/schedule.json", "", "", []byte(initial))

	handler := NewHandlerWithConfig(NewCollector("test-v1"), &mockFetcher{}, &mockResolver{}, HandlerConfig{
		Store:      store,
		DataBucket: "taite-board-data",
	})

	payloads := []string{
		`{"group":"ribonclock","title":"公演1","date":"2026-12-01","venue":"渋谷RING","live_start":"18:00"}`,
		`{"group":"ribonclock","title":"公演2","date":"2026-12-02","venue":"渋谷RING","live_start":"18:30"}`,
		`{"group":"ribonclock","title":"公演3","date":"2026-12-03","venue":"渋谷RING","live_start":"19:00"}`,
	}

	var wg sync.WaitGroup
	errs := make(chan string, len(payloads))
	for _, p := range payloads {
		wg.Add(1)
		go func(body string) {
			defer wg.Done()
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/intake/promote", strings.NewReader(body)))
			if rec.Code != http.StatusOK {
				errs <- rec.Body.String()
			}
		}(p)
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Fatalf("concurrent promote failed: %s", e)
	}

	saved, err := store.GetObject(context.Background(), "taite-board-data", "data/groups/ribonclock/schedule.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Sessions []map[string]any `json:"sessions"`
	}
	if err := json.Unmarshal(saved, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Sessions) != 3 {
		t.Fatalf("expected all 3 concurrent sessions preserved without lost updates, got %d", len(doc.Sessions))
	}
}

func TestServer_IntakeReturnsMultiEventCandidatesAndSplitImageIndices(t *testing.T) {
	fetcher := &mockFetcher{
		post: &raw.Post{
			Source:   "x",
			SourceID: "2126617104392806525",
			URL:      "https://x.com/Ribbon_Clock/status/2126617104392806525",
			Text: `①『はなまるっVol.161』
🗓11/29(日)
📍渋谷RING
🎤12:30-12:50
②『アイコレ』
📍横浜ランドマークホール
🎤18:30-18:55`,
			Images: []string{"img0.jpg", "img1.jpg", "img2.jpg", "img3.jpg"},
		},
	}
	handler := NewHandlerWithDependencies(NewCollector("test-v1"), fetcher, nil)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/intake", strings.NewReader(`{"url":"https://x.com/Ribbon_Clock/status/2126617104392806525"}`))
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d: %s", rec.Code, rec.Body.String())
	}

	var res candidate.IntakeResult
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if len(res.Candidates) != 2 {
		t.Fatalf("expected 2 candidates returned from /api/intake, got %d", len(res.Candidates))
	}
	if res.Candidate.Title != "はなまるっVol.161" || res.Candidates[1].Title != "アイコレ" {
		t.Errorf("unexpected titles: %+v", res.Candidates)
	}
	if len(res.Candidates[1].ImageIndices) != 2 || res.Candidates[1].ImageIndices[0] != 2 {
		t.Errorf("expected second event image indices [2 3], got %v", res.Candidates[1].ImageIndices)
	}
}

type stubServerFingerprinter struct {
	sigs map[string]schedule.ImageSignature
}

func (s *stubServerFingerprinter) Fingerprint(_ context.Context, rawURL string) (schedule.ImageSignature, error) {
	if sig, ok := s.sigs[rawURL]; ok {
		return sig, nil
	}
	return schedule.ImageSignature{}, fmt.Errorf("missing sig for %s", rawURL)
}

func TestServer_Promote_TimeTreeAndXLinksDeduplicateAcrossOrders(t *testing.T) {
	var flyerGrid, tableGrid [16][16]float64
	for y := 0; y < 16; y++ {
		for x := 0; x < 16; x++ {
			flyerGrid[y][x] = 60.0 + float64(x*6)
			tableGrid[y][x] = 180.0 - float64(y*7) + float64(x%4)
		}
	}
	tableGridRe := tableGrid
	tableGridRe[3][3] += 2.0

	fp := &stubServerFingerprinter{
		sigs: map[string]schedule.ImageSignature{
			"https://attachments.timetreeapp.com/tt-flyer.jpg":                {Hash: 0x0f0f0f0f0f0f0f0f, Grid: flyerGrid, AspectRatio: 0.7078, Valid: true},
			"https://pbs.twimg.com/media/x-flyer.jpg?name=large":              {Hash: 0x0f0f0f0f0f0f0f00, Grid: flyerGrid, AspectRatio: 0.7070, Valid: true}, // hamming=4
			"https://attachments.timetreeapp.com/tt-timetable.jpg":            {Hash: 0x6868646c6c893716, Grid: tableGridRe, AspectRatio: 0.7073, Valid: true},
			"https://pbs.twimg.com/media/x-timetable.jpg?name=large":          {Hash: 0xeae4eaeeecabb517, Grid: tableGrid, AspectRatio: 0.7070, Valid: true}, // hamming=17, corr~1.0
		},
	}

	ttPayload := `{"group":"ribonclock","title":"POLAROID - FREE -","date":"2026-12-02","venue":"原宿RUIDO","live_start":"18:25","live_end":"18:45","benefit_start":"18:50","benefit_end":"19:50","booth":"並行A","source_url":"https://timetr.ee/p/ribbon_clock/3072473058519965659","image_url":"https://attachments.timetreeapp.com/tt-flyer.jpg","images":["https://attachments.timetreeapp.com/tt-flyer.jpg","https://attachments.timetreeapp.com/tt-timetable.jpg"]}`
	xPayload := `{"group":"ribonclock","title":"POLAROID - FREE -","date":"2026-12-02","venue":"原宿RUIDO","live_start":"18:25","live_end":"18:45","benefit_start":"18:50","benefit_end":"19:50","booth":"並行A","source_url":"https://x.com/ribbon_clock/status/2127689164066046033","image_url":"https://pbs.twimg.com/media/x-flyer.jpg?name=large","images":["https://pbs.twimg.com/media/x-flyer.jpg?name=large","https://pbs.twimg.com/media/x-timetable.jpg?name=large"]}`

	for _, tc := range []struct {
		name  string
		first string
		sec   string
	}{
		{name: "timetree_then_x", first: ttPayload, sec: xPayload},
		{name: "x_then_timetree", first: xPayload, sec: ttPayload},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := newMemoryObjectStore()
			initial := `{"schema_version":1,"generated_at":"2026-11-20T00:00:00Z","timezone":"Asia/Tokyo","target_group":{"name":"リボンクロック"},"sessions":[]}`
			_ = store.PutObject(context.Background(), "taite-board-data", "data/groups/ribonclock/schedule.json", "", "", []byte(initial))
			handler := NewHandlerWithConfig(NewCollector("test-v1"), &mockFetcher{}, &mockResolver{}, HandlerConfig{
				Store:              store,
				DataBucket:         "taite-board-data",
				StateBucket:        "taite-board-state",
				ImageFingerprinter: fp,
			})

			for _, body := range []string{tc.first, tc.sec} {
				rec := httptest.NewRecorder()
				handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/intake/promote", strings.NewReader(body)))
				if rec.Code != http.StatusOK {
					t.Fatalf("promote failed: %d %s", rec.Code, rec.Body.String())
				}
			}

			saved, err := store.GetObject(context.Background(), "taite-board-data", "data/groups/ribonclock/schedule.json")
			if err != nil {
				t.Fatal(err)
			}
			var doc struct {
				Sessions []struct {
					ImageURL       string `json:"image_url"`
					SourceTweetURL string `json:"source_tweet_url"`
					Images         []struct {
						URL string `json:"url"`
					} `json:"images"`
				} `json:"sessions"`
			}
			if err := json.Unmarshal(saved, &doc); err != nil {
				t.Fatal(err)
			}
			if len(doc.Sessions) != 1 {
				t.Fatalf("expected 1 merged session, got %d", len(doc.Sessions))
			}
			got := doc.Sessions[0]
			if got.ImageURL != "https://pbs.twimg.com/media/x-flyer.jpg?name=large" {
				t.Fatalf("expected X flyer as primary image_url, got %q", got.ImageURL)
			}
			if len(got.Images) != 2 {
				t.Fatalf("expected 2 deduplicated X images, got %+v", got.Images)
			}
			if got.Images[0].URL != "https://pbs.twimg.com/media/x-flyer.jpg?name=large" ||
				got.Images[1].URL != "https://pbs.twimg.com/media/x-timetable.jpg?name=large" {
				t.Fatalf("unexpected images slice: %+v", got.Images)
			}
			if got.SourceTweetURL != "https://x.com/ribbon_clock/status/2127689164066046033" {
				t.Fatalf("expected X source_tweet_url, got %q", got.SourceTweetURL)
			}
		})
	}
}

func TestServer_Promote_OverwriteResolvesConflictAndReplacesCorruptedSession(t *testing.T) {
	store := newMemoryObjectStore()
	initial := `{
  "schema_version": 1,
  "generated_at": "2026-12-03T00:00:00Z",
  "timezone": "Asia/Tokyo",
  "target_group": {"name": "リボンクロック"},
  "sessions": [
    {
      "id": "20261205-1",
      "title": "POLAROID - FREE -",
      "date": "2026-12-05",
      "day_of_week": "土",
      "venue": {"canonical_id": "venue:harajuku-ruido", "name": "原宿RUIDO", "map_query": "原宿RUIDO", "map_url": "https://maps.google.com/?q=原宿RUIDO"},
      "live": {"start_time": "14:35", "end_time": "15:05", "stage": null},
      "benefit": {"type": "並行", "start_time": "15:10", "end_time": "16:10", "booth": "並行C"},
      "ticket": {"platform": "TicketDive", "url": "https://ticketdive.com/event/hanamaru_162", "prices": []},
      "image_url": "https://pbs.twimg.com/media/HYiGO0BasAAK6wn.jpg?name=large",
      "images": [{"type": "flyer", "label": "告知画像", "url": "https://pbs.twimg.com/media/HYiGO0BasAAK6wn.jpg?name=large"}],
      "source_tweet_url": "https://x.com/ribbon_clock/status/2128098420611248131",
      "source_refs": [{"type": "x_post", "source_id": "2128098420611248131", "url": "https://x.com/ribbon_clock/status/2128098420611248131"}]
    }
  ]
}`
	_ = store.PutObject(context.Background(), "taite-board-data", "data/groups/ribonclock/schedule.json", "", "", []byte(initial))

	handler := NewHandlerWithConfig(NewCollector("test-v1"), &mockFetcher{}, &mockResolver{}, HandlerConfig{
		Store:       store,
		DataBucket:  "taite-board-data",
		StateBucket: "taite-board-state",
	})

	// 1. Without overwrite, registering a different venue at overlapping time fails validation (422)
	nonOverwriteBody := `{"group":"ribonclock","title":"はなまるっ Vol.162～全組30分SP～","date":"2026-12-05","venue":"浅草VAMPKIN","live_start":"14:35","live_end":"15:05","benefit_start":"15:10","benefit_end":"16:10","booth":"並行C","source_url":"https://x.com/Ribbon_Clock/status/2128987719636238345"}`
	rec422 := httptest.NewRecorder()
	handler.ServeHTTP(rec422, httptest.NewRequest(http.MethodPost, "/api/intake/promote", strings.NewReader(nonOverwriteBody)))
	if rec422.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 overlap rejection without overwrite, got %d: %s", rec422.Code, rec422.Body.String())
	}

	// 2. With target_session_id + overwrite:true, 20261205-1 is cleanly overwritten and validated
	overwriteBody := `{"group":"ribonclock","target_session_id":"20261205-1","overwrite":true,"title":"はなまるっ Vol.162～全組30分SP～","date":"2026-12-05","venue":"浅草VAMPKIN","live_start":"14:35","live_end":"15:05","benefit_start":"15:10","benefit_end":"16:10","booth":"並行C","ticket_url":"https://ticketdive.com/event/hanamaru_162","image_url":"https://pbs.twimg.com/media/HYt6aY5aEAAloBC.jpg?name=large","images":["https://pbs.twimg.com/media/HYt6aY5aEAAloBC.jpg?name=large","https://pbs.twimg.com/media/HYt6aY3bgAABXPU.jpg?name=large"],"photo_song":"歌は甘い砂糖菓子","photo_song_number":1,"photo_device":"photo_ok","source_url":"https://x.com/Ribbon_Clock/status/2128987719636238345"}`
	rec200 := httptest.NewRecorder()
	handler.ServeHTTP(rec200, httptest.NewRequest(http.MethodPost, "/api/intake/promote", strings.NewReader(overwriteBody)))
	if rec200.Code != http.StatusOK {
		t.Fatalf("expected 200 OK with overwrite=true, got %d: %s", rec200.Code, rec200.Body.String())
	}
	var resp struct {
		SessionID string `json:"session_id"`
		Action    string `json:"action"`
	}
	if err := json.Unmarshal(rec200.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.SessionID != "20261205-1" || resp.Action != "overwritten" {
		t.Fatalf("expected overwritten 20261205-1, got %+v", resp)
	}
}

func TestServer_SessionsListDeleteAndRemoveImage(t *testing.T) {
	store := newMemoryObjectStore()
	initial := `{
  "schema_version": 1,
  "generated_at": "2026-12-03T00:00:00Z",
  "timezone": "Asia/Tokyo",
  "target_group": {"name": "リボンクロック"},
  "current_next_id": "20261205-1",
  "sessions": [
    {
      "id": "20261205-1",
      "title": "テスト公演1",
      "date": "2026-12-05",
      "day_of_week": "土",
      "venue": {"canonical_id": "venue:harajuku-ruido", "name": "原宿RUIDO"},
      "live": {"start_time": "14:35", "end_time": "15:05", "stage": null},
      "benefit": {"type": "並行", "start_time": "15:10", "end_time": "16:10", "booth": "並行C"},
      "ticket": {"platform": "TicketDive", "url": "https://ticketdive.com/event/1", "prices": []},
      "image_url": "https://pbs.twimg.com/media/IMG1.jpg?name=large",
      "images": [
        {"type": "flyer", "label": "告知画像", "url": "https://pbs.twimg.com/media/IMG1.jpg?name=large"},
        {"type": "timetable", "label": "タイテ", "url": "https://pbs.twimg.com/media/IMG2.jpg?name=large"}
      ]
    },
    {
      "id": "20261206-1",
      "title": "テスト公演2",
      "date": "2026-12-06",
      "day_of_week": "日",
      "venue": {"canonical_id": "venue:shibuya-ring", "name": "渋谷RING"},
      "live": {"start_time": "18:00", "end_time": "18:25", "stage": null},
      "benefit": {"type": "並行", "start_time": "--:--"},
      "ticket": {"prices": []}
    }
  ]
}`
	_ = store.PutObject(context.Background(), "taite-board-data", "data/groups/ribonclock/schedule.json", "", "", []byte(initial))

	handler := NewHandlerWithConfig(NewCollector("test-v1"), &mockFetcher{}, &mockResolver{}, HandlerConfig{
		Store:      store,
		DataBucket: "taite-board-data",
	})

	// 1. GET /api/sessions returns full editable fields including images and booth.
	getRec := httptest.NewRecorder()
	handler.ServeHTTP(getRec, httptest.NewRequest(http.MethodGet, "/api/sessions?group=ribonclock", nil))
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET /api/sessions got %d: %s", getRec.Code, getRec.Body.String())
	}
	var listResp struct {
		Sessions []struct {
			ID     string   `json:"id"`
			Booth  string   `json:"booth"`
			Images []string `json:"images"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal(getRec.Body.Bytes(), &listResp); err != nil {
		t.Fatal(err)
	}
	if len(listResp.Sessions) != 2 || len(listResp.Sessions[0].Images) != 2 || listResp.Sessions[0].Booth != "並行C" {
		t.Fatalf("unexpected session list summary: %+v", listResp.Sessions)
	}

	// 2. POST /api/sessions/remove-image removes 1 specific image cleanly.
	remRec := httptest.NewRecorder()
	handler.ServeHTTP(remRec, httptest.NewRequest(http.MethodPost, "/api/sessions/remove-image", strings.NewReader(`{"group":"ribonclock","session_id":"20261205-1","image_url":"https://pbs.twimg.com/media/IMG1.jpg?name=large"}`)))
	if remRec.Code != http.StatusOK {
		t.Fatalf("POST remove-image got %d: %s", remRec.Code, remRec.Body.String())
	}
	remNotFound := httptest.NewRecorder()
	handler.ServeHTTP(remNotFound, httptest.NewRequest(http.MethodPost, "/api/sessions/remove-image", strings.NewReader(`{"group":"ribonclock","session_id":"20261205-1","image_url":"https://pbs.twimg.com/media/MISSING.jpg"}`)))
	if remNotFound.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for missing image, got %d", remNotFound.Code)
	}

	// 3. DELETE /api/sessions removes target session and 404s when missing.
	delRec := httptest.NewRecorder()
	handler.ServeHTTP(delRec, httptest.NewRequest(http.MethodDelete, "/api/sessions?group=ribonclock&id=20261205-1", nil))
	if delRec.Code != http.StatusOK {
		t.Fatalf("DELETE /api/sessions got %d: %s", delRec.Code, delRec.Body.String())
	}
	del404 := httptest.NewRecorder()
	handler.ServeHTTP(del404, httptest.NewRequest(http.MethodDelete, "/api/sessions?group=ribonclock&id=20261205-1", nil))
	if del404.Code != http.StatusNotFound {
		t.Fatalf("expected 404 after delete, got %d", del404.Code)
	}
}

func TestServer_ScrapeQueueEnqueueDedupeAndWorkerDrain(t *testing.T) {
	store := newMemoryObjectStore()
	initialSched := `{
  "schema_version": 1,
  "generated_at": "2026-12-20T00:00:00Z",
  "timezone": "Asia/Tokyo",
  "target_group": {"name": "リボンクロック"},
  "sessions": [
    {
      "id": "20261219-1",
      "date": "2026-12-19",
      "title": "既存ライブ",
      "venue": {"name": "渋谷RING"},
      "live": {"start_time": "18:00"},
      "benefit": {"type": "並行", "start_time": "19:00"},
      "ticket": {"prices": []},
      "source_tweet_url": "https://x.com/Ribbon_Clock/status/2133000000000000001"
    }
  ]
}`
	_ = store.PutObject(context.Background(), "taite-board-data", "data/groups/ribonclock/schedule.json", "", "", []byte(initialSched))

	fetcher := &mockFetcher{
		post: &raw.Post{
			Source:    "x",
			SourceID:  "2133000000000000002",
			URL:       "https://x.com/Ribbon_Clock/status/2133000000000000002",
			Author:    "リボンクロック",
			Text:      "ライブ出演告知\n12/29(火) 渋谷RING\n『キューテスト公演』\n出演 18:30-18:55\n入場特典: 2S写メ券",
			Images:    []string{"https://pbs.twimg.com/media/queue1.jpg?name=large"},
			FetchedAt: time.Now().UTC().Format(time.RFC3339),
		},
	}

	workerCtx, cancelWorker := context.WithCancel(context.Background())
	defer cancelWorker()

	handler := NewHandlerWithConfig(NewCollector("test-v1"), fetcher, nil, HandlerConfig{
		Store:         store,
		DataBucket:    "taite-board-data",
		StateBucket:   "taite-board-state",
		WorkerContext: workerCtx,
	})

	// Enqueue 1 already-in-schedule URL, 1 brand-new URL, and 1 duplicate of the new URL with query params.
	enqBody := `{
		"group": "ribonclock",
		"auto_upsert": true,
		"urls": [
			"https://x.com/Ribbon_Clock/status/2133000000000000001",
			"https://x.com/Ribbon_Clock/status/2133000000000000002?s=20",
			"https://twitter.com/ribbon_clock/status/2133000000000000002/photo/1"
		]
	}`
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/scrape/enqueue", strings.NewReader(enqBody)))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("expected 202 on /api/scrape/enqueue, got %d: %s", rec.Code, rec.Body.String())
	}
	var enqResp struct {
		EnqueuedCount         int `json:"enqueued_count"`
		SkippedDuplicateCount int `json:"skipped_duplicate_count"`
		SkippedKnownCount     int `json:"skipped_known_count"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &enqResp); err != nil {
		t.Fatalf("decode enqueue response: %v", err)
	}
	if enqResp.EnqueuedCount != 1 || enqResp.SkippedDuplicateCount != 1 || enqResp.SkippedKnownCount != 1 {
		t.Fatalf("unexpected enqueue dedupe counts: %+v", enqResp)
	}

	// Wait for the background worker to drain the single queued item.
	deadline := time.Now().Add(5 * time.Second)
	var doneCount int
	for time.Now().Before(deadline) {
		qRec := httptest.NewRecorder()
		handler.ServeHTTP(qRec, httptest.NewRequest(http.MethodGet, "/api/scrape/queue?group=ribonclock", nil))
		if qRec.Code != http.StatusOK {
			t.Fatalf("GET /api/scrape/queue got %d: %s", qRec.Code, qRec.Body.String())
		}
		var snap struct {
			Queued     int `json:"queued"`
			Processing int `json:"processing"`
			Done       int `json:"done"`
			Failed     int `json:"failed"`
		}
		if err := json.Unmarshal(qRec.Body.Bytes(), &snap); err != nil {
			t.Fatal(err)
		}
		if snap.Done == 1 && snap.Queued == 0 && snap.Processing == 0 {
			doneCount = snap.Done
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if doneCount != 1 {
		t.Fatalf("expected worker to complete queued item within deadline")
	}

	// Re-submitting the completed URL must be skipped immediately with 0 enqueued.
	recDup := httptest.NewRecorder()
	handler.ServeHTTP(recDup, httptest.NewRequest(http.MethodPost, "/api/scrape/enqueue", strings.NewReader(`{"group":"ribonclock","urls":["https://x.com/Ribbon_Clock/status/2133000000000000002"]}`)))
	if recDup.Code != http.StatusAccepted {
		t.Fatalf("expected 202 on duplicate enqueue, got %d", recDup.Code)
	}
	var dupResp struct {
		EnqueuedCount         int `json:"enqueued_count"`
		SkippedDuplicateCount int `json:"skipped_duplicate_count"`
	}
	_ = json.Unmarshal(recDup.Body.Bytes(), &dupResp)
	if dupResp.EnqueuedCount != 0 || dupResp.SkippedDuplicateCount != 1 {
		t.Fatalf("expected completed item to be skipped as duplicate, got %+v", dupResp)
	}
}
