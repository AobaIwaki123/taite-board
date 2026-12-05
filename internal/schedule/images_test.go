package schedule

import (
	"encoding/json"
	"testing"
)

func TestDedupeImagesKeepsDistinctMediaAndBestSize(t *testing.T) {
	s := map[string]interface{}{"images": []interface{}{
		map[string]interface{}{"url": "https://pbs.twimg.com/media/ABC?format=jpg&name=small"},
		map[string]interface{}{"url": "http://pbs.twimg.com/media/ABC.jpg?name=orig"},
		map[string]interface{}{"url": "https://pbs.twimg.com/media/DEF.jpg?name=large"},
	}}
	if !dedupeImages(s) {
		t.Fatal("expected duplicate to be removed")
	}
	imgs := s["images"].([]interface{})
	if len(imgs) != 2 || stringField(imgs[0].(map[string]interface{}), "url") != "http://pbs.twimg.com/media/ABC.jpg?name=orig" {
		t.Fatalf("unexpected images: %#v", imgs)
	}
}

func TestUpsertSupplementOnSingleDate(t *testing.T) {
	raw := []byte(`{"schema_version":1,"timezone":"Asia/Tokyo","sessions":[{"id":"20261123-1","date":"2026-11-23","title":"公演","venue":{"canonical_id":"venue:hall","name":"Hall"},"live":{"start_time":"12:00"},"benefit":{"type":"並行","start_time":"--:--"}}]}`)
	updated, id, err := ApplyAddSession(raw, AddSessionOptions{Date: "2026-11-23", PhotoRule: "撮影可能"})
	if err != nil || id != "20261123-1" {
		t.Fatalf("id=%s err=%v", id, err)
	}
	var doc struct {
		Sessions []map[string]interface{} `json:"sessions"`
	}
	if err := json.Unmarshal(updated, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Sessions) != 1 || doc.Sessions[0]["photo"] == nil {
		t.Fatalf("unexpected sessions: %#v", doc.Sessions)
	}
}

func TestUpsertAmbiguousDateFails(t *testing.T) {
	raw := []byte(`{"schema_version":1,"timezone":"Asia/Tokyo","sessions":[{"id":"20261123-1","date":"2026-11-23","title":"昼","session_name":"1部","venue":{"canonical_id":"venue:hall"},"live":{"start_time":"12:00"}},{"id":"20261123-2","date":"2026-11-23","title":"夜","session_name":"2部","venue":{"canonical_id":"venue:hall"},"live":{"start_time":"18:00"}}]}`)
	if _, _, err := ApplyAddSession(raw, AddSessionOptions{Date: "2026-11-23", PhotoRule: "撮影可能"}); err == nil {
		t.Fatal("expected ambiguous match error")
	}
}

func TestMergeSessionFieldsAccumulatesImages(t *testing.T) {
	s := map[string]interface{}{"images": []interface{}{map[string]interface{}{"url": "https://pbs.twimg.com/media/ABC.jpg"}}}
	mergeSessionFields(s, AddSessionOptions{ImageURL: "https://pbs.twimg.com/media/DEF.jpg"}, nil, "", "", nil)
	if imgs := s["images"].([]interface{}); len(imgs) != 2 {
		t.Fatalf("expected both images: %#v", imgs)
	}
}

