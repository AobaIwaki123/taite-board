package resolve

import (
	"regexp"
	"strings"
	"unicode"
)

// SpecialNotesOptions provides surrounding event metadata to prevent
// duplicating already-structured fields (such as title or photo song) inside special_notes.
type SpecialNotesOptions struct {
	Title string
}

var (
	noteMultiTimeRegex    = regexp.MustCompile(`(\d{1,2}:\d{2})\s*-\s*(\d{1,2}:\d{2})`)
	noteURLRegex          = regexp.MustCompile(`(?i)https?://\S+|(?:tiget\.net|t-dv\.com|ticketdive\.com|livepocket\.jp|eplus\.jp|ticketvillage\.jp|pia\.jp|l-tike\.com|buzz-ticket\.com)/\S+`)
	noteMentionRegex      = regexp.MustCompile(`\s*@[A-Za-z0-9_]{2,}\b`)
	noteHashtagLineRegex  = regexp.MustCompile(`^(?:#\S+\s*)+$`)
	noteTicketStartRegex  = regexp.MustCompile(`^(?:料金|チケット|先行予約|一般発売|販売開始|発売開始)\s*[:：]`)
	noteDrinkOnlyRegex    = regexp.MustCompile(`(?i)^(?:各チケット|各|別途)?\s*(?:\+\s*|別途\s*)?1\s*[dDドリンク].*$`)
	noteCaveatPrefixRegex = regexp.MustCompile(`^[※*]\s*`)
	noteBulletPrefixRegex = regexp.MustCompile(`^[•・◆◇■□★☆▶▷→⇒\-]+\s*`)
)

// StripDecorativeEmojis removes symbol/pictograph emojis and variation selectors
// while keeping Japanese/ASCII text readable.
func StripDecorativeEmojis(s string) string {
	cleaned := strings.Map(func(r rune) rune {
		if (r >= 0x1f100 && r <= 0x1faff) ||
			(r >= 0x2600 && r <= 0x27bf) ||
			unicode.In(r, unicode.Variation_Selector) ||
			r == '\u200d' {
			return -1
		}
		return r
	}, s)
	return strings.TrimSpace(strings.Join(strings.Fields(cleaned), " "))
}

