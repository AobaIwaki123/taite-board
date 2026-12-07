package ticketdivesync

import (
	"testing"

	"github.com/AobaIwaki123/taite-board/internal/groups"
	"github.com/AobaIwaki123/taite-board/internal/resolve"
	"github.com/AobaIwaki123/taite-board/internal/source/ticketdive"
)

func testGroupEntry() groups.Entry {
	return groups.Entry{
		ID:        "ribonclock",
		Name:      "リボンクロック",
		ShortName: "リボクロ",
		Aliases:   []string{"リボンクロック", "リボクロ", "Ribbon_Clock"},
	}
}

func TestExtract_NoGroupSlotInDetailUsesPendingLiveTimeAndExtractsNotesPrices(t *testing.T) {
	resolver, err := resolve.NewResolver("")
	if err != nil {
		t.Fatal(err)
	}
	summary := ticketdive.ArtistEvent{
		ID:        "BnGt9g8QqdaQn3XyXEo8",
		Slug:      "idolegion153",
		Title:     "『NEO IDOLEGION FREELIVE Vol.153』",
		URL:       "https://ticketdive.com/event/idolegion153",
		StartAt:   "2026-12-09T06:40:00.000Z",
		VenueName: "DHNoA",
	}
	detail := &ticketdive.Event{
		ID:   "BnGt9g8QqdaQn3XyXEo8",
		Slug: "idolegion153",
		Name: "『NEO IDOLEGION FREELIVE Vol.153』",
		Detail: `『NEO IDOLEGION FREELIVE Vol.153』
【日程】2026年12月9日(水)
【時間】OPEN15:30 / START15:40
【会場】新宿DHNoA
【料金】一般¥0 / 優先¥2,000 / 最優先¥5,000 当日各+¥500 (別途1D 700円)
【出演】アズラ＝メレク / リボンクロック / 桜かれん
【備考】最優先エリアあり / 優先エリアあり / 再入場可`,
		URL: "https://ticketdive.com/event/idolegion153",
		Stages: []ticketdive.Stage{{
			StageName: "DHNoA",
			OpenAt:    "2026-12-09T06:30:00.000Z",
			StartAt:   "2026-12-09T06:40:00.000Z",
			Venue:     ticketdive.Venue{Name: "DHNoA"},
		}},
		Images: []string{"https://storage.googleapis.com/playyte-ticket-prod_event/5TQgQY3swWykjmDW13nv.webp"},
		TicketGroups: []ticketdive.TicketGroup{
			{
				Name: "一般販売",
				Types: []ticketdive.TicketType{
					{Name: "最優先　前売り", Price: 5000},
					{Name: "優先・2000円　前売り", Price: 2000},
					{Name: "一般・0円　※当日会場払い", Price: 0},
				},
			},
			{
				Name:  "最前OP",
				Types: []ticketdive.TicketType{{Name: "最前リボンクロック", Price: 1000}},
			},
		},
	}

	opts, err := Extract(testGroupEntry(), summary, detail, resolver)
	if err != nil {
		t.Fatalf("Extract failed: %v", err)
	}
	if opts.Date != "2026-12-09" {
		t.Fatalf("Date = %q, want 2026-12-09", opts.Date)
	}
	if opts.Title != "NEO IDOLEGION FREELIVE Vol.153" {
		t.Fatalf("Title = %q, want NEO IDOLEGION FREELIVE Vol.153", opts.Title)
	}
	if opts.VenueCanonicalID != "venue:shinjuku-dhnoa" || opts.VenueName != "新宿DHNoA" {
		t.Fatalf("Venue = (%q, %q), want (venue:shinjuku-dhnoa, 新宿DHNoA)", opts.VenueCanonicalID, opts.VenueName)
	}
	// Event start time 15:40 must NOT become group LiveStartTime when no timetable row names the group.
	if opts.LiveStartTime != "" {
		t.Fatalf("LiveStartTime = %q, want empty (pending --:--)", opts.LiveStartTime)
	}
	if !opts.LowPrioritySource || !opts.PreserveExisting {
		t.Fatalf("expected LowPrioritySource=true and PreserveExisting=true, got %+v", opts)
	}
	if opts.TicketURL != "https://ticketdive.com/event/idolegion153" || opts.TicketPlatform != "TicketDive" {
		t.Fatalf("unexpected ticket info: %+v", opts)
	}
	if len(opts.TicketPrices) != 3 || opts.TicketPrices[0].Tier != "最優先" || opts.TicketPrices[0].Price != "¥5,000" || opts.TicketPrices[1].Price != "¥2,000" || opts.TicketPrices[2].Price != "¥0" {
		t.Fatalf("unexpected ticket prices (should exclude 最前OP): %+v", opts.TicketPrices)
	}
	if len(opts.ImageURLs) != 1 {
		t.Fatalf("expected 1 image url, got %+v", opts.ImageURLs)
	}
	if opts.SpecialNotes == "" {
		t.Fatalf("expected event OPEN/START note in SpecialNotes")
	}
}

