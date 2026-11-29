package resolve

import (
	"testing"
	"time"
)

func TestResolveMulti_SplitsDoubleHeaderPostAndRoutesCrossReferences(t *testing.T) {
	r, err := NewResolver("")
	if err != nil {
		t.Fatal(err)
	}

	// Modeled directly on real Tweet 2126617104392806525 pattern (2 events, 4 images, trailing cross-refs)
	postText := `明日はライブ2本回し！🎀

①『はなまるっVol.161』
🗓11/29(日)
📍SHIBUYA RING
🎤12:30-12:50
📸12:55-13:55
🎁サインチェキ1枚
②『アイコレ』
📍Yokohama Landmark Hall
🎤18:30-18:55
📸19:00-20:00

①https://t-dv.com/hanamaru161
②https://tiget.net/events/icore999
①の撮影可能曲は、4曲目『いろとりどりのパレード』
②の撮影可能曲は、1曲目『歌は甘い砂糖菓子』`

	imgs := []string{"img0.jpg", "img1.jpg", "img2.jpg", "img3.jpg"}
	cands, _, needsAI := r.ResolveMulti(postText, imgs)
	if needsAI {
		t.Errorf("expected needsAI=false when both sections have explicit live times")
	}
	if len(cands) != 2 {
		t.Fatalf("expected 2 split candidates, got %d (%+v)", len(cands), cands)
	}

	c1, c2 := cands[0], cands[1]
	if c1.Title != "はなまるっVol.161" || c1.LiveStartRaw != "12:30" || c1.LiveEndRaw != "12:50" {
		t.Errorf("unexpected event 1 core fields: %+v", c1)
	}
	if c1.TicketURL != "https://t-dv.com/hanamaru161" || c1.PhotoSong != "いろとりどりのパレード" || c1.PhotoSongNumber != 4 {
		t.Errorf("unexpected event 1 routed links/photo: %+v", c1)
	}
	if len(c1.ImageIndices) != 2 || c1.ImageIndices[0] != 0 || c1.ImageIndices[1] != 1 {
		t.Errorf("expected image indices [0 1] for event 1, got %v", c1.ImageIndices)
	}

	if c2.Title != "アイコレ" || c2.Date != "2026-11-29" || c2.LiveStartRaw != "18:30" || c2.LiveEndRaw != "18:55" {
		t.Errorf("unexpected event 2 core fields (incl inherited date): %+v", c2)
	}
	if c2.TicketURL != "https://tiget.net/events/icore999" || c2.PhotoSong != "歌は甘い砂糖菓子" || c2.PhotoSongNumber != 1 {
		t.Errorf("unexpected event 2 routed links/photo: %+v", c2)
	}
	if len(c2.ImageIndices) != 2 || c2.ImageIndices[0] != 2 || c2.ImageIndices[1] != 3 {
		t.Errorf("expected image indices [2 3] for event 2, got %v", c2.ImageIndices)
	}
}

func TestResolveMulti_CombinedFooterSentenceRouting(t *testing.T) {
	r, _ := NewResolver("")
	post := `①『昼フェス』
🗓12/6(土)
🎤11:00-11:20
②『夜フェス』
🎤19:00-19:25
②の撮影可能曲は『星屑メロディ』、①の撮影可能曲は『初恋リボン』`

	cands, _, _ := r.ResolveMulti(post, nil)
	if len(cands) != 2 {
		t.Fatalf("expected 2 candidates, got %d", len(cands))
	}
	if cands[0].PhotoSong != "初恋リボン" || cands[1].PhotoSong != "星屑メロディ" {
		t.Fatalf("combined clause misrouted: c1=%q c2=%q", cands[0].PhotoSong, cands[1].PhotoSong)
	}
}

func TestResolve_FreeformCoverage_RelativeDateOpenStartCancelAndPhotoPolicy(t *testing.T) {
	r, _ := NewResolver("")
	ref := time.Date(2026, 11, 28, 18, 0, 0, 0, time.FixedZone("JST", 9*60*60))

	// 1. Relative date "明日" + open-ended live start + still_only
	cands, _, _ := r.ResolveMulti("明日のイベント『テストFES』\n出演 18:30〜\n全曲静止画のみ撮影OK！", nil, WithReferenceTime(ref))
	if len(cands) != 1 {
		t.Fatalf("expected 1 cand, got %d", len(cands))
	}
	if cands[0].Date != "2026-11-29" || cands[0].LiveStartRaw != "18:30" || cands[0].PhotoDevice != "still_only" {
		t.Errorf("unexpected freeform relative/open/photo result: %+v", cands[0])
	}

	// 2. Cancellation notice marks patch + EventStatus
	cancelCand, _, _ := r.Resolve("『渋谷サーキット』出演辞退のお知らせ。本日の出演はメンバー体調不良のため辞退いたします。", nil)
	if cancelCand.EventStatus != "cancelled" || !cancelCand.IsPatch {
		t.Errorf("expected cancelled+patch, got status=%q isPatch=%v", cancelCand.EventStatus, cancelCand.IsPatch)
	}

	// 3. OPEN/START line should NOT be mistaken for LiveStartRaw when no live time exists
	openOnly, _, needsAI := r.Resolve("『定期公演』\n12/10(木)\nOPEN 18:00-18:30\nSTART 18:30", []string{"tt.jpg"})
	if openOnly.LiveStartRaw != "" || !needsAI {
		t.Errorf("expected OPEN/START-only to leave LiveStartRaw empty and trigger needsAI, got start=%q needsAI=%v", openOnly.LiveStartRaw, needsAI)
	}

	// 4. Explicit photo denial sets PhotoAllowed=false
	denied, _, _ := r.Resolve("『ワンマン』\n12/15(火)\n出演 19:00-20:00\n本日は全面撮影禁止となります。", nil)
	if denied.PhotoAllowed == nil || *denied.PhotoAllowed {
		t.Errorf("expected PhotoAllowed=false on 全面撮影禁止, got %v", denied.PhotoAllowed)
	}
}
