package resolve

import (
	"strings"
	"testing"
	"time"
)

func TestNormalizeText(t *testing.T) {
	input := "１１月７日　ＬＩＶＥ：１８：３０〜１９：００"
	expected := "11月7日 ＬＩＶＥ:18:30-19:00"
	actual := NormalizeText(input)
	if actual != expected {
		t.Errorf("NormalizeText mismatch:\nexpected: %s\ngot:      %s", expected, actual)
	}
}

func TestResolve_CompleteText(t *testing.T) {
	r, err := NewResolver("../../data/curated/entities.json")
	if err != nil {
		t.Fatalf("failed to init resolver: %v", err)
	}

	tweet := `
🎀リボンクロック 次回LIVE告知🎀
11月7日(土)
会場：渋谷RING
LIVE 18:30〜19:00
特典会 19:15〜20:15
動員特典あり！お待ちしています！
`
	cand, evidences, needsAI := r.Resolve(tweet, []string{"https://pbs.twimg.com/media/flyer.jpg"})

	if cand.GroupCanonicalID != "group:ribbon-clock" {
		t.Errorf("expected group:ribbon-clock, got %s", cand.GroupCanonicalID)
	}
	if cand.VenueCanonicalID != "venue:shibuya-ring" {
		t.Errorf("expected venue:shibuya-ring, got %s", cand.VenueCanonicalID)
	}
	if cand.Date != "2026-11-07" {
		t.Errorf("expected 2026-11-07, got %s", cand.Date)
	}
	if cand.LiveStartRaw != "18:30" || cand.LiveEndRaw != "19:00" {
		t.Errorf("expected 18:30-19:00, got %s-%s", cand.LiveStartRaw, cand.LiveEndRaw)
	}
	if cand.BenefitStartRaw != "19:15" || cand.BenefitEndRaw != "20:15" {
		t.Errorf("expected 19:15-20:15, got %s-%s", cand.BenefitStartRaw, cand.BenefitEndRaw)
	}
	if needsAI {
		t.Errorf("expected needsAI=false when all times present in text, got true")
	}
	if len(evidences) < 4 {
		t.Errorf("expected at least 4 evidence items, got %d", len(evidences))
	}
}

func TestResolve_ImageRequiresAI(t *testing.T) {
	r, err := NewResolver("../../data/curated/entities.json")
	if err != nil {
		t.Fatalf("failed to init resolver: %v", err)
	}

	tweet := `
🎀リボンクロック出演情報🎀
11/22(日) 新宿ZircoTokyo
タイムテーブルは画像をチェックしてね！
`
	images := []string{"https://pbs.twimg.com/media/timetable.jpg"}
	cand, _, needsAI := r.Resolve(tweet, images)

	if cand.Date != "2026-11-22" {
		t.Errorf("expected date 2026-11-22, got %s", cand.Date)
	}
	if cand.VenueCanonicalID != "venue:shinjuku-zirco-tokyo" {
		t.Errorf("expected venue:shinjuku-zirco-tokyo, got %s", cand.VenueCanonicalID)
	}
	if cand.LiveStartRaw != "" {
		t.Errorf("expected empty live start in text, got %s", cand.LiveStartRaw)
	}
	if !needsAI {
		t.Errorf("expected needsAI=true when timetable image present without text times, got false")
	}
}

func TestResolve_PerkAndPhotoPatch(t *testing.T) {
	r, err := NewResolver("../../data/curated/entities.json")
	if err != nil {
		t.Fatalf("failed to init resolver: %v", err)
	}

	tweet := `
🎀リボンクロック 明日11/4の特典情報🎀
🎁指名入場特典：宿題チェキ券＋集合写メ
📸撮影可能曲：【未来へのファンファーレ】動画撮影OK！
お待ちしております！
`
	cand, _, needsAI := r.Resolve(tweet, nil)

	if !cand.IsPatch {
		t.Errorf("expected cand.IsPatch=true, got false")
	}
	if cand.AdmissionBonus != "指名入場特典：宿題チェキ券＋集合写メ" {
		t.Errorf("expected admission bonus, got %q", cand.AdmissionBonus)
	}
	if cand.PhotoSong != "未来へのファンファーレ" {
		t.Errorf("expected photo song '未来へのファンファーレ', got %q", cand.PhotoSong)
	}
	if cand.PhotoDevice != "video_ok" {
		t.Errorf("expected photo device 'video_ok', got %q", cand.PhotoDevice)
	}
	if needsAI {
		t.Errorf("expected needsAI=false for deterministic perk/photo patch without timetable images, got true")
	}
}