func TestExtract_ExplicitGroupTimetableSlotExtractsLiveAndPostBenefit(t *testing.T) {
	resolver, err := resolve.NewResolver("")
	if err != nil {
		t.Fatal(err)
	}
	summary := ticketdive.ArtistEvent{
		ID:        "HwA8BELQ8ewYzTZOKFv7",
		Slug:      "mint0103",
		Title:     "うぇい⤴︎うぇい⤴︎セッション　in東京",
		URL:       "https://ticketdive.com/event/mint0103",
		StartAt:   "2027-01-03T09:30:00.000Z",
		VenueName: "青山RiZM",
	}
	detail := &ticketdive.Event{
		ID:   "HwA8BELQ8ewYzTZOKFv7",
		Slug: "mint0103",
		Name: "うぇい⤴︎うぇい⤴︎セッション　in東京",
		Detail: `2026年1月3日(日)
開場18:10
開演18:30

18:10  OPEN
18:30〜18:50　リボンクロック
18:50〜19:10　かけっこ！
20:10〜21:30　特典会`,
		URL: "https://ticketdive.com/event/mint0103",
		Stages: []ticketdive.Stage{{
			StageName: "青山RiZM",
			OpenAt:    "2027-01-03T09:10:00.000Z",
			StartAt:   "2027-01-03T09:30:00.000Z",
			Venue:     ticketdive.Venue{Name: "青山RiZM"},
		}},
		TicketGroups: []ticketdive.TicketGroup{{
			Name: "一般先着",
			Types: []ticketdive.TicketType{
				{Name: "通常", Price: 1000},
				{Name: "前方エリア", Price: 3000},
			},
		}},
	}

	opts, err := Extract(testGroupEntry(), summary, detail, resolver)
	if err != nil {
		t.Fatalf("Extract failed: %v", err)
	}
	if opts.Date != "2027-01-03" || opts.VenueCanonicalID != "venue:aoyama-rizm" {
		t.Fatalf("unexpected date/venue: %+v", opts)
	}
	if opts.LiveStartTime != "18:30" || opts.LiveEndTime != "18:50" {
		t.Fatalf("unexpected live time: %s-%s", opts.LiveStartTime, opts.LiveEndTime)
	}
	if opts.BenefitStartTime != "20:10" || opts.BenefitEndTime != "21:30" || opts.BenefitType != "終演後" {
		t.Fatalf("unexpected benefit time: %s-%s (%s)", opts.BenefitStartTime, opts.BenefitEndTime, opts.BenefitType)
	}
}

func TestExtract_SummaryFallbackStripsDatePrefixOnDetailError(t *testing.T) {
	resolver, err := resolve.NewResolver("")
	if err != nil {
		t.Fatal(err)
	}
	summary := ticketdive.ArtistEvent{
		ID:        "l1iLgbpZ4T9zODnKAVqT",
		Slug:      "KP_1208",
		Title:     "12/8(火) KAWAII PARTY",
		URL:       "https://ticketdive.com/event/KP_1208",
		StartAt:   "2026-12-08T06:20:00.000Z",
		VenueName: "チェルシーホテル / スターラウンジ",
	}

	opts, err := Extract(testGroupEntry(), summary, nil, resolver)
	if err != nil {
		t.Fatalf("Extract fallback failed: %v", err)
	}
	if opts.Title != "KAWAII PARTY" || opts.Date != "2026-12-08" || opts.LiveStartTime != "" {
		t.Fatalf("unexpected fallback extraction: %+v", opts)
	}
}
