package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/AobaIwaki123/taite-board/internal/resolve"
)

func TestRunCaptureCase_LocalScheduleAndPost(t *testing.T) {
	tmp := t.TempDir()
	schedPath := filepath.Join(tmp, "schedule.json")
	postPath := filepath.Join(tmp, "post.json")
	outPath := filepath.Join(tmp, "20261206-1.json")

	if err := os.WriteFile(schedPath, []byte(`{
  "sessions": [
    {
      "id": "20261206-1",
      "title": "神楽あゆ生誕祭",
      "date": "2026-12-06",
      "venue": {"name": "ANTHEM AKIBA"},
      "live": {"start_time": "18:30", "end_time": ""},
      "benefit": {"start_time": "20:00", "end_time": "", "booth": ""},
      "ticket": {"url": "https://ticketdive.com/event/VyebhDsTYgTZU6uQYfxc"},
      "special_notes": "前物販: 16:30-17:30 / OPEN 18:00"
    }
  ]
}`), 0644); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(postPath, []byte(`{
  "source": "x",
  "source_id": "2127311671094091937",
  "url": "https://x.com/ribbon_clock/status/2127311671094091937",
  "text": "🎂『神楽あゆ生誕祭』\n🎤開演：18:30〜",
  "images": ["https://pbs.twimg.com/media/a.jpg"],
  "fetched_at": "2026-11-30T10:00:00+09:00"
}`), 0644); err != nil {
		t.Fatal(err)
	}

	runCaptureCase([]string{
		"--session", "20261206-1",
		"--group", "ribonclock",
		"--schedule", schedPath,
		"--post-json", postPath,
		"--out", outPath,
	})

	b, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	var gc resolve.GoldenCase
	if err := json.Unmarshal(b, &gc); err != nil {
		t.Fatal(err)
	}
	if !gc.ReviewRequired || len(gc.Expected) != 1 {
		t.Fatalf("expected review_required=true and 1 expected item, got %+v", gc)
	}
	if !gc.Expected[0].Verify.AssertEmptyLiveEnd || gc.Expected[0].LiveStartRaw != "18:30" {
		t.Fatalf("unexpected capture expectations: %+v", gc.Expected[0])
	}
}