func TestResolve_VenueAliasesAndBoothAndTicketURL(t *testing.T) {
	r, err := NewResolver("")
	if err != nil {
		t.Fatalf("failed to init default resolver: %v", err)
	}

	tweet := `🎀『POLAROID - FREE -』🎀

🗓️日付：12月2日（水）
🎪会場：原宿RUIDO
🎤出演：18:25〜18:45
📸特典会：18:50〜19:50（並行A）

🪄お目当て特典：下記3つの中から選択
① 10秒動画券（複数使用可）
② 写真＋30秒トーク（複数使用不可）
③ 券5枚⇒集合写真/券10枚⇒私物サイン

❤︎下記リンクにてチケット販売中！❤︎
http://ticketdive.com/event/261202_PF`

	cand, _, needsAI := r.Resolve(tweet, []string{"https://pbs.twimg.com/media/a.jpg"})
	if needsAI {
		t.Errorf("expected needsAI=false when live start & end are present")
	}
	if cand.Title != "POLAROID - FREE -" {
		t.Errorf("expected clean title 'POLAROID - FREE -', got %q", cand.Title)
	}
	if cand.Date != "2026-12-02" {
		t.Errorf("expected 2026-12-02, got %q", cand.Date)
	}
	if cand.BenefitStartRaw != "18:50" || cand.BenefitEndRaw != "19:50" {
		t.Errorf("expected benefit 18:50-19:50, got %s-%s", cand.BenefitStartRaw, cand.BenefitEndRaw)
	}
	if cand.BenefitBoothRaw != "並行A" {
		t.Errorf("expected benefit booth '並行A', got %q", cand.BenefitBoothRaw)
	}
	if cand.TicketURL != "http://ticketdive.com/event/261202_PF" {
		t.Errorf("expected ticket URL extracted, got %q", cand.TicketURL)
	}
	if !strings.Contains(cand.AdmissionBonus, "① 10秒動画券") || strings.Contains(cand.AdmissionBonus, "特典会") {
		t.Errorf("unexpected admission bonus: %q", cand.AdmissionBonus)
	}

	cid, name := r.ResolveVenueName("ZEAL THEATER TOKYO")
	if cid != "venue:zeal-theater-shimbashi" || name != "ZEAL THEATER 新橋" {
		t.Errorf("expected ZEAL THEATER TOKYO to resolve to ZEAL THEATER 新橋, got (%q, %q)", cid, name)
	}

	lCid, lName := r.ResolveVenueName("LUMINE 0")
	if lCid != "venue:lumine-0" || lName != "LUMINE 0" {
		t.Errorf("expected LUMINE 0 canonical resolution, got (%q, %q)", lCid, lName)
	}

	timetreeText := `🎀『アイコレ♡君ときらめく冬のはじまりSP!!!』🎀
🗓️日付：11/28(土)
🎪会場：LUMINE 0
🎤出演：10:45〜11:00
📸特典会：11:05〜12:05（ロビーB）
https://tiget.net/events/537396`
	ttCand, _, _ := r.Resolve(timetreeText, nil)
	if ttCand.BenefitBoothRaw != "ロビーB" {
		t.Errorf("expected katakana booth 'ロビーB' without hyphen mangling, got %q", ttCand.BenefitBoothRaw)
	}

	photoNewlineTweet := `／／
明日のライブ
＼＼

🎀『POLAROID - FREE -』🎀

🗓️日付：11/25（水）
🎪会場：原宿RUIDO
🎤出演：18:45〜19:05
📸特典会：19:10〜20:10（並行B）

明日の撮影可能曲は、
1曲目『えすえぬ・えーす』です！

❤︎チケットは下記リンクにて発売中！❤︎
https://ticketdive.com/event/261125_PF`
	pCand, _, pNeedsAI := r.Resolve(photoNewlineTweet, []string{"https://pbs.twimg.com/media/a.jpg"})
	if pNeedsAI {
		t.Errorf("expected needsAI=false for live + photo tweet")
	}
	if pCand.PhotoSong != "えすえぬ・えーす" {
		t.Errorf("expected multiline photo song 'えすえぬ・えーす', got %q", pCand.PhotoSong)
	}
	if pCand.PhotoSongNumber != 1 {
		t.Errorf("expected photo song number 1, got %d", pCand.PhotoSongNumber)
	}
	if pCand.PhotoAllowed == nil || !*pCand.PhotoAllowed || pCand.PhotoDevice != "photo_ok" {
		t.Errorf("expected photo_ok allowed, got allowed=%v device=%q", pCand.PhotoAllowed, pCand.PhotoDevice)
	}
	if pCand.BenefitBoothRaw != "並行B" || pCand.TicketURL != "https://ticketdive.com/event/261125_PF" {
		t.Errorf("unexpected booth/ticket: %+v", pCand)
	}
}

