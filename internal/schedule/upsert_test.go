package schedule

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/AobaIwaki123/taite-board/internal/resolve"
)

func TestUpsertPreservesSeparateSessions(t *testing.T) {
	raw := []byte(`{"schema_version":1,"timezone":"Asia/Tokyo","sessions":[{"id":"20261123-1","date":"2026-11-23","title":"公演","session_name":"1部","venue":{"canonical_id":"venue:hall","name":"Hall"},"live":{"start_time":"12:00"},"benefit":{"type":"並行","start_time":"--:--"}}]}`)
	for _, tc := range []struct {
		name string
		opts AddSessionOptions
	}{
		{"part", AddSessionOptions{Date: "2026-11-23", Title: "公演", SessionName: "2部", VenueName: "Hall", VenueCanonicalID: "venue:hall", LiveStartTime: "12:00"}},
		{"time", AddSessionOptions{Date: "2026-11-23", Title: "公演", VenueName: "Hall", VenueCanonicalID: "venue:hall", LiveStartTime: "13:00"}},
		{"venue", AddSessionOptions{Date: "2026-11-23", Title: "公演", VenueName: "Other", VenueCanonicalID: "venue:other", LiveStartTime: "12:00"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, id, err := ApplyAddSession(raw, tc.opts)
			if err != nil || id != "20261123-2" {
				t.Fatalf("id=%q err=%v", id, err)
			}
			var d struct {
				Sessions []json.RawMessage `json:"sessions"`
			}
			if err := json.Unmarshal(out, &d); err != nil || len(d.Sessions) != 2 {
				t.Fatalf("sessions=%d err=%v", len(d.Sessions), err)
			}
		})
	}
}

func TestUpsertAmbiguousRequiresTargetAndExactTimeMatches(t *testing.T) {
	raw := []byte(`{"schema_version":1,"timezone":"Asia/Tokyo","sessions":[{"id":"20261123-1","date":"2026-11-23","title":"昼公演","session_name":"1部","venue":{"canonical_id":"venue:hall","name":"Hall"},"live":{"start_time":"12:00"},"benefit":{"type":"並行","start_time":"--:--"}},{"id":"20261123-2","date":"2026-11-23","title":"夜公演","session_name":"2部","venue":{"canonical_id":"venue:hall","name":"Hall"},"live":{"start_time":"18:00"},"benefit":{"type":"並行","start_time":"--:--"}}]}`)
	if _, _, err := ApplyAddSession(raw, AddSessionOptions{Date: "2026-11-23", Title: "撮影可能"}); !errors.Is(err, ErrAmbiguousSession) {
		t.Fatalf("expected ambiguity, got %v", err)
	}
	for _, opts := range []AddSessionOptions{
		{Date: "2026-11-23", TargetSessionID: "20261123-2", PhotoRule: "撮影可能"},
		{Date: "2026-11-23", LiveStartTime: "18:00", PhotoRule: "撮影可能"},
	} {
		_, id, err := ApplyAddSession(raw, opts)
		if err != nil || id != "20261123-2" {
			t.Fatalf("id=%s err=%v", id, err)
		}
	}
}

