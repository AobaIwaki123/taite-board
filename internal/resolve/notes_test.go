package resolve

import "testing"

func TestExtractSpecialNotes_RealTimeTreeAndXCases(t *testing.T) {
	t.Run("early bird cashback and boilerplate exclusion", func(t *testing.T) {
		desc := `🎀『アイコレ♡君ときらめく冬のはじまりSP!!!』🎀

🗓️日付：11/28(土)
🎪会場：LUMINE 0
🎤出演：10:45〜11:00
📸特典会：11:05〜12:05（ロビーB）

🎟️チケット
♡S席：¥4,500
♡A席：¥2,500
♡当日券：各チケット+¥500
※各チケット+1D
🉐11:00までの入場で早割¥1,000のキャッシュバックございます！

🪄お目当て特典：下記3つの中から選択
①10秒動画券（複数使用可）
② 写真＋30秒トーク（複数使用不可）

🕰️新規特典：写真+30秒トーク(×6人)
❤︎下記リンクにてチケット販売中！❤︎
https://tiget.net/events/537396`

		got := ExtractSpecialNotes(desc, SpecialNotesOptions{Title: "アイコレ♡君ときらめく冬のはじまりSP!!!"})
		want := "11:00までの入場で早割¥1,000のキャッシュバックございます！"
		if got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	})

	t.Run("important mobilization alert", func(t *testing.T) {
		desc := `🚨動員重要ライブ

🎀『MARQUEE祭mini Vol.362』🎀

🗓️日付：12/13(日)
🎪会場：Spotify O-nest
🎤出演：12:05〜12:25`

		got := ExtractSpecialNotes(desc, SpecialNotesOptions{Title: "MARQUEE祭mini Vol.362"})
		if got != "動員重要ライブ" {
			t.Fatalf("got %q, want 動員重要ライブ", got)
		}
	})

	t.Run("member solo sub-title and performer line", func(t *testing.T) {
		desc := `‧⁺ ⊹˚ 💚ミマ ソロライブ出演 💚 ‧⁺ ⊹˚

🗓11月30日(月)
森宮藍presents「もりもりまつり！」
📍Viblue EBISU
🎤20:30-20:50
📸21:30-22:30 終演後物販
（1ドリンク代別途）

出演：ミマ／MIMA @mima_dollykiss`

		got := ExtractSpecialNotes(desc, SpecialNotesOptions{Title: "ミマ ソロライブ出演"})
		want := "森宮藍presents「もりもりまつり！」 / 出演:ミマ／MIMA"
		if got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	})

	t.Run("dual stage slots, second-set video rule, and card-only caveat", func(t *testing.T) {
		desc := `｢Dolly Kiss主催対バン Dolly Tea Party Vol.5｣

🗓2026年12月4日(金)
📍大塚Deepa
🎤18:30-18:40 / 20:20-20:45
📸20:50-22:00 終演後物販
🎁10秒動画券1枚
🌹2回目の出演の1曲目、動画撮影OK
🎫t-dv.com/DollyKiss_DTP5

料金：前方エリア3,500円 / 一般エリア2,000円（当日各＋500円・各チケット別途1D）

［前方エリア先行抽選］
11/12(木)21:00～11/14(土)23:59
※クレジットカードのみ`

		got := ExtractSpecialNotes(desc, SpecialNotesOptions{Title: "Dolly Kiss主催対バン Dolly Tea Party Vol.5"})
		want := "複数出演: 18:30-18:40 / 20:20-20:45 / 2回目の出演の1曲目、動画撮影OK / クレジットカードのみ"
		if got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	})

	t.Run("does not leak photo song or venue when photo rule is already extracted", func(t *testing.T) {
		text := `11/4 AQUARIUM.
📍渋谷VIDENT
5曲目『75秒の沈黙』動画撮影OK`

		got := ExtractSpecialNotes(text, SpecialNotesOptions{Title: "AQUARIUM."})
		if got != "" {
			t.Fatalf("expected empty special_notes, got %q", got)
		}
	})

	t.Run("retains walk-up ticket status while stripping polite greetings and avoiding duplicate door price lines", func(t *testing.T) {
		text := `🎁 12/13の入場特典が決定！

当日、リボンクロックお目当てでご入場いただいた方に、
『ソロワイドチェキ（推しメンからのサイン入り）』をプレゼント！🎀

前売りチケットは予定枚数終了となっておりますので、ぜひ当日券にてリボンクロックをお目当てにご入場ください🫶🏻✨
♡当日券：各チケット+¥500
※各チケット+1D

皆さまのご来場をお待ちしております♡`
		got := ExtractSpecialNotes(text, SpecialNotesOptions{})
		want := "前売りチケットは予定枚数終了となっておりますので、ぜひ当日券にてリボンクロックをお目当てにご入場ください"
		if got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	})

	t.Run("suppresses organizer boilerplate sections and performer rosters while preserving event-specific caveats", func(t *testing.T) {
		text := `12/5(土)
POP IN FESTIVAL 2026
※生誕祭では入場特典が使用不可となりますので当日は使用できません。

出演者（50音順）
ai*ai / LEVEL7 / ワガマき

【注意事項とご協力のお願い】
※スタッフの注意や警告をお聞き頂けない場合、ご退場をお願いすることがございます。その際のチケット代の返金等は出来兼ねます。
※お荷物、貴重品の管理はお客様ご自身で管理お願い致します。盗難の際は弊社は一切の責任を負いません。
● 禁止事項
・BOTなどのツール使用禁止
・お客様都合によるチケットの払い戻しは原則致しません。`
		got := ExtractSpecialNotes(text, SpecialNotesOptions{Title: "POP IN FESTIVAL 2026"})
		want := "生誕祭では入場特典が使用不可となりますので当日は使用できません。"
		if got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	})
}