func TestExtractTicketPrices(t *testing.T) {
	post := `
🎀リボンクロック出演情報🎀
11/28(土) 渋谷RING
LIVE 18:30〜19:00
特典会 19:15〜20:15
🎁入場特典：2Sチェキ券（¥1,500相当）
🎫チケット料金
前方S ¥5,000 (+1D) / 一般 ¥2,500 (+1D) / 女性 無料
当日 +¥500
※別途1ドリンク代600円
https://tiget.net/events/999999
`
	prices := ExtractTicketPrices(post)
	if len(prices) != 4 {
		t.Fatalf("expected 4 extracted ticket prices, got %d: %+v", len(prices), prices)
	}
	want := []struct {
		tier   string
		price  string
		amount int
	}{
		{"前方S", "¥5,000 (+1D)", 5000},
		{"一般", "¥2,500 (+1D)", 2500},
		{"女性", "無料", 0},
		{"当日", "+¥500", 500},
	}
	for i, w := range want {
		if prices[i].Tier != w.tier || prices[i].Price != w.price || prices[i].Amount != w.amount {
			t.Errorf("price[%d] = %+v, want %+v", i, prices[i], w)
		}
	}

	r, err := NewResolver("../../data/curated/entities.json")
	if err != nil {
		t.Fatalf("failed to init resolver: %v", err)
	}
	cand, _, _ := r.Resolve("料金：【前売】3,200円 / 【当日】3,700円\n11/29 渋谷CLUB QUATTRO\nLIVE 19:00-19:25", nil)
	if len(cand.TicketPrices) != 2 {
		t.Fatalf("expected 2 ticket prices via Resolve, got %+v", cand.TicketPrices)
	}
	if cand.TicketPrices[0].Tier != "前売" || cand.TicketPrices[0].Amount != 3200 || cand.TicketPrices[1].Tier != "当日" || cand.TicketPrices[1].Amount != 3700 {
		t.Errorf("unexpected resolved ticket prices: %+v", cand.TicketPrices)
	}

	realHeartAndCashback := `🎟️チケット
♡S席：¥4,500
♡A席：¥2,500
♡女性チケット：¥2,000
♡当日券：各チケット+¥500
※各チケット+1D
🉐11:00までの入場で早割¥1,000のキャッシュバックございます！`
	heartPrices := ExtractTicketPrices(realHeartAndCashback)
	if len(heartPrices) != 4 {
		t.Fatalf("expected 4 prices for heart/cashback format, got %d: %+v", len(heartPrices), heartPrices)
	}
	if heartPrices[0].Tier != "S席" || heartPrices[3].Tier != "当日券" || heartPrices[3].Price != "各+¥500" {
		t.Errorf("unexpected heart/cashback prices: %+v", heartPrices)
	}

	dollyTimeTree := `料金：S席4,500円 / A席2,500円 / 女性A席2,000円（当日各＋500円・各チケット別途1D 700円）
※11:00までの入場で1,000円キャッシュバック`
	dollyPrices := ExtractTicketPrices(dollyTimeTree)
	if len(dollyPrices) != 4 {
		t.Fatalf("expected 4 prices for dollykiss format, got %d: %+v", len(dollyPrices), dollyPrices)
	}
	if dollyPrices[2].Tier != "女性A席" || dollyPrices[2].Price != "¥2,000" || dollyPrices[3].Tier != "当日" || dollyPrices[3].Price != "各+¥500" {
		t.Errorf("unexpected dollykiss parsed prices: %+v", dollyPrices)
	}
}

