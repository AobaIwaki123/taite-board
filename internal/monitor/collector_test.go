package monitor

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/AobaIwaki123/taite-board/internal/candidate"
	"github.com/AobaIwaki123/taite-board/internal/telemetry"
)

func TestCollector_ProcessLine(t *testing.T) {
	c := NewCollector("1.0.0")

	jst := time.FixedZone("Asia/Tokyo", 9*60*60)
	today := time.Now().In(jst).Format("2006-01-02")

	// Sample JSON log lines (mix of domain-tagged and legacy domain-less lines)
	lines := []string{
		fmt.Sprintf(`{"ts":"%sT15:00:00+09:00","domain":"ribonclock","route":"document","status":200}`, today),
		fmt.Sprintf(`{"ts":"%sT15:05:00+09:00","domain":"dollykiss","route":"schedule","status":200}`, today),
		fmt.Sprintf(`{"ts":"%sT15:10:00+09:00","route":"asset","status":304}`, today),
		fmt.Sprintf(`{"ts":"%sT15:15:00+09:00","domain":"weird host header","route":"other","status":404}`, today),
		``, // empty line
		`invalid json`,
	}

	for _, l := range lines {
		_ = c.ProcessLine(l)
	}

	snap := c.Snapshot()
	if snap.TotalRequests != 4 {
		t.Fatalf("expected 4 total requests, got %d", snap.TotalRequests)
	}
	if snap.TotalPageViews != 1 {
		t.Errorf("expected 1 total page views, got %d", snap.TotalPageViews)
	}
	if snap.TodayPageViews != 1 {
		t.Errorf("expected 1 today page views, got %d", snap.TodayPageViews)
	}
	if snap.ByRoute["document"] != 1 {
		t.Errorf("expected 1 document request, got %d", snap.ByRoute["document"])
	}
	if snap.ByRoute["schedule"] != 1 {
		t.Errorf("expected 1 schedule request, got %d", snap.ByRoute["schedule"])
	}
	if snap.ByStatus["2xx"] != 2 {
		t.Errorf("expected 2 2xx requests, got %d", snap.ByStatus["2xx"])
	}
	if snap.ByStatus["4xx"] != 1 {
		t.Errorf("expected 1 4xx request, got %d", snap.ByStatus["4xx"])
	}
	if snap.ErrorRate != 25.0 {
		t.Errorf("expected 25.0%% error rate, got %f", snap.ErrorRate)
	}

	if snap.ByDomain["ribonclock"] != 1 || snap.ByDomain["dollykiss"] != 1 || snap.ByDomain["unknown"] != 1 || snap.ByDomain["other"] != 1 {
		t.Errorf("unexpected ByDomain breakdown: %+v", snap.ByDomain)
	}

	prom := c.PrometheusMetrics()
	if !strings.Contains(prom, `ribonclock_http_requests_total{domain="ribonclock",route="document",status="200"} 1`) {
		t.Errorf("prometheus metrics missing ribonclock document:200 counter:\n%s", prom)
	}
	if !strings.Contains(prom, `ribonclock_http_requests_total{domain="dollykiss",route="schedule",status="200"} 1`) {
		t.Errorf("prometheus metrics missing dollykiss schedule:200 counter:\n%s", prom)
	}
	if !strings.Contains(prom, `ribonclock_http_requests_total{domain="unknown",route="asset",status="304"} 1`) {
		t.Errorf("prometheus metrics missing legacy domain=unknown fallback counter:\n%s", prom)
	}
	if !strings.Contains(prom, `ribonclock_http_requests_total{domain="other",route="other",status="404"} 1`) {
		t.Errorf("prometheus metrics missing sanitized other:404 counter:\n%s", prom)
	}
}

