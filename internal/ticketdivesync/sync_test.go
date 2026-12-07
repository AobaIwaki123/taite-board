package ticketdivesync

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/AobaIwaki123/taite-board/internal/gcs"
	"github.com/AobaIwaki123/taite-board/internal/groups"
	"github.com/AobaIwaki123/taite-board/internal/source/ticketdive"
)

type fakeArtistSource struct {
	artists map[string]ticketdive.ArtistDetail
	events  map[string]ticketdive.Event
	errs    map[string]error
}

func (s *fakeArtistSource) GetArtist(_ context.Context, id string) (ticketdive.ArtistDetail, error) {
	if err := s.errs["artist:"+id]; err != nil {
		return ticketdive.ArtistDetail{}, err
	}
	return s.artists[id], nil
}

func (s *fakeArtistSource) GetEvent(_ context.Context, id string) (ticketdive.Event, error) {
	if err := s.errs["event:"+id]; err != nil {
		return ticketdive.Event{}, err
	}
	ev, ok := s.events[id]
	if !ok {
		return ticketdive.Event{}, errors.New("not found")
	}
	return ev, nil
}

type fakeObject struct {
	data       []byte
	generation int
}

type fakeStore struct {
	objects   map[string]fakeObject
	failFirst bool
	writes    int
}

func (s *fakeStore) GetObjectVersion(_ context.Context, _, object string) ([]byte, string, error) {
	v, ok := s.objects[object]
	if !ok {
		return nil, "", gcs.ErrObjectNotFound
	}
	return append([]byte(nil), v.data...), strconv.Itoa(v.generation), nil
}

func (s *fakeStore) PutObjectIfGeneration(_ context.Context, _, object, _, _ string, data []byte, gen string) error {
	v := s.objects[object]
	if s.failFirst {
		s.failFirst = false
		v.generation++
		s.objects[object] = v
		return gcs.ErrGenerationMismatch
	}
	if gen != strconv.Itoa(v.generation) {
		return gcs.ErrGenerationMismatch
	}
	v.generation++
	v.data = append([]byte(nil), data...)
	s.objects[object] = v
	s.writes++
	return nil
}

