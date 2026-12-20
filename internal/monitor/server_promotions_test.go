package monitor

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestPromotionsAPI_FallbackAndGCSCRUD(t *testing.T) {
	store := newMemoryObjectStore()
	initialSchedule := `{
  "schema_version": 1,
  "generated_at": "2026-12-20T10:00:00+09:00",
  "timezone": "Asia/Tokyo",
  "target_group": {"name": "リボンクロック"},
  "promotions": [
    {
      "id": "promo-legacy",
      "badge": "生誕祭",
      "title": "旧 schedule.json 内の告知",
      "cta_url": "https://example.com/legacy",
      "priority": 100,
      "active": true
    }
  ],
  "sessions": []
}`
	if err := store.PutObject(context.Background(), "taite-board-data", "data/groups/ribonclock/schedule.json", "application/json", "", []byte(initialSchedule)); err != nil {
		t.Fatalf("seed schedule: %v", err)
	}

	h := NewHandlerWithConfig(NewCollector("test"), nil, nil, HandlerConfig{
		Store:      store,
		DataBucket: "taite-board-data",
	})

	// 1. GET before promotions.json exists falls back to schedule.json promotions
	getReq1 := httptest.NewRequest(http.MethodGet, "/api/promotions?group=ribonclock", nil)
	getRec1 := httptest.NewRecorder()
	h.ServeHTTP(getRec1, getReq1)
	if getRec1.Code != http.StatusOK {
		t.Fatalf("expected 200 on fallback GET, got %d: %s", getRec1.Code, getRec1.Body.String())
	}
	var resp1 struct {
		Source     string          `json:"source"`
		Storage    string          `json:"storage"`
		Promotions []PromotionItem `json:"promotions"`
	}
	if err := json.Unmarshal(getRec1.Body.Bytes(), &resp1); err != nil {
		t.Fatalf("decode resp1: %v", err)
	}
	if resp1.Source != "schedule_fallback" || resp1.Storage != "gcs" || len(resp1.Promotions) != 1 || resp1.Promotions[0].ID != "promo-legacy" {
		t.Fatalf("unexpected fallback response: %+v", resp1)
	}

	// 2. PUT rejects unsafe javascript: CTA URL
	badBody := `{"group":"ribonclock","promotions":[{"id":"p1","title":"XSS","cta_url":"javascript:alert(1)"}]}`
	badReq := httptest.NewRequest(http.MethodPut, "/api/promotions", bytes.NewBufferString(badBody))
	badRec := httptest.NewRecorder()
	h.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for javascript: url, got %d: %s", badRec.Code, badRec.Body.String())
	}

	// 3. PUT persists standalone promotions.json to GCS without touching schedule.json
	putBody := `{
  "group": "ribonclock",
  "promotions": [
    {
      "id": "promo-new",
      "badge": "新告知",
      "title": "独立 promotions.json の告知",
      "cta_label": "詳細を見る",
      "cta_url": "https://example.com/new",
      "priority": 10,
      "active": true
    }
  ]
}`
	putReq := httptest.NewRequest(http.MethodPut, "/api/promotions", bytes.NewBufferString(putBody))
	putRec := httptest.NewRecorder()
	h.ServeHTTP(putRec, putReq)
	if putRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on PUT, got %d: %s", putRec.Code, putRec.Body.String())
	}

	// Verify standalone GCS object created and schedule.json untouched
	promoBytes, err := store.GetObject(context.Background(), "taite-board-data", "data/groups/ribonclock/promotions.json")
	if err != nil {
		t.Fatalf("expected promotions.json in GCS, got err: %v", err)
	}
	var savedDoc PromotionsDocument
	if err := json.Unmarshal(promoBytes, &savedDoc); err != nil {
		t.Fatalf("unmarshal promotions.json: %v", err)
	}
	if savedDoc.GroupID != "ribonclock" || len(savedDoc.Promotions) != 1 || savedDoc.Promotions[0].ID != "promo-new" {
		t.Fatalf("unexpected savedDoc: %+v", savedDoc)
	}
	schedAfter, _ := store.GetObject(context.Background(), "taite-board-data", "data/groups/ribonclock/schedule.json")
	if string(schedAfter) != initialSchedule {
		t.Fatalf("schedule.json must not be modified when saving promotions.json")
	}

	// 4. Subsequent GET reads standalone promotions.json
	getReq2 := httptest.NewRequest(http.MethodGet, "/api/promotions?group=ribonclock", nil)
	getRec2 := httptest.NewRecorder()
	h.ServeHTTP(getRec2, getReq2)
	if getRec2.Code != http.StatusOK {
		t.Fatalf("expected 200 on second GET, got %d", getRec2.Code)
	}
	var resp2 struct {
		Source     string          `json:"source"`
		Promotions []PromotionItem `json:"promotions"`
	}
	_ = json.Unmarshal(getRec2.Body.Bytes(), &resp2)
	if resp2.Source != "promotions_json" || len(resp2.Promotions) != 1 || resp2.Promotions[0].ID != "promo-new" {
		t.Fatalf("expected standalone promotions_json on second GET, got %+v", resp2)
	}
}