func TestResolve_AdmissionBonusAndTitleGuards_Exhaustive(t *testing.T) {
	r, err := NewResolver("")
	if err != nil {
		t.Fatalf("failed to init resolver: %v", err)
	}
	ref := WithReferenceTime(time.Date(2026, 12, 5, 12, 0, 0, 0, time.FixedZone("JST", 9*3600)))

	t.Run("2129048121539989663 patch does not treat gift item as title", func(t *testing.T) {
		tweet := `🎁 12/13の入場特典が決定！

当日、リボンクロックお目当てでご入場いただいた方に、
『ソロワイドチェキ（推しメンからのサイン入り）』をプレゼント！🎀

前売りチケットは予定枚数終了となっておりますので、ぜひ当日券にてリボンクロックをお目当てにご入場ください🫶🏻✨

皆さまのご来場をお待ちしております♡`
		cands, _, needsAI := r.ResolveMulti(tweet, nil, ref)
		if len(cands) != 1 {
			t.Fatalf("expected 1 candidate, got %d", len(cands))
		}
		cand := cands[0]
		if cand.Date != "2026-12-13" || !cand.IsPatch || cand.Title != "" || needsAI {
			t.Fatalf("unexpected candidate: date=%q isPatch=%v title=%q needsAI=%v", cand.Date, cand.IsPatch, cand.Title, needsAI)
		}
		if cand.AdmissionBonus != "ソロワイドチェキ（推しメンからのサイン入り）" {
			t.Fatalf("AdmissionBonus = %q", cand.AdmissionBonus)
		}
		if !strings.Contains(cand.SpecialNotes, "予定枚数終了") || strings.Contains(cand.SpecialNotes, "お待ちしております") {
			t.Fatalf("SpecialNotes = %q", cand.SpecialNotes)
		}
	})

	t.Run("multi-line choice bonus separated by blank line", func(t *testing.T) {
		tweet := `🎁 12/20のお目当て特典が決定！

① 2S写メ券
② 10秒動画券
③ チェキトーク延長券`
		cands, _, _ := r.ResolveMulti(tweet, nil, ref)
		cand := cands[0]
		if !cand.IsPatch || cand.Title != "" {
			t.Fatalf("expected patch with empty title, got isPatch=%v title=%q", cand.IsPatch, cand.Title)
		}
		for _, want := range []string{"12/20のお目当て特典が決定！", "① 2S写メ券", "③ チェキトーク延長券"} {
			if !strings.Contains(cand.AdmissionBonus, want) {
				t.Fatalf("AdmissionBonus missing %q: %q", want, cand.AdmissionBonus)
			}
		}
	})

	t.Run("ambiguous bonus-only prose with no concrete item name bails out safely (unparseable prose not promoted to title)", func(t *testing.T) {
		tweet := `🎁 12/14の入場特典が決定！

内容は当日会場でのお楽しみとなります！
皆さまのご来場をお待ちしております♡`
		cands, _, _ := r.ResolveMulti(tweet, nil, ref)
		cand := cands[0]
		if cand.Title != "" {
			t.Fatalf("expected empty title on ambiguous bonus prose, got %q", cand.Title)
		}
		if !cand.IsPatch {
			t.Fatalf("expected IsPatch=true when bonus header exists without live time")
		}
	})

	t.Run("greeting-only post without metadata produces empty title, bonus, and notes", func(t *testing.T) {
		tweet := `本日も寒い中ご来場いただきありがとうございました！
また次回のイベントでもお待ちしております♡`
		cands, _, _ := r.ResolveMulti(tweet, nil, ref)
		cand := cands[0]
		if cand.Title != "" || cand.AdmissionBonus != "" || cand.SpecialNotes != "" || cand.LiveStartRaw != "" {
			t.Fatalf("expected blank fields for greeting prose, got %+v", cand)
		}
	})

	t.Run("ticket sold-out follow-up without gift emoji is still IsPatch", func(t *testing.T) {
		tweet := `12/13(日) の公演について

前売りチケットは完売・予定枚数終了となりました。
当日券販売ありますのでぜひお越しください！`
		cands, _, _ := r.ResolveMulti(tweet, nil, ref)
		cand := cands[0]
		if cand.Date != "2026-12-13" || !cand.IsPatch || cand.Title != "" {
			t.Fatalf("expected patch with date=2026-12-13 and empty title, got %+v", cand)
		}
		if !strings.Contains(cand.SpecialNotes, "完売") || !strings.Contains(cand.SpecialNotes, "当日券販売") {
			t.Fatalf("expected walk-up ticket status preserved, got %q", cand.SpecialNotes)
		}
	})

	t.Run("real event title wins even when tweet also contains photo song and quoted gift item", func(t *testing.T) {
		tweet := `🎀『MARQUEE祭 mini Vol.362』🎀

🗓️日付：12/13(日)
🎪会場：Spotify O-nest
🎤出演：12:05〜12:25
📸特典会：12:30〜13:30（並行B）

5曲目『歌は甘い砂糖菓子』撮影OK！
🎁入場特典決定！
『ソロワイドチェキ』をプレゼント！`
		cands, _, _ := r.ResolveMulti(tweet, nil, ref)
		cand := cands[0]
		if cand.IsPatch || cand.Title != "MARQUEE祭 mini Vol.362" {
			t.Fatalf("expected real title and IsPatch=false, got title=%q isPatch=%v", cand.Title, cand.IsPatch)
		}
		if cand.PhotoSong != "歌は甘い砂糖菓子" || cand.AdmissionBonus != "ソロワイドチェキ" {
			t.Fatalf("unexpected photo/bonus: photo=%q bonus=%q", cand.PhotoSong, cand.AdmissionBonus)
		}
	})

	t.Run("event title genuinely named with festive word is preserved when gift verb is not outside quotes", func(t *testing.T) {
		tweet := `🎀『クリスマスプレゼントフェス 2026』🎀
🗓️日付：12/24(木)
🎪会場：渋谷CLUB QUATTRO
🎤出演：19:00〜19:30`
		cands, _, _ := r.ResolveMulti(tweet, nil, ref)
		cand := cands[0]
		if cand.Title != "クリスマスプレゼントフェス 2026" {
			t.Fatalf("expected festival title preserved, got %q", cand.Title)
		}
	})
}