func TestCollector_IntakesPersistence(t *testing.T) {
	tempFile := t.TempDir() + "/intakes.json"
	c1 := NewCollector("1.0.0")
	c1.SetIntakesPath(tempFile)

	c1.AddIntake(candidate.IntakeResult{
		Source:   "x",
		SourceID: "112233",
		Text:     "First post",
	})
	c1.AddIntake(candidate.IntakeResult{
		Source:   "x",
		SourceID: "445566",
		Text:     "Second post",
	})

	if len(c1.RecentIntakes()) != 2 {
		t.Fatalf("expected 2 intakes in c1, got %d", len(c1.RecentIntakes()))
	}

	// Create new collector simulating pod restart
	c2 := NewCollector("1.0.0")
	c2.SetIntakesPath(tempFile)

	intakes := c2.RecentIntakes()
	if len(intakes) != 2 {
		t.Fatalf("expected 2 intakes reloaded in c2 after restart, got %d", len(intakes))
	}
	if intakes[0].SourceID != "445566" {
		t.Errorf("expected newest intake first (445566), got %s", intakes[0].SourceID)
	}
}

func TestCollector_PipelineStats(t *testing.T) {
	c := NewCollector("1.0.0")
	c.SetPipelineStats(telemetry.PipelineStats{
		DetectedPosts:    10,
		FilteredPosts:    6,
		FilterPassed:     4,
		FilterBreakdown:  telemetry.FilterBreakdown{Media: 4, Keyword: 2},
		AIDispatched:     4,
		AICacheHits:      1,
		PromotedSessions: 5,
		SavedAPICalls:    7,
		EstimatedCostSavedUSD: 0.0028,
	})

	snap := c.Snapshot()
	if snap.Pipeline.DetectedPosts != 10 {
		t.Errorf("expected 10 detected posts, got %d", snap.Pipeline.DetectedPosts)
	}
	if snap.Pipeline.FilteredPosts != 6 {
		t.Errorf("expected 6 filtered posts, got %d", snap.Pipeline.FilteredPosts)
	}

	prom := c.PrometheusMetrics()
	if !strings.Contains(prom, "ribonclock_pipeline_detected_posts_total 10") {
		t.Errorf("missing detected posts counter in prometheus: %s", prom)
	}
	if !strings.Contains(prom, `ribonclock_pipeline_filtered_posts_total{stage="media"} 4`) {
		t.Errorf("missing media filtered counter in prometheus: %s", prom)
	}
	if !strings.Contains(prom, "ribonclock_pipeline_promoted_sessions_total 5") {
		t.Errorf("missing promoted sessions gauge in prometheus: %s", prom)
	}
}

func TestCollector_GCSStatePersistence(t *testing.T) {
	store := newMemoryObjectStore()
	c1 := NewCollector("1.0.0")
	c1.SetCloudStorage(store, "taite-board-data", "taite-board-state")

	c1.AddIntake(candidate.IntakeResult{
		Source:   "x",
		SourceID: "778899",
		Text:     "GCS persisted intake",
	})
	c1.IncrementPromoted()

	// Simulate fresh pod restart with no local disk
	c2 := NewCollector("1.0.0")
	c2.SetCloudStorage(store, "taite-board-data", "taite-board-state")

	intakes := c2.RecentIntakes()
	if len(intakes) != 1 || intakes[0].SourceID != "778899" {
		t.Fatalf("expected 1 intake restored from GCS state bucket, got %+v", intakes)
	}
	snap := c2.Snapshot()
	if !snap.CloudStorageEnabled || snap.DataBucket != "taite-board-data" {
		t.Errorf("expected cloud storage enabled in snapshot, got %+v", snap)
	}
	if snap.Pipeline.PromotedSessions != 1 {
		t.Errorf("expected promoted sessions 1 restored from GCS, got %d", snap.Pipeline.PromotedSessions)
	}

	// Verify state exists in store
	if _, err := store.GetObject(context.Background(), "taite-board-state", "intakes.json"); err != nil {
		t.Errorf("expected intakes.json in state bucket: %v", err)
	}
}