// ExtractSpecialNotes deterministically extracts concise operational caveats,
// alerts, cashback offers, lineup/attire notes, and multiple live slots from raw
// event text without duplicating venue, ticket prices, or admission bonus fields.
func ExtractSpecialNotes(text string, opts SpecialNotesOptions) string {
	if strings.TrimSpace(text) == "" {
		return ""
	}

	normTitle := strings.TrimSpace(StripDecorativeEmojis(NormalizeText(opts.Title)))
	photoSong, _, _, hasPhotoSong := ExtractPhotoSongDetails(text)

	var notes []string
	seen := make(map[string]bool)
	addNote := func(candidate string) {
		n := strings.TrimSpace(candidate)
		if n == "" || seen[n] {
			return
		}
		if normTitle != "" && (n == normTitle || strings.Contains(normTitle, n)) {
			return
		}
		seen[n] = true
		notes = append(notes, n)
	}

	inOrganizerSection := false
	inRosterSection := false
	for _, rawLine := range strings.Split(text, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			inRosterSection = false
			continue
		}
		norm := strings.TrimSpace(NormalizeText(line))
		stripped := StripDecorativeEmojis(norm)
		if stripped == "" {
			continue
		}

		if isRosterSectionHeader(norm, stripped) {
			inRosterSection = true
			continue
		}
		if inRosterSection {
			continue
		}
		if isOrganizerBoilerplateHeader(norm, stripped) {
			inOrganizerSection = true
			continue
		}
		if inOrganizerSection {
			if startsStructuredEventBlock(line, norm) {
				inOrganizerSection = false
			} else {
				continue
			}
		}

		// Skip URLs, pure hashtags, ticket purchase call-to-actions, and numbered bonus choices.
		if noteHashtagLineRegex.MatchString(stripped) ||
			strings.HasPrefix(stripped, "http://") ||
			strings.HasPrefix(stripped, "https://") ||
			strings.HasPrefix(stripped, "①") ||
			strings.HasPrefix(stripped, "②") ||
			strings.HasPrefix(stripped, "③") ||
			strings.HasPrefix(stripped, "④") ||
			strings.Contains(stripped, "チケット販売") ||
			strings.HasPrefix(stripped, "下記リンク") ||
			strings.HasPrefix(stripped, "一般発売") ||
			strings.HasPrefix(stripped, "先行予約") {
			continue
		}

		// Capture secondary stage time slots when 2+ live slots share one 🎤 / 出演 line;
		// preserve member lineup lines ("出演：ミマ...") that contain no time ranges.
		if strings.HasPrefix(line, "🎤") || strings.HasPrefix(norm, "出演:") || strings.HasPrefix(norm, "出番:") {
			ranges := noteMultiTimeRegex.FindAllStringSubmatch(norm, -1)
			if len(ranges) >= 2 {
				slots := make([]string, 0, len(ranges))
				for _, r := range ranges {
					slots = append(slots, padTime(r[1])+"-"+padTime(r[2]))
				}
				addNote("複数出演: " + strings.Join(slots, " / "))
				continue
			}
			if len(ranges) > 0 || strings.HasPrefix(line, "🎤") {
				continue
			}
		}

		// Skip structured schedule / venue / bonus / ticket price lines.
		if isStructuredMetadataLine(line, norm, stripped) {
			// Exception: explicit cashback/alert/important notices embedded on tagged lines
			if !hasAlertOrDiscountKeyword(line, stripped) {
				continue
			}
		}

		if hasPhotoSong && photoSong != "" && strings.Contains(stripped, photoSong) {
			continue
		}
		if m := photoGeneralRegex.FindStringSubmatch(stripped); len(m) > 0 && strings.TrimSpace(strings.ReplaceAll(stripped, m[0], "")) == "" {
			continue
		}

		cleanLine := sanitizeNoteLine(stripped)
		if cleanLine == "" {
			continue
		}

		if isActionableNote(line, cleanLine) {
			addNote(cleanLine)
		}
	}

	return strings.Join(notes, " / ")
}

func isStructuredMetadataLine(rawLine, norm, stripped string) bool {
	if strings.Contains(stripped, "前物販") {
		return false
	}
	for _, p := range []string{"🗓", "📅", "📍", "🎪", "📸", "🪄", "🎁", "🎟", "🕰", "⏰", "♡"} {
		if strings.HasPrefix(rawLine, p) {
			return true
		}
	}
	for _, p := range []string{
		"日付:", "日時:", "会場:", "場所:", "開場:", "開演:", "特典会:", "物販:",
		"お目当て特典:", "入場特典:", "指名入場特典:", "動員特典:", "来場特典:", "新規特典:",
	} {
		if strings.HasPrefix(norm, p) {
			return true
		}
	}
	if noteTicketStartRegex.MatchString(stripped) {
		return true
	}
	if strings.Contains(stripped, "OPEN") && strings.Contains(stripped, "START") {
		return true
	}
	return false
}

func hasAlertOrDiscountKeyword(rawLine, stripped string) bool {
	if strings.Contains(rawLine, "🚨") || strings.Contains(rawLine, "⚠️") || strings.Contains(rawLine, "🉐") {
		return true
	}
	for _, kw := range []string{
		"重要ライブ", "動員重要", "キャッシュバック", "早割", "タイムテーブル未定", "タイムテーブルは公式告知待ち",
		"撮影禁止", "録音禁止", "再入場不可", "クレジットカードのみ", "お休み", "休演", "欠席", "ソロ出演",
	} {
		if strings.Contains(stripped, kw) {
			return true
		}
	}
	return false
}