func TestResolve_YearTransition(t *testing.T) {
	r, err := NewResolver("../../data/curated/entities.json")
	if err != nil {
		t.Fatalf("failed to init resolver: %v", err)
	}

	// 1. 正例: 12月 -> 1月
	t.Run("positive: Dec to Jan transition", func(t *testing.T) {
		ref := time.Date(2026, 12, 18, 10, 0, 0, 0, time.Local)
		tweet := "日付：1/11(月祝)\n会場：SUB TOKYO"
		cand, _, _ := r.resolveSingleWithTime(tweet, nil, ref)
		if cand.Date != "2027-01-11" {
			t.Errorf("expected 2027-01-11, got %s", cand.Date)
		}
	})

	// 2. 正例: 11月 -> 2月
	t.Run("positive: Nov to Feb transition", func(t *testing.T) {
		ref := time.Date(2026, 11, 20, 10, 0, 0, 0, time.Local)
		tweet := "日付：2/15(月)\n会場：SUB TOKYO"
		cand, _, _ := r.resolveSingleWithTime(tweet, nil, ref)
		if cand.Date != "2027-02-15" {
			t.Errorf("expected 2027-02-15, got %s", cand.Date)
		}
	})

	// 3. 負例: 同月
	t.Run("negative: same month", func(t *testing.T) {
		ref := time.Date(2026, 12, 18, 10, 0, 0, 0, time.Local)
		tweet := "日付：12/25(金)\n会場：SUB TOKYO"
		cand, _, _ := r.resolveSingleWithTime(tweet, nil, ref)
		if cand.Date != "2026-12-25" {
			t.Errorf("expected 2026-12-25, got %s", cand.Date)
		}
	})

	// 4. 負例: 直近過去 (お礼ポスト等)
	t.Run("negative: recent past", func(t *testing.T) {
		ref := time.Date(2027, 1, 5, 10, 0, 0, 0, time.Local)
		tweet := "日付：12/28(月)\n会場：SUB TOKYO"
		cand, _, _ := r.resolveSingleWithTime(tweet, nil, ref)
		if cand.Date != "2026-12-28" {
			t.Errorf("expected 2026-12-28, got %s", cand.Date)
		}
	})

	// 5. 負例: 年明記
	t.Run("negative: explicit year", func(t *testing.T) {
		ref := time.Date(2026, 12, 18, 10, 0, 0, 0, time.Local)
		tweet := "日付：2026/1/16(金)\n会場：SUB TOKYO"
		cand, _, _ := r.resolveSingleWithTime(tweet, nil, ref)
		if cand.Date != "2026-01-16" {
			t.Errorf("expected 2026-01-16, got %s", cand.Date)
		}
	})

	// 6. 境界値: 12/31 -> 1/1
	t.Run("boundary: Dec 31 to Jan 1", func(t *testing.T) {
		ref := time.Date(2026, 12, 31, 23, 59, 0, 0, time.Local)
		tweet := "日付：1/1(金)\n会場：SUB TOKYO"
		cand, _, _ := r.resolveSingleWithTime(tweet, nil, ref)
		if cand.Date != "2027-01-01" {
			t.Errorf("expected 2027-01-01, got %s", cand.Date)
		}
	})

	// 7. 境界値: うるう年
	t.Run("boundary: leap year", func(t *testing.T) {
		ref := time.Date(2028, 2, 28, 10, 0, 0, 0, time.Local)
		tweet := "日付：2/29(火)\n会場：SUB TOKYO"
		cand, _, _ := r.resolveSingleWithTime(tweet, nil, ref)
		if cand.Date != "2028-02-29" {
			t.Errorf("expected 2028-02-29, got %s", cand.Date)
		}
	})
}