func TestRun_AddsTicketDiveOnlyUpgradesPlaceholderAndPreservesCurated(t *testing.T) {
	initial := []byte(`{
		"schema_version": 1,
		"generated_at": "2026-12-07T00:00:00Z",
		"timezone": "Asia/Tokyo",
		"target_group": {"name": "リボンクロック", "short_name": "リボクロ"},
		"sessions": [
			{
				"id": "20260103-1",
				"date": "2026-01-03",
				"day_of_week": "土",
				"title": "うぇい⤴うぇい⤴セッション in東京",
				"venue": {"canonical_id": "venue:aoyama-rizm", "name": "青山RiZM"},
				"live": {"start_time": "18:30", "end_time": "18:50", "stage": null},
				"benefit": {"type": "並行", "start_time": "20:10", "end_time": "21:30", "booth": ""},
				"ticket": {"platform": "TicketDive", "url": "https://ticketdive.com/event/mint0103", "prices": []},
				"source_refs": [{"type": "x_post", "source_id": "old-post"}]
			},
			{
				"id": "20261208-1",
				"date": "2026-12-08",
				"day_of_week": "火",
				"title": "KAWAII PARTY",
				"venue": {"canonical_id": "venue:スターラウンジ", "name": "スターラウンジ"},
				"live": {"start_time": "18:20", "end_time": "18:45", "stage": null},
				"benefit": {"type": "並行", "start_time": "19:00", "end_time": "20:00", "booth": ""},
				"ticket": {"platform": "TicketDive", "url": "https://ticketdive.com/event/KP_1208", "prices": []},
				"image_url": "https://pbs.twimg.com/media/curated.jpg?name=large",
				"images": [{"type": "flyer", "label": "告知画像", "url": "https://pbs.twimg.com/media/curated.jpg?name=large"}],
				"special_notes": "Curated note",
				"source_tweet_url": "https://x.com/ribbon_clock/status/2128096855318024460",
				"source_refs": [{"type": "x_post", "source_id": "2128096855318024460", "url": "https://x.com/ribbon_clock/status/2128096855318024460"}]
			},
			{
				"id": "20270103-1",
				"date": "2027-01-03",
				"day_of_week": "日",
				"title": "ライブ予定",
				"venue": {"canonical_id": "venue:未定", "name": "未定"},
				"live": {"start_time": "--:--", "end_time": "", "stage": null},
				"benefit": {"type": "並行", "start_time": "--:--", "end_time": "", "booth": ""},
				"ticket": {"platform": "", "url": null, "prices": []},
				"source_refs": [{"type": "timetree_event", "source_id": "tt-jan3", "url": "https://timetr.ee/p/ribbon_clock/tt-jan3"}]
			}
		]
	}`)

	src := &fakeArtistSource{
		artists: map[string]ticketdive.ArtistDetail{
			"J3RPVcLyTmMvWcXgs7dd": {
				ID:   "J3RPVcLyTmMvWcXgs7dd",
				Name: "リボンクロック",
				Events: []ticketdive.ArtistEvent{
					{ID: "KP1208", Slug: "KP_1208", Title: "12/8(火) KAWAII PARTY", StartAt: "2026-12-08T06:20:00.000Z", VenueName: "チェルシーホテル / スターラウンジ"},
					{ID: "ID153", Slug: "idolegion153", Title: "『NEO IDOLEGION FREELIVE Vol.153』", StartAt: "2026-12-09T06:40:00.000Z", VenueName: "DHNoA"},
					{ID: "MINT103", Slug: "mint0103", Title: "うぇい⤴︎うぇい⤴︎セッション　in東京", StartAt: "2027-01-03T09:30:00.000Z", VenueName: "青山RiZM"},
				},
			},
		},
		events: map[string]ticketdive.Event{
			"idolegion153": {
				ID: "ID153", Slug: "idolegion153", Name: "『NEO IDOLEGION FREELIVE Vol.153』",
				Detail: "【会場】新宿DHNoA\n【料金】一般¥0 / 優先¥2,000",
				Stages: []ticketdive.Stage{{OpenAt: "2026-12-09T06:30:00.000Z", StartAt: "2026-12-09T06:40:00.000Z", Venue: ticketdive.Venue{Name: "DHNoA"}}},
				Images: []string{"https://example.com/153.webp"},
				TicketGroups: []ticketdive.TicketGroup{{Name: "一般販売", Types: []ticketdive.TicketType{{Name: "優先", Price: 2000}, {Name: "一般", Price: 0}}}},
			},
			"mint0103": {
				ID: "MINT103", Slug: "mint0103", Name: "うぇい⤴︎うぇい⤴︎セッション　in東京",
				Detail: "18:30〜18:50　リボンクロック\n20:10〜21:30　特典会",
				Stages: []ticketdive.Stage{{OpenAt: "2027-01-03T09:10:00.000Z", StartAt: "2027-01-03T09:30:00.000Z", Venue: ticketdive.Venue{Name: "青山RiZM"}}},
				TicketGroups: []ticketdive.TicketGroup{{Name: "一般先着", Types: []ticketdive.TicketType{{Name: "通常", Price: 1000}}}},
			},
		},
		errs: map[string]error{
			"event:KP_1208": errors.New("upstream imageSource object error"),
		},
	}

	store := &fakeStore{
		objects: map[string]fakeObject{
			"data/groups/ribonclock/schedule.json": {data: initial, generation: 1},
		},
		failFirst: true, // exercise CAS retry path
	}

	entry := groups.Entry{
		ID: "ribonclock", Name: "リボンクロック", ShortName: "リボクロ", TicketDiveID: "J3RPVcLyTmMvWcXgs7dd",
		Aliases: []string{"リボンクロック", "リボクロ"},
	}
	summary, err := Run(context.Background(), Options{
		Source:  src,
		Store:   store,
		Bucket:  "taite-board-data",
		Targets: []Target{{ID: "ribonclock", Entry: entry}},
		From:    time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC),
		Until:   time.Date(2027, 3, 1, 0, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	if store.writes != 1 || !summary.Results[0].Written {
		t.Fatalf("expected 1 GCS write after CAS retry, got writes=%d result=%+v", store.writes, summary.Results[0])
	}
	if len(summary.Results[0].Warnings) != 1 || !strings.Contains(summary.Results[0].Warnings[0], "KP_1208") {
		t.Fatalf("expected non-fatal degraded warning for KP_1208, got %+v", summary.Results[0].Warnings)
	}

	var doc struct {
		Sessions []struct {
			ID    string `json:"id"`
			Title string `json:"title"`
			Venue struct {
				Name        string `json:"name"`
				CanonicalID string `json:"canonical_id"`
			} `json:"venue"`
			Live struct {
				StartTime string `json:"start_time"`
			} `json:"live"`
			Benefit struct {
				StartTime string `json:"start_time"`
			} `json:"benefit"`
			Ticket struct {
				URL string `json:"url"`
			} `json:"ticket"`
			SpecialNotes string                   `json:"special_notes"`
			SourceRefs   []map[string]interface{} `json:"source_refs"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal(store.objects["data/groups/ribonclock/schedule.json"].data, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Sessions) != 4 {
		t.Fatalf("expected 4 sessions (1 archived + 1 existing + 1 new + 1 upgraded placeholder), got %d", len(doc.Sessions))
	}
	// 2026-12-08 curated stays intact
	if doc.Sessions[1].Title != "KAWAII PARTY" || doc.Sessions[1].Live.StartTime != "18:20" || doc.Sessions[1].SpecialNotes != "Curated note" {
		t.Fatalf("curated session altered: %+v", doc.Sessions[1])
	}
	// 2026-12-09 TicketDive-only added with --:-- live time and OPEN/START note
	if doc.Sessions[2].ID != "20261209-1" || doc.Sessions[2].Live.StartTime != "--:--" || doc.Sessions[2].Venue.CanonicalID != "venue:shinjuku-dhnoa" {
		t.Fatalf("unexpected TicketDive-only session: %+v", doc.Sessions[2])
	}
	// 2027-01-03 TimeTree placeholder upgraded while keeping timetree_event source_ref
	jan3 := doc.Sessions[3]
	if jan3.ID != "20270103-1" || jan3.Title != "うぇい⤴うぇい⤴セッション in東京" || jan3.Live.StartTime != "18:30" || jan3.Benefit.StartTime != "20:10" || len(jan3.SourceRefs) != 2 {
		t.Fatalf("unexpected upgraded Jan 3 session: %+v", jan3)
	}

	// Second run must be idempotent (0 writes).
	summary2, err := Run(context.Background(), Options{
		Source:  src,
		Store:   store,
		Bucket:  "taite-board-data",
		Targets: []Target{{ID: "ribonclock", Entry: entry}},
		From:    time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC),
		Until:   time.Date(2027, 3, 1, 0, 0, 0, 0, time.UTC),
	})
	if err != nil || store.writes != 1 || summary2.Results[0].Written {
		t.Fatalf("expected idempotent second run with 0 extra writes, writes=%d err=%v result=%+v", store.writes, err, summary2.Results[0])
	}
}

func TestRun_AmbiguousDateRecordedAsConflictWithoutDroppingValidEvents(t *testing.T) {
	initial := []byte(`{
		"schema_version": 1,
		"generated_at": "2026-12-07T00:00:00Z",
		"timezone": "Asia/Tokyo",
		"target_group": {"name": "リボンクロック", "short_name": "リボクロ"},
		"sessions": [
			{
				"id": "20261215-1",
				"date": "2026-12-15",
				"day_of_week": "火",
				"title": "既存ライブ",
				"venue": {"canonical_id": "venue:shinjuku-dhnoa", "name": "新宿DHNoA"},
				"live": {"start_time": "--:--", "end_time": ""},
				"benefit": {"type": "並行", "start_time": "--:--", "end_time": ""},
				"ticket": {"platform": "", "url": null, "prices": []},
				"source_refs": [{"type": "timetree_event", "source_id": "tt-existing"}]
			}
		]
	}`)

	src := &fakeArtistSource{
		artists: map[string]ticketdive.ArtistDetail{
			"J3RPVcLyTmMvWcXgs7dd": {
				ID: "J3RPVcLyTmMvWcXgs7dd",
				Events: []ticketdive.ArtistEvent{
					// Same date & venue as existing non-placeholder session with unrelated title -> triggers ErrAmbiguousSession conflict
					{ID: "AMB", Slug: "amb_1215", Title: "別タイトル公演", StartAt: "2026-12-15T09:00:00.000Z", VenueName: "DHNoA"},
					// Out of date range -> ignored
					{ID: "OLD", Slug: "old_1101", Title: "過去公演", StartAt: "2026-11-01T09:00:00.000Z", VenueName: "DHNoA"},
					// Valid future TicketDive-only event -> still added cleanly
					{ID: "OK", Slug: "ok_1216", Title: "単独新規公演", StartAt: "2026-12-16T09:00:00.000Z", VenueName: "青山RiZM"},
				},
			},
		},
		events: map[string]ticketdive.Event{
			"amb_1215": {ID: "AMB", Slug: "amb_1215", Name: "別タイトル公演", Stages: []ticketdive.Stage{{StartAt: "2026-12-15T09:00:00.000Z", Venue: ticketdive.Venue{Name: "DHNoA"}}}},
			"ok_1216":  {ID: "OK", Slug: "ok_1216", Name: "単独新規公演", Stages: []ticketdive.Stage{{StartAt: "2026-12-16T09:00:00.000Z", Venue: ticketdive.Venue{Name: "青山RiZM"}}}},
		},
	}
	store := &fakeStore{
		objects: map[string]fakeObject{
			"data/groups/ribonclock/schedule.json": {data: initial, generation: 1},
		},
	}
	entry := groups.Entry{ID: "ribonclock", Name: "リボンクロック", TicketDiveID: "J3RPVcLyTmMvWcXgs7dd"}
	summary, err := Run(context.Background(), Options{
		Source:  src,
		Store:   store,
		Bucket:  "taite-board-data",
		Targets: []Target{{ID: "ribonclock", Entry: entry}},
		From:    time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC),
		Until:   time.Date(2027, 3, 1, 0, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	res := summary.Results[0]
	if len(res.Conflicts) != 1 || !strings.Contains(res.Conflicts[0], "amb_1215") {
		t.Fatalf("expected 1 conflict for amb_1215, got %+v", res.Conflicts)
	}
	if !res.Written || res.Changed != 1 {
		t.Fatalf("expected valid ok_1216 still written, got %+v", res)
	}
}
