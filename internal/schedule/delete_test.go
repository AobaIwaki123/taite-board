package schedule

import (
	"encoding/json"
	"errors"
	"testing"
)

func TestApplyDeleteSession_RemovesSessionAndClearsNextID(t *testing.T) {
	raw := []byte(`{
  "schema_version": 1,
  "timezone": "Asia/Tokyo",
  "current_next_id": "20261205-1",
  "sessions": [
    {"id": "20261205-1", "date": "2026-12-05", "title": "誤登録ライブ", "venue": {"canonical_id": "venue:a", "name": "A"}, "live": {"start_time": "14:00"}, "benefit": {"type": "並行", "start_time": "--:--"}},
    {"id": "20261206-1", "date": "2026-12-06", "title": "正常ライブ", "venue": {"canonical_id": "venue:b", "name": "B"}, "live": {"start_time": "18:00"}, "benefit": {"type": "並行", "start_time": "--:--"}}
  ]
}`)
	out, err := ApplyDeleteSession(raw, "20261205-1")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		CurrentNextID string                   `json:"current_next_id"`
		Sessions      []map[string]interface{} `json:"sessions"`
	}
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.CurrentNextID != "" {
		t.Fatalf("expected cleared current_next_id, got %q", doc.CurrentNextID)
	}
	if len(doc.Sessions) != 1 || stringField(doc.Sessions[0], "id") != "20261206-1" {
		t.Fatalf("unexpected remaining sessions: %+v", doc.Sessions)
	}

	if _, err := ApplyDeleteSession(out, "missing-id"); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("expected ErrSessionNotFound, got %v", err)
	}
}

func TestApplyRemoveSessionImage_UpdatesPrimaryAndHandlesErrors(t *testing.T) {
	raw := []byte(`{
  "schema_version": 1,
  "timezone": "Asia/Tokyo",
  "sessions": [
    {
      "id": "20261205-1",
      "date": "2026-12-05",
      "title": "はなまるっ",
      "venue": {"canonical_id": "venue:a", "name": "浅草VAMPKIN"},
      "live": {"start_time": "14:35"},
      "benefit": {"type": "並行", "start_time": "--:--"},
      "image_url": "https://pbs.twimg.com/media/OLD123?format=jpg&name=large",
      "images": [
        {"type": "flyer", "label": "告知画像", "url": "https://pbs.twimg.com/media/OLD123?format=jpg&name=large"},
        {"type": "timetable", "label": "タイテ", "url": "https://pbs.twimg.com/media/NEW456?format=jpg&name=large"}
      ]
    }
  ]
}`)
	out, remaining, err := ApplyRemoveSessionImage(raw, "20261205-1", "https://pbs.twimg.com/media/OLD123?format=jpg&name=large")
	if err != nil || remaining != 1 {
		t.Fatalf("unexpected err=%v remaining=%d", err, remaining)
	}
	var doc struct {
		Sessions []struct {
			ImageURL string                   `json:"image_url"`
			Images   []map[string]interface{} `json:"images"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Sessions[0].Images) != 1 || doc.Sessions[0].ImageURL != "https://pbs.twimg.com/media/NEW456?format=jpg&name=large" {
		t.Fatalf("expected primary promoted to remaining image, got %+v", doc.Sessions[0])
	}

	out2, remaining2, err := ApplyRemoveSessionImage(out, "20261205-1", "https://pbs.twimg.com/media/NEW456?format=jpg&name=large")
	if err != nil || remaining2 != 0 {
		t.Fatalf("unexpected last image remove err=%v remaining=%d", err, remaining2)
	}
	var doc2 struct {
		Sessions []struct {
			ImageURL string                   `json:"image_url"`
			Images   []map[string]interface{} `json:"images"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal(out2, &doc2); err != nil {
		t.Fatal(err)
	}
	if doc2.Sessions[0].ImageURL != "" || len(doc2.Sessions[0].Images) != 0 {
		t.Fatalf("expected empty image fields after removing last image, got %+v", doc2.Sessions[0])
	}

	if _, _, err := ApplyRemoveSessionImage(out, "20261205-1", "https://example.com/none.jpg"); !errors.Is(err, ErrImageNotFound) {
		t.Fatalf("expected ErrImageNotFound, got %v", err)
	}
	if _, _, err := ApplyRemoveSessionImage(out, "missing", "https://example.com/a.jpg"); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("expected ErrSessionNotFound, got %v", err)
	}
}
