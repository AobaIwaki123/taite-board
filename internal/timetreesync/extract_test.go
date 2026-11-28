package timetreesync

import (
	"testing"

	"github.com/AobaIwaki123/taite-board/internal/source/timetree"
)

func TestExtract_PopulatesSpecialNotesFromRealDescriptions(t *testing.T) {
	ev := timetree.Event{
		ID:      "3098413158798444480",
		Title:   "｢Dolly Kiss主催対バン Dolly Tea Party Vol.5｣",
		StartAt: "2026-12-04T09:30:00Z",
		Description: `｢Dolly Kiss主催対バン Dolly Tea Party Vol.5｣

🗓2026年12月4日(金)
📍大塚Deepa
🕰開場：18:15　開演：18:30
🎤18:30-18:40 / 20:20-20:45
📸20:50-22:00 終演後物販
🎁10秒動画券1枚
🌹2回目の出演の1曲目、動画撮影OK
🎫t-dv.com/DollyKiss_DTP5

料金：前方エリア3,500円 / 一般エリア2,000円（当日各＋500円・各チケット別途1D）

［前方エリア先行抽選］
11/12(木)21:00～11/14(土)23:59
※クレジットカードのみ`,
	}

	opts, err := Extract("lui_17707", ev)
	if err != nil {
		t.Fatalf("Extract returned error: %v", err)
	}
	want := "複数出演: 18:30-18:40 / 20:20-20:45 / 2回目の出演の1曲目、動画撮影OK / クレジットカードのみ"
	if opts.SpecialNotes != want {
		t.Fatalf("SpecialNotes = %q, want %q", opts.SpecialNotes, want)
	}
}