func TestApplyAddSession_MultipleImageURLs(t *testing.T) {
	initial := []byte(`{"schema_version":1,"timezone":"Asia/Tokyo","sessions":[]}`)
	updated, id, err := ApplyAddSession(initial, AddSessionOptions{
		Date:      "2026-11-25",
		Title:     "POLAROID",
		VenueName: "原宿RUIDO",
		ImageURLs: []string{
			"https://pbs.twimg.com/media/A.jpg?name=large",
			"https://pbs.twimg.com/media/B.jpg?name=large",
		},
	})
	if err != nil || id == "" {
		t.Fatalf("add multi-image failed: id=%s err=%v", id, err)
	}
	var doc struct {
		Sessions []struct {
			ImageURL string `json:"image_url"`
			Images   []struct {
				URL string `json:"url"`
			} `json:"images"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal(updated, &doc); err != nil {
		t.Fatal(err)
	}
	if got := doc.Sessions[0]; got.ImageURL == "" || len(got.Images) != 2 {
		t.Fatalf("expected 2 images, got %+v", got)
	}
}

func TestApplyAddSession_TimeTreeAndXLinkMergesCleanly(t *testing.T) {
	initial := []byte(`{"schema_version":1,"timezone":"Asia/Tokyo","sessions":[]}`)

	// Case 1: Sparse TimeTree entry ("ライブ@原宿") added first, followed by X entry with full details & image.
	afterTT, idTT, err := ApplyAddSession(initial, AddSessionOptions{
		Date:                    "2026-12-02",
		Title:                   "ライブ@原宿",
		VenueName:               "未定",
		LiveStartTime:           "--:--",
		ImageURLs:               []string{"https://attachments.timetreeapp.com/tt-flyer.jpg", "https://attachments.timetreeapp.com/tt-table.jpg"},
		SourceTweetURL:          "https://timetr.ee/p/ribbon_clock/3072473058519965659",
		PreserveExisting:        true,
		RequireMatchForFallback: true,
	})
	if err != nil {
		t.Fatalf("ApplyAddSession TimeTree: %v", err)
	}

	afterX, idX, err := ApplyAddSession(afterTT, AddSessionOptions{
		Date:             "2026-12-02",
		Title:            "POLAROID - FREE -",
		VenueName:        "原宿RUIDO",
		VenueCanonicalID: "venue:harajuku-ruido",
		LiveStartTime:    "18:25",
		LiveEndTime:      "18:45",
		BenefitStartTime: "18:50",
		BenefitEndTime:   "19:50",
		Booth:            "並行A",
		ImageURLs:        []string{"https://pbs.twimg.com/media/HXuoS23agAArPHA.jpg?name=large", "https://pbs.twimg.com/media/HYYPz_1bYAA9bh-.jpg?name=large"},
		SourceTweetURL:   "https://x.com/Ribbon_Clock/status/2124480514828415477",
	})
	if err != nil || idX != idTT {
		t.Fatalf("expected merge into %s, got id=%s err=%v", idTT, idX, err)
	}

	var doc struct {
		Sessions []struct {
			Title          string `json:"title"`
			SourceTweetURL string `json:"source_tweet_url"`
			SourceRefs     []struct {
				Type string `json:"type"`
			} `json:"source_refs"`
			Images []struct {
				URL string `json:"url"`
			} `json:"images"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal(afterX, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Sessions) != 1 {
		t.Fatalf("expected 1 merged session, got %d", len(doc.Sessions))
	}
	got := doc.Sessions[0]
	if got.Title != "POLAROID - FREE -" {
		t.Fatalf("expected TimeTree placeholder title ライブ@原宿 to be replaced, got %q", got.Title)
	}
	if got.SourceTweetURL != "https://x.com/Ribbon_Clock/status/2124480514828415477" {
		t.Fatalf("expected X source_tweet_url, got %q", got.SourceTweetURL)
	}
	if len(got.SourceRefs) != 2 {
		t.Fatalf("expected both timetree_event and x_post refs, got %+v", got.SourceRefs)
	}
}

func TestApplyAddSession_OverwriteReplacesCorruptedSessionFieldsAndImages(t *testing.T) {
	corrupted := []byte(`{
  "schema_version": 1,
  "timezone": "Asia/Tokyo",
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
}`)

	updated, sid, err := ApplyAddSession(corrupted, AddSessionOptions{
		TargetSessionID:  "20261205-1",
		Overwrite:        true,
		Date:             "2026-12-05",
		Title:            "はなまるっ Vol.162～全組30分SP～",
		VenueName:        "浅草VAMPKIN",
		VenueCanonicalID: "venue:浅草vampkin",
		LiveStartTime:    "14:35",
		LiveEndTime:      "15:05",
		BenefitStartTime: "15:10",
		BenefitEndTime:   "16:10",
		Booth:            "並行C",
		TicketURL:        "https://ticketdive.com/event/hanamaru_162",
		ImageURLs: []string{
			"https://pbs.twimg.com/media/HYt6aY5aEAAloBC.jpg?name=large",
			"https://pbs.twimg.com/media/HYt6aY3bgAABXPU.jpg?name=large",
		},
		SourceTweetURL:  "https://x.com/Ribbon_Clock/status/2128987719636238345",
		PhotoSong:       "歌は甘い砂糖菓子",
		PhotoSongNumber: 1,
		PhotoDevice:     "photo_ok",
	})
	if err != nil {
		t.Fatalf("ApplyAddSession Overwrite: %v", err)
	}
	if sid != "20261205-1" {
		t.Fatalf("expected existing session id 20261205-1, got %s", sid)
	}

	var doc struct {
		Sessions []struct {
			ID    string `json:"id"`
			Title string `json:"title"`
			Venue struct {
				Name        string `json:"name"`
				CanonicalID string `json:"canonical_id"`
			} `json:"venue"`
			ImageURL       string `json:"image_url"`
			SourceTweetURL string `json:"source_tweet_url"`
			Images         []struct {
				URL string `json:"url"`
			} `json:"images"`
			SourceRefs []struct {
				SourceID string `json:"source_id"`
			} `json:"source_refs"`
			Photo *struct {
				SongNumber int `json:"song_number"`
			} `json:"photo"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal(updated, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Sessions) != 1 {
		t.Fatalf("expected 1 overwritten session, got %d", len(doc.Sessions))
	}
	got := doc.Sessions[0]
	if got.Title != "はなまるっ Vol.162～全組30分SP～" || got.Venue.Name != "浅草VAMPKIN" {
		t.Fatalf("expected title/venue replaced, got title=%q venue=%q", got.Title, got.Venue.Name)
	}
	if got.ImageURL != "https://pbs.twimg.com/media/HYt6aY5aEAAloBC.jpg?name=large" || len(got.Images) != 2 {
		t.Fatalf("expected wrong image replaced cleanly by 2 new images, got %q %+v", got.ImageURL, got.Images)
	}
	if got.SourceTweetURL != "https://x.com/Ribbon_Clock/status/2128987719636238345" || len(got.SourceRefs) != 1 || got.SourceRefs[0].SourceID != "2128987719636238345" {
		t.Fatalf("expected stale source refs replaced cleanly, got %q %+v", got.SourceTweetURL, got.SourceRefs)
	}
	if got.Photo == nil || got.Photo.SongNumber != 1 {
		t.Fatalf("expected photo song_number=1, got %+v", got.Photo)
	}
}