func TestSourcePriorityUsesPerPostInformation(t *testing.T) {
	raw := []byte(`{"schema_version":1,"timezone":"Asia/Tokyo","sessions":[]}`)
	thin := AddSessionOptions{Date: "2026-11-23", Title: "ライブ出演 (2026-11-23)", VenueName: "未定", SourceTweetURL: "https://x.com/group/status/111"}
	first, _, err := ApplyAddSession(raw, thin)
	if err != nil {
		t.Fatal(err)
	}
	detail := AddSessionOptions{Date: "2026-11-23", Title: "詳細告知", VenueName: "Hall", LiveStartTime: "12:00", LiveEndTime: "12:20", TicketURL: "https://example.org/ticket", SourceTweetURL: "https://x.com/group/status/222"}
	second, _, err := ApplyAddSession(first, detail)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Sessions []map[string]interface{} `json:"sessions"`
	}
	if err := json.Unmarshal(second, &doc); err != nil {
		t.Fatal(err)
	}
	s := doc.Sessions[0]
	if stringField(s, "source_tweet_url") != detail.SourceTweetURL {
		t.Fatalf("wrong source: %v", s)
	}
	third, _, err := ApplyAddSession(second, AddSessionOptions{Date: "2026-11-23", SourceTweetURL: "https://x.com/group/status/333", PhotoRule: "撮影可能"})
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(third, &doc); err != nil {
		t.Fatal(err)
	}
	if stringField(doc.Sessions[0], "source_tweet_url") != detail.SourceTweetURL {
		t.Fatal("less detailed source replaced detailed source")
	}
}

func TestReconcilePromotesMoreDetailedSource(t *testing.T) {
	r, err := resolve.NewResolver("")
	if err != nil {
		t.Fatal(err)
	}
	dst := map[string]interface{}{"title": "ライブ出演 (2026-11-23)", "source_tweet_url": "https://x.com/group/status/111", "venue": map[string]interface{}{"name": "未定"}}
	src := map[string]interface{}{"title": "公演", "source_tweet_url": "https://x.com/group/status/222", "venue": map[string]interface{}{"name": "Hall"}, "live": map[string]interface{}{"start_time": "12:00"}}
	mergeReconciledSessions(dst, src, r)
	if stringField(dst, "source_tweet_url") != "https://x.com/group/status/222" {
		t.Fatalf("wrong source: %#v", dst)
	}
}

func TestUpsertActiveTimeTreeDistinctSlotVsGuards(t *testing.T) {
	base := []byte(`{"schema_version":1,"timezone":"Asia/Tokyo","sessions":[
		{"id":"20261220-1","date":"2026-12-20","title":"ライブ予定","venue":{"canonical_id":"venue:未定","name":"未定"},"live":{"start_time":"--:--"},"benefit":{"type":"並行","start_time":"--:--"},"source_refs":[{"type":"timetree_event","source_id":"ev1"}]}
	]}`)

	// Active ev1 + new ev2 -> creates 20261220-2 without ambiguity.
	out, newID, err := ApplyAddSession(base, AddSessionOptions{
		Date:                    "2026-12-20",
		Title:                   "ライブ予定",
		VenueName:               "未定",
		RequireMatchForFallback: true,
		IncomingTimeTreeEventID: "ev2",
		ActiveTimeTreeEventIDs:  map[string]bool{"ev1": true, "ev2": true},
		SourceTweetURL:          "https://timetr.ee/p/cal/ev2",
	})
	if err != nil || newID != "20261220-2" {
		t.Fatalf("expected 20261220-2, got id=%q err=%v", newID, err)
	}

	// Guard: Overwrite without TargetSessionID on two-session date must still return ErrAmbiguousSession.
	if _, _, err := ApplyAddSession(out, AddSessionOptions{
		Date:                    "2026-12-20",
		Title:                   "新公演",
		VenueName:               "渋谷",
		Overwrite:               true,
		IncomingTimeTreeEventID: "ev2",
		ActiveTimeTreeEventIDs:  map[string]bool{"ev1": true, "ev2": true},
	}); !errors.Is(err, ErrAmbiguousSession) {
		t.Fatalf("expected ErrAmbiguousSession for untargeted Overwrite, got %v", err)
	}

	// Guard: If ev1 is missing from ActiveTimeTreeEventIDs, ev3 must still fail as ambiguous.
	if _, _, err := ApplyAddSession(base, AddSessionOptions{
		Date:                    "2026-12-20",
		Title:                   "ライブ予定",
		VenueName:               "未定",
		RequireMatchForFallback: true,
		IncomingTimeTreeEventID: "ev3",
		ActiveTimeTreeEventIDs:  map[string]bool{"ev3": true},
	}); !errors.Is(err, ErrAmbiguousSession) {
		t.Fatalf("expected ErrAmbiguousSession when ev1 inactive, got %v", err)
	}
}