func isActionableNote(rawLine, cleanLine string) bool {
	if isGreetingOrFillerLine(cleanLine) {
		return false
	}
	if hasAlertOrDiscountKeyword(rawLine, cleanLine) {
		return true
	}
	if strings.HasPrefix(strings.TrimSpace(NormalizeText(rawLine)), "※") || strings.HasPrefix(strings.TrimSpace(rawLine), "*") {
		return !noteDrinkOnlyRegex.MatchString(cleanLine)
	}
	for _, kw := range []string{
		"私服", "特別衣装", "生誕衣装", "浴衣", "コスプレ", "人体制",
		"トップバッター", "友達招待", "招待特典", "出演キャンセル", "出演辞退", "時間変更",
		"予定枚数終了", "完売", "SOLD OUT", "ソールドアウト", "当日券にて", "当日券あり", "当日券のみ", "当日券販売",
		"動画撮影OK", "静止画撮影OK", "撮影OK", "presents", "前物販",
	} {
		if strings.Contains(cleanLine, kw) {
			return true
		}
	}
	if strings.HasPrefix(cleanLine, "出演:") && noteMultiTimeRegex.FindStringIndex(cleanLine) == nil {
		return true
	}
	return false
}

func isGreetingOrFillerLine(cleanLine string) bool {
	for _, greet := range []string{
		"ご来場をお待ちしております",
		"ご来場お待ちしております",
		"お待ちしております",
		"お待ちしています",
		"お越しいただきありがとう",
		"ありがとうございました",
	} {
		if strings.Contains(cleanLine, greet) && !hasAlertOrDiscountKeyword("", cleanLine) {
			return true
		}
	}
	return isGenericBoilerplateDisclaimer(cleanLine)
}

func isRosterSectionHeader(norm, stripped string) bool {
	for _, h := range []string{"出演者（50音順）", "出演者(50音順)", "＜出演＞", "<出演>", "【出演】", "【出演者】"} {
		if strings.HasPrefix(norm, h) || strings.HasPrefix(stripped, h) {
			return true
		}
	}
	return false
}

func isOrganizerBoilerplateHeader(norm, stripped string) bool {
	for _, h := range []string{
		"【注意事項",
		"● 禁止事項",
		"●禁止事項",
		"● 入場順",
		"●入場順",
		"● ライブ、チケットに関する注意事項",
		"●ライブ、チケットに関する注意事項",
		"【ライブ、チケットに関する注意事項",
		"====",
	} {
		if strings.HasPrefix(norm, h) || strings.HasPrefix(stripped, h) {
			return true
		}
	}
	return false
}

func startsStructuredEventBlock(line, norm string) bool {
	for _, p := range []string{"🎤", "📸", "🎁", "📍", "🎪", "ライブ", "出演", "特典会", "指名入場特典", "入場特典", "■タイトル", "【イベント】"} {
		if strings.HasPrefix(line, p) || strings.HasPrefix(norm, p) {
			return true
		}
	}
	return false
}

func isGenericBoilerplateDisclaimer(cleanLine string) bool {
	for _, phrase := range []string{
		"返金等は出来兼ねます",
		"返金などは一切応じ",
		"返金は一切致しません",
		"返金の対応はいたしかね",
		"責任を負いません",
		"固くお断り致",
		"入場をお断りいた",
		"入場をお断りします",
		"ご退場をお願いする",
		"番号順にお呼び",
		"整理番号順となります",
		"お荷物、貴重品の管理",
		"入場規制をかける場合",
		"お間違えのないようにご注意",
	} {
		if strings.Contains(cleanLine, phrase) {
			return true
		}
	}
	return false
}

func sanitizeNoteLine(s string) string {
	out := noteURLRegex.ReplaceAllString(s, "")
	out = noteMentionRegex.ReplaceAllString(out, "")
	out = noteCaveatPrefixRegex.ReplaceAllString(strings.TrimSpace(out), "")
	out = noteBulletPrefixRegex.ReplaceAllString(strings.TrimSpace(out), "")
	out = strings.TrimSpace(strings.Join(strings.Fields(out), " "))
	if noteDrinkOnlyRegex.MatchString(out) {
		return ""
	}
	return out
}