func TestBuzzTicketPlatformAndLiveSchedulePlaceholderReplacement(t *testing.T) {
	if got := detectTicketPlatform("https://buzz-ticket.com/e/vderpzvrzq"); got != "BuzzTicket" {
		t.Fatalf("detectTicketPlatform = %q, want BuzzTicket", got)
	}
	if !isPlaceholderTitle("ライブ予定【日暮里】") {
		t.Fatal("expected ライブ予定【日暮里】 to be treated as placeholder title")
	}
	raw := []byte(`{"schema_version":1,"timezone":"Asia/Tokyo","sessions":[{"id":"20261211-1","date":"2026-12-11","title":"ライブ予定【日暮里】","venue":{"canonical_id":"venue:未定","name":"未定"},"live":{"start_time":"--:--"},"benefit":{"type":"並行","start_time":"--:--"}}]}`)
	out, id, err := ApplyAddSession(raw, AddSessionOptions{
		Date:            "2026-12-11",
		TargetSessionID: "20261211-1",
		Title:           "アイドル道場",
		VenueName:       "渋谷VIDENT",
		TicketURL:       "https://buzz-ticket.com/e/vderpzvrzq",
	})
	if err != nil || id != "20261211-1" {
		t.Fatalf("unexpected error/id: %s %v", id, err)
	}
	var doc struct {
		Sessions []struct {
			Title  string `json:"title"`
			Ticket struct {
				Platform string `json:"platform"`
			} `json:"ticket"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Sessions[0].Title != "アイドル道場" || doc.Sessions[0].Ticket.Platform != "BuzzTicket" {
		t.Fatalf("unexpected updated session: %+v", doc.Sessions[0])
	}
}

func TestTicketDiveLowestPriority_DoesNotOverwriteCuratedAndYieldsToTimeTree(t *testing.T) {
	curated := []byte(`{"schema_version":1,"timezone":"Asia/Tokyo","sessions":[{
		"id":"20261208-1",
		"date":"2026-12-08",
		"title":"KAWAII PARTY",
		"venue":{"canonical_id":"venue:スターラウンジ","name":"スターラウンジ"},
		"live":{"start_time":"18:20","end_time":"18:45"},
		"benefit":{"type":"並行","start_time":"19:00","end_time":"20:00"},
		"ticket":{"platform":"TicketDive","url":"https://ticketdive.com/event/KP_1208","prices":[{"tier":"前方","price":"¥3,000","amount":3000}]},
		"image_url":"https://pbs.twimg.com/media/curated.jpg?name=large",
		"images":[{"type":"flyer","label":"告知画像","url":"https://pbs.twimg.com/media/curated.jpg?name=large"}],
		"special_notes":"Curated X Note",
		"source_tweet_url":"https://x.com/ribbon_clock/status/2128096855318024460",
		"source_refs":[{"type":"x_post","source_id":"2128096855318024460","url":"https://x.com/ribbon_clock/status/2128096855318024460"}]
	}]}`)

	// Low-priority TicketDive backfill must leave curated fields, notes, and images untouched.
	afterTD, id, err := ApplyAddSession(curated, AddSessionOptions{
		TargetSessionID:   "20261208-1",
		Date:              "2026-12-08",
		Title:             "12/8(火) KAWAII PARTY",
		VenueName:         "チェルシーホテル / スターラウンジ",
		LiveStartTime:     "15:20",
		TicketURL:         "https://ticketdive.com/event/KP_1208",
		ImageURL:          "https://storage.googleapis.com/playyte-ticket-prod_event/thumb.webp",
		SpecialNotes:      "イベント OPEN 15:00 / START 15:20",
		SourceTweetURL:    "https://ticketdive.com/event/KP_1208",
		PreserveExisting:  true,
		LowPrioritySource: true,
	})
	if err != nil || id != "20261208-1" {
		t.Fatalf("unexpected error/id: %s %v", id, err)
	}
	var doc struct {
		Sessions []struct {
			Title string `json:"title"`
			Venue struct {
				Name string `json:"name"`
			} `json:"venue"`
			Live struct {
				StartTime string `json:"start_time"`
			} `json:"live"`
			SpecialNotes string `json:"special_notes"`
			Images       []struct {
				URL string `json:"url"`
			} `json:"images"`
			SourceRefs []map[string]interface{} `json:"source_refs"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal(afterTD, &doc); err != nil {
		t.Fatal(err)
	}
	s := doc.Sessions[0]
	if s.Title != "KAWAII PARTY" || s.Venue.Name != "スターラウンジ" || s.Live.StartTime != "18:20" {
		t.Fatalf("curated session overwritten by low-priority source: %+v", s)
	}
	if s.SpecialNotes != "Curated X Note" {
		t.Fatalf("curated special_notes polluted: %q", s.SpecialNotes)
	}
	if len(s.Images) != 1 || s.Images[0].URL != "https://pbs.twimg.com/media/curated.jpg?name=large" {
		t.Fatalf("curated images polluted by low-priority thumb: %+v", s.Images)
	}
	if len(s.SourceRefs) != 2 || s.SourceRefs[1]["type"] != "ticketdive_event" {
		t.Fatalf("expected ticketdive_event appended to source_refs, got %+v", s.SourceRefs)
	}

	// Conversely, a TicketDive-only session is upgraded by TimeTree even with PreserveExisting=true.
	tdOnly := []byte(`{"schema_version":1,"timezone":"Asia/Tokyo","sessions":[{
		"id":"20261209-1",
		"date":"2026-12-09",
		"title":"NEO IDOLEGION FREELIVE Vol.153",
		"venue":{"canonical_id":"venue:shinjuku-dhnoa","name":"新宿DHNoA"},
		"live":{"start_time":"--:--","end_time":""},
		"benefit":{"type":"並行","start_time":"--:--"},
		"ticket":{"platform":"TicketDive","url":"https://ticketdive.com/event/idolegion153","prices":[{"tier":"一般","price":"¥0","amount":0}]},
		"special_notes":"イベント OPEN 15:30 / START 15:40",
		"source_refs":[{"type":"ticketdive_event","source_id":"idolegion153","url":"https://ticketdive.com/event/idolegion153"}]
	}]}`)
	afterTT, id2, err := ApplyAddSession(tdOnly, AddSessionOptions{
		TargetSessionID:  "20261209-1",
		Date:             "2026-12-09",
		Title:            "NEO IDOLEGION FREELIVE Vol.153 (公式)",
		VenueName:        "新宿DHNoA",
		VenueCanonicalID: "venue:shinjuku-dhnoa",
		LiveStartTime:    "19:15",
		LiveEndTime:      "19:35",
		SpecialNotes:     "公式入場特典あり",
		SourceTweetURL:   "https://timetr.ee/p/ribbon_clock/tt1",
		PreserveExisting: true,
	})
	if err != nil || id2 != "20261209-1" {
		t.Fatalf("unexpected TimeTree upgrade error/id: %s %v", id2, err)
	}
	var doc2 struct {
		Sessions []struct {
			Title string `json:"title"`
			Live  struct {
				StartTime string `json:"start_time"`
			} `json:"live"`
			SpecialNotes string `json:"special_notes"`
			Ticket       struct {
				URL string `json:"url"`
			} `json:"ticket"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal(afterTT, &doc2); err != nil {
		t.Fatal(err)
	}
	s2 := doc2.Sessions[0]
	if s2.Title != "NEO IDOLEGION FREELIVE Vol.153 (公式)" || s2.Live.StartTime != "19:15" {
		t.Fatalf("TimeTree should upgrade TicketDive-only session, got %+v", s2)
	}
	if !strings.HasPrefix(s2.SpecialNotes, "公式入場特典あり") || s2.Ticket.URL != "https://ticketdive.com/event/idolegion153" {
		t.Fatalf("expected curated note prepended and ticket url kept, got %+v", s2)
	}

	// Curated session with concrete live time and empty special_notes must stay free of low-priority backfill noise.
	curatedEmptyNotes := []byte(`{"schema_version":1,"timezone":"Asia/Tokyo","sessions":[{
		"id":"20261221-1",
		"date":"2026-12-21",
		"title":"KAWAII PARTY",
		"venue":{"canonical_id":"venue:viblue-ebisu","name":"Viblue Ebisu"},
		"live":{"start_time":"14:40","end_time":"15:00"},
		"benefit":{"type":"並行","start_time":"15:10"},
		"ticket":{"platform":"TicketDive","url":"https://ticketdive.com/event/KP__1221","prices":[]},
		"special_notes":"",
		"source_refs":[{"type":"x_post","source_id":"2128663075876381175","url":"https://x.com/ribbon_clock/status/2128663075876381175"}]
	}]}`)
	afterEmptyNotes, _, err := ApplyAddSession(curatedEmptyNotes, AddSessionOptions{
		TargetSessionID:   "20261221-1",
		Date:              "2026-12-21",
		Title:             "KAWAII PARTY",
		VenueName:         "ViBlue EBISU",
		SpecialNotes:      "イベント OPEN 13:45 / START 14:00 / 変更の可能性あり",
		SourceTweetURL:    "https://ticketdive.com/event/KP__1221",
		PreserveExisting:  true,
		LowPrioritySource: true,
	})
	if err != nil {
		t.Fatalf("ApplyAddSession empty-notes check failed: %v", err)
	}
	var doc3 struct {
		Sessions []struct {
			SpecialNotes string `json:"special_notes"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal(afterEmptyNotes, &doc3); err != nil {
		t.Fatal(err)
	}
	if doc3.Sessions[0].SpecialNotes != "" {
		t.Fatalf("expected curated empty special_notes untouched, got %q", doc3.Sessions[0].SpecialNotes)
	}
}

func TestXPostOverwritesRoughTimeTreeTitleAndTimeTreeCannotRevertIt(t *testing.T) {
	ttBase := []byte(`{"schema_version":1,"timezone":"Asia/Tokyo","sessions":[{
		"id":"20261215-1",
		"date":"2026-12-15",
		"title":"渋谷ライブ",
		"venue":{"canonical_id":"venue:spotify-o-nest","name":"渋谷 Spotify O-nest"},
		"live":{"start_time":"12:00","end_time":"12:20"},
		"benefit":{"type":"並行","start_time":"--:--"},
		"ticket":{"platform":"","url":null,"prices":[]},
		"source_refs":[{"type":"timetree_event","source_id":"tt-1215","url":"https://timetr.ee/p/ribbon_clock/tt-1215"}]
	}]}`)

	// 1. X post arrives with official event title -> MUST overwrite rough non-placeholder TimeTree title.
	afterX, id, err := ApplyAddSession(ttBase, AddSessionOptions{
		Date:             "2026-12-15",
		Title:            "IDOL MiX JUICE 2026 Winter Special",
		VenueName:        "渋谷 Spotify O-nest",
		VenueCanonicalID: "venue:spotify-o-nest",
		LiveStartTime:    "12:00",
		LiveEndTime:      "12:20",
		SourceTweetURL:   "https://x.com/Ribbon_Clock/status/2130000000000000001",
	})
	if err != nil || id != "20261215-1" {
		t.Fatalf("ApplyAddSession X merge failed: id=%q err=%v", id, err)
	}
	var doc struct {
		Sessions []struct {
			Title string `json:"title"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal(afterX, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Sessions[0].Title != "IDOL MiX JUICE 2026 Winter Special" {
		t.Fatalf("expected X title to overwrite rough TimeTree title, got %q", doc.Sessions[0].Title)
	}

	// 2. Guard: Subsequent TimeTree sync MUST NOT overwrite the X title back to TimeTree's rough title.
	afterTTAgain, _, err := ApplyAddSession(afterX, AddSessionOptions{
		TargetSessionID:  "20261215-1",
		Date:             "2026-12-15",
		Title:            "渋谷ライブ 改め",
		VenueName:        "渋谷 Spotify O-nest",
		VenueCanonicalID: "venue:spotify-o-nest",
		LiveStartTime:    "12:00",
		SourceTweetURL:   "https://timetr.ee/p/ribbon_clock/tt-1215",
		PreserveExisting: true,
	})
	if err != nil {
		t.Fatalf("ApplyAddSession TimeTree re-sync failed: %v", err)
	}
	if err := json.Unmarshal(afterTTAgain, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Sessions[0].Title != "IDOL MiX JUICE 2026 Winter Special" {
		t.Fatalf("TimeTree must not overwrite X title, got %q", doc.Sessions[0].Title)
	}

	// 3. Guard: Placeholder X title ("ライブ出演 (2026-12-15)") must NOT overwrite TimeTree concrete title.
	afterPlaceholderX, _, err := ApplyAddSession(ttBase, AddSessionOptions{
		Date:             "2026-12-15",
		Title:            "ライブ出演 (2026-12-15)",
		VenueName:        "渋谷 Spotify O-nest",
		VenueCanonicalID: "venue:spotify-o-nest",
		LiveStartTime:    "12:00",
		SourceTweetURL:   "https://x.com/Ribbon_Clock/status/2130000000000000002",
	})
	if err != nil {
		t.Fatalf("ApplyAddSession placeholder X failed: %v", err)
	}
	if err := json.Unmarshal(afterPlaceholderX, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Sessions[0].Title != "渋谷ライブ" {
		t.Fatalf("placeholder X title must not clobber TimeTree concrete title, got %q", doc.Sessions[0].Title)
	}
}

func TestUpsertTentativeToConcreteTime(t *testing.T) {
	// 1. Positive Case: Tentative session with start_time only -> updated with concrete times because of same ticket URL
	raw := []byte(`{"schema_version":1,"timezone":"Asia/Tokyo","sessions":[{
		"id":"20261227-1",
		"date":"2026-12-27",
		"title":"IDOL PRIME -powered by gekimori- Vol.15",
		"venue":{"canonical_id":"venue:日暮里ネコシアター","name":"日暮里ネコシアター"},
		"live":{"start_time":"10:00","end_time":""},
		"benefit":{"type":"並行","start_time":"--:--","end_time":""},
		"ticket":{"platform":"LivePocket","url":"https://livepocket.jp/e/iprime_15"}
	}]}`)

	opts := AddSessionOptions{
		Date:             "2026-12-27",
		Title:            "IDOL PRIME -powered by gekimori- Vol.15",
		VenueName:        "日暮里ネコシアター",
		VenueCanonicalID: "venue:日暮里ネコシアター",
		LiveStartTime:    "17:05",
		LiveEndTime:      "17:35",
		BenefitStartTime: "17:45",
		BenefitEndTime:   "18:45",
		TicketURL:        "https://livepocket.jp/e/iprime_15",
	}

	out, id, err := ApplyAddSession(raw, opts)
	if err != nil {
		t.Fatalf("failed to apply add session: %v", err)
	}
	if id != "20261227-1" {
		t.Fatalf("expected to merge into 20261227-1, got %s", id)
	}

	var doc struct {
		Sessions []struct {
			ID   string `json:"id"`
			Live struct {
				StartTime string `json:"start_time"`
				EndTime   string `json:"end_time"`
			} `json:"live"`
			Benefit struct {
				StartTime string `json:"start_time"`
				EndTime   string `json:"end_time"`
			} `json:"benefit"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Sessions) != 1 {
		t.Fatalf("expected 1 session, got %d", len(doc.Sessions))
	}
	s := doc.Sessions[0]
	if s.Live.StartTime != "17:05" || s.Live.EndTime != "17:35" || s.Benefit.StartTime != "17:45" || s.Benefit.EndTime != "18:45" {
		t.Fatalf("unexpected merged times: %+v", s)
	}

	// 2. Negative Case: Distinct session labels (1部 vs 2部) must NOT merge even with same ticket URL
	raw2 := []byte(`{"schema_version":1,"timezone":"Asia/Tokyo","sessions":[{
		"id":"20261227-1",
		"date":"2026-12-27",
		"title":"IDOL PRIME -powered by gekimori- Vol.15",
		"session_name":"1部",
		"venue":{"canonical_id":"venue:日暮里ネコシアター","name":"日暮里ネコシアター"},
		"live":{"start_time":"10:00","end_time":""},
		"benefit":{"type":"並行","start_time":"--:--","end_time":""},
		"ticket":{"platform":"LivePocket","url":"https://livepocket.jp/e/iprime_15"}
	}]}`)

	opts2 := AddSessionOptions{
		Date:             "2026-12-27",
		Title:            "IDOL PRIME -powered by gekimori- Vol.15",
		SessionName:      "2部",
		VenueName:        "日暮里ネコシアター",
		VenueCanonicalID: "venue:日暮里ネコシアター",
		LiveStartTime:    "17:05",
		LiveEndTime:      "17:35",
		BenefitStartTime: "17:45",
		BenefitEndTime:   "18:45",
		TicketURL:        "https://livepocket.jp/e/iprime_15",
	}

	out2, id2, err := ApplyAddSession(raw2, opts2)
	if err != nil {
		t.Fatalf("failed to apply add session: %v", err)
	}
	if id2 != "20261227-2" {
		t.Fatalf("expected to create new session 20261227-2, got %s", id2)
	}
	if err := json.Unmarshal(out2, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Sessions) != 2 {
		t.Fatalf("expected 2 sessions, got %d", len(doc.Sessions))
	}

	// 3. Negative Case: Different venues must NOT merge even with same ticket URL
	raw3 := []byte(`{"schema_version":1,"timezone":"Asia/Tokyo","sessions":[{
		"id":"20261227-1",
		"date":"2026-12-27",
		"title":"IDOL PRIME -powered by gekimori- Vol.15",
		"venue":{"canonical_id":"venue:日暮里ネコシアター","name":"日暮里ネコシアター"},
		"live":{"start_time":"10:00","end_time":""},
		"benefit":{"type":"並行","start_time":"--:--","end_time":""},
		"ticket":{"platform":"LivePocket","url":"https://livepocket.jp/e/iprime_15"}
	}]}`)

	opts3 := AddSessionOptions{
		Date:             "2026-12-27",
		Title:            "IDOL PRIME -powered by gekimori- Vol.15",
		VenueName:        "渋谷VIDENT",
		VenueCanonicalID: "venue:渋谷vident",
		LiveStartTime:    "17:05",
		LiveEndTime:      "17:35",
		BenefitStartTime: "17:45",
		BenefitEndTime:   "18:45",
		TicketURL:        "https://livepocket.jp/e/iprime_15",
	}

	out3, id3, err := ApplyAddSession(raw3, opts3)
	if err != nil {
		t.Fatalf("failed to apply add session: %v", err)
	}
	if id3 != "20261227-2" {
		t.Fatalf("expected to create new session 20261227-2, got %s", id3)
	}
	if err := json.Unmarshal(out3, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Sessions) != 2 {
		t.Fatalf("expected 2 sessions, got %d", len(doc.Sessions))
	}
}
