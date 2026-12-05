package timetreesync

import (
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/AobaIwaki123/taite-board/internal/resolve"
	"github.com/AobaIwaki123/taite-board/internal/schedule"
	"github.com/AobaIwaki123/taite-board/internal/source/timetree"
)

var timeRange = regexp.MustCompile(`(\d{1,2}):(\d{2})\s*[-~〜～ー―]\s*(\d{1,2}):(\d{2})`)
var ticketLink = regexp.MustCompile(`(?i)(?:https?://)?(?:www\.)?(?:tiget\.net|t-dv\.com|ticketdive\.com|livepocket\.jp|eplus\.jp|ticketvillage\.jp|pia\.jp|l-tike\.com|buzz-ticket\.com)/[^\s）)]+`)
var dateOnlyLineRegex = regexp.MustCompile(`^(?:20\d\d[./年-])?\d{1,2}[./月]\d{1,2}(?:日)?(?:\s*[（(][月火水木金土日祝][）)])?(?:\s*[,、]\s*\d{1,2}(?:日)?(?:\s*[（(][月火水木金土日祝][）)])?)*$`)
var quotedTitleRegex = regexp.MustCompile(`[『「｢]([^』」｣\n\r]+)[』」｣]`)

// Extract only uses explicitly labelled performance information. Calendar
// startAt determines the date, never the performance start time.
func Extract(calendarID string, event timetree.Event) (schedule.AddSessionOptions, error) {
	var opts schedule.AddSessionOptions
	start, err := time.Parse(time.RFC3339, event.StartAt)
	if err != nil {
		return opts, fmt.Errorf("event %s: invalid startAt: %w", event.ID, err)
	}
	if event.ID == "" {
		return opts, fmt.Errorf("event ID is empty")
	}
	opts.Date = start.In(time.FixedZone("JST", 9*60*60)).Format("2006-01-02")
	strippedEventTitle := cleanText(strings.Trim(strings.TrimSpace(event.Title), "『』「」｢｣ "))
	firstLine := strings.SplitN(event.Description, "\n", 2)[0]
	labelText := resolve.NormalizeText(event.Title + " " + firstLine)
	firstPart, secondPart := strings.Contains(labelText, "1部"), strings.Contains(labelText, "2部")
	if firstPart && secondPart {
		return opts, fmt.Errorf("event %s: multiple session labels", event.ID)
	}
	if firstPart {
		opts.SessionName = "1部"
	} else if secondPart {
		opts.SessionName = "2部"
	}

	opts.VenueName = strings.TrimSpace(event.Location)
	if opts.VenueName == "" {
		opts.VenueName = "未定"
	}

	lines := strings.Split(event.Description, "\n")
	var extractedTitle string
	for i := 0; i < len(lines); i++ {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			continue
		}
		norm := resolve.NormalizeText(line)
		unbulleted := strings.TrimSpace(strings.TrimLeft(norm, "◆■◽▫️・● "))
		strippedLine := cleanText(unbulleted)

		if extractedTitle == "" {
			if unbulleted == "【イベント】" || unbulleted == "【タイトル】" || unbulleted == "タイトル" {
				if next := nextNonEmptyTrimmedLine(lines, i+1); next != "" {
					extractedTitle = cleanTitleFragment(next)
				}
			} else if strings.HasPrefix(unbulleted, "タイトル") {
				if val := strings.TrimSpace(strings.TrimLeft(strings.TrimPrefix(unbulleted, "タイトル"), " :：")); val != "" {
					extractedTitle = cleanTitleFragment(val)
				}
			} else if q := quotedTitleRegex.FindStringSubmatch(line); len(q) == 2 && isSafeDescriptionTitleLine(line, q[0]) {
				extractedTitle = strings.TrimSpace(q[1])
			}
		}

		switch {
		case opts.VenueName == "未定" && strings.HasPrefix(line, "📍"):
			opts.VenueName = strings.TrimSpace(strings.TrimLeft(strings.TrimPrefix(line, "📍"), " :："))
		case opts.VenueName == "未定" && (strings.HasPrefix(line, "🎪") || strings.HasPrefix(unbulleted, "会場:") || strings.HasPrefix(unbulleted, "場所:")):
			if _, value, ok := strings.Cut(unbulleted, ":"); ok && strings.TrimSpace(value) != "" {
				opts.VenueName = strings.TrimSpace(value)
			}
		case opts.VenueName == "未定" && (unbulleted == "【場所】" || unbulleted == "【会場】"):
			if next := nextNonEmptyTrimmedLine(lines, i+1); next != "" {
				opts.VenueName = cleanText(next)
			}
		case opts.VenueName == "未定" && (strings.HasPrefix(unbulleted, "会場 ") || strings.HasPrefix(unbulleted, "場所 ") || strings.HasPrefix(unbulleted, "会場　") || strings.HasPrefix(unbulleted, "場所　")):
			fields := strings.Fields(unbulleted)
			if len(fields) >= 2 {
				opts.VenueName = strings.TrimSpace(strings.Join(fields[1:], " "))
			}
		}

		liveCandidate := strings.HasPrefix(line, "🎤") ||
			strings.HasPrefix(unbulleted, "出演") ||
			strings.HasPrefix(unbulleted, "出番") ||
			strings.HasPrefix(strings.ToUpper(unbulleted), "LIVE") ||
			strings.HasPrefix(unbulleted, "ライブ")
		if opts.LiveStartTime == "" && liveCandidate {
			if a, b := explicitRange(strippedLine); a != "" {
				opts.LiveStartTime, opts.LiveEndTime = a, b
			}
		}

		benefitCandidate := strings.HasPrefix(line, "📸") ||
			strings.HasPrefix(unbulleted, "特典会") ||
			strings.HasPrefix(unbulleted, "物販")
		if opts.BenefitStartTime == "" && benefitCandidate {
			if a, b := explicitRange(strippedLine); a != "" {
				opts.BenefitStartTime, opts.BenefitEndTime = a, b
				if loc := timeRange.FindStringIndex(strippedLine); loc != nil {
					opts.Booth = strings.Trim(strings.TrimSpace(strippedLine[loc[1]:]), "（）() ")
				}
			}
		}

		if opts.AdmissionBonus == "" {
			if bonus, skip := extractTimeTreeBonus(lines, i, line); bonus != "" {
				opts.AdmissionBonus = bonus
				i += skip
			}
		}

		if opts.PhotoRule == "" {
			if strings.Contains(strippedLine, "全曲写真・動画撮影可能") || strings.Contains(strippedLine, "全曲動画・静止画撮影可能") {
				if !strings.Contains(strippedLine, "前方エリアのみ") {
					t := true
					opts.PhotoAvailable = &t
					opts.PhotoRule = strings.TrimPrefix(strippedLine, "※")
				}
			} else if strings.Contains(strippedLine, "指定曲のみ写真・動画撮影可能") {
				t := true
				opts.PhotoAvailable = &t
				opts.PhotoRule = strings.TrimPrefix(strippedLine, "※")
			}
		}
	}

	if extractedTitle == "" && (opts.VenueName == "未定" || strings.EqualFold(strippedEventTitle, cleanText(opts.VenueName)) || strings.Contains(strippedEventTitle, "ライブ")) {
		if descTitle := extractDescriptionEventTitle(lines, opts.VenueName, strippedEventTitle); descTitle != "" {
			extractedTitle = descTitle
		}
	}
	if extractedTitle != "" {
		opts.Title = extractedTitle
		if opts.VenueName == "未定" && strippedEventTitle != "" && !strings.HasPrefix(strippedEventTitle, "ライブ予定") && !strings.HasPrefix(strippedEventTitle, "ライブ@") && !strings.HasPrefix(strippedEventTitle, "ライブ @") && !strings.Contains(strippedEventTitle, "サーキット") {
			opts.VenueName = strippedEventTitle
		}
	} else {
		opts.Title = strippedEventTitle
	}

	if m := ticketLink.FindString(event.Description); m != "" {
		if !strings.Contains(m, "://") {
			m = "https://" + m
		}
		opts.TicketURL = m
	}
	if opts.TicketURL == "" && ticketLink.MatchString(event.URL) {
		opts.TicketURL = event.URL
	}
	if extractedPrices := resolve.ExtractTicketPrices(event.Description); len(extractedPrices) > 0 {
		prices := make([]schedule.TicketPrice, 0, len(extractedPrices))
		for _, p := range extractedPrices {
			prices = append(prices, schedule.TicketPrice{
				Tier:   p.Tier,
				Price:  p.Price,
				Amount: p.Amount,
			})
		}
		opts.TicketPrices = prices
	}
	opts.Title = cleanText(opts.Title)
	opts.AdmissionBonus = cleanText(opts.AdmissionBonus)
	opts.SpecialNotes = resolve.ExtractSpecialNotes(event.Description, resolve.SpecialNotesOptions{
		Title: opts.Title,
	})
	if opts.Title == "" {
		opts.Title = "ライブ出演 (" + opts.Date + ")"
	}
	if opts.VenueName == "" {
		opts.VenueName = "未定"
	}
	// Event.url can be a ticket link, so construct a stable TimeTree source URL.
	opts.SourceTweetURL = fmt.Sprintf("https://timetr.ee/p/%s/%s", calendarID, event.ID)
	opts.PreserveExisting = true
	opts.RequireMatchForFallback = true
	return opts, nil
}

func cleanText(s string) string {
	return resolve.StripDecorativeEmojis(s)
}

func cleanTitleFragment(s string) string {
	trimmed := strings.TrimSpace(s)
	if q := quotedTitleRegex.FindStringSubmatch(trimmed); len(q) == 2 {
		return cleanText(q[1])
	}
	return cleanText(strings.Trim(trimmed, "『』「」｢｣ "))
}

func nextNonEmptyTrimmedLine(lines []string, start int) string {
	for i := start; i < len(lines); i++ {
		if t := strings.TrimSpace(lines[i]); t != "" {
			return t
		}
	}
	return ""
}

func isSafeDescriptionTitleLine(line, quotedFull string) bool {
	if strings.Contains(line, "撮影") || strings.Contains(line, "撮可") || strings.Contains(line, "特典") {
		return false
	}
	outside := strings.Replace(line, quotedFull, "", 1)
	for _, kw := range []string{"プレゼント", "配布", "お渡し", "電子チケット"} {
		if strings.Contains(outside, kw) {
			return false
		}
	}
	return true
}

func extractDescriptionEventTitle(lines []string, venueName, eventTitle string) string {
	seenDate := false
	for _, raw := range lines {
		t := strings.TrimSpace(raw)
		if t == "" {
			continue
		}
		norm := resolve.NormalizeText(t)
		unbulleted := strings.TrimSpace(strings.TrimLeft(norm, "◆■◽▫️・● "))
		stripped := cleanText(unbulleted)
		if stripped == "" {
			continue
		}
		if dateOnlyLineRegex.MatchString(stripped) {
			seenDate = true
			continue
		}
		if !seenDate {
			continue
		}
		if venueName != "" && venueName != "未定" && strings.EqualFold(stripped, cleanText(venueName)) {
			return ""
		}
		if eventTitle != "" && strings.EqualFold(stripped, cleanText(eventTitle)) {
			return ""
		}
		for _, skip := range []string{"http", "#", "※", "会場:", "場所:", "開場:", "開演:", "OPEN", "START", "料金:", "チケット", "出演", "ライブ", "特典会", "指名入場特典", "入場特典", "【"} {
			if strings.HasPrefix(stripped, skip) || strings.HasPrefix(unbulleted, skip) {
				return ""
			}
		}
		return cleanTitleFragment(unbulleted)
	}
	return ""
}

func extractTimeTreeBonus(lines []string, idx int, line string) (string, int) {
	var body string
	found := false
	switch {
	case strings.HasPrefix(line, "🎁"):
		body = strings.TrimSpace(strings.TrimPrefix(line, "🎁"))
		found = true
	case strings.Contains(line, "🎁"):
		for _, prefix := range []string{"指名入場特典", "入場特典", "お目当て特典", "動員特典", "来場特典", "特典"} {
			if strings.HasPrefix(line, prefix) {
				_, after, _ := strings.Cut(line, "🎁")
				body = strings.TrimSpace(after)
				found = true
				break
			}
		}
	}
	if !found {
		return "", 0
	}
	consumed := 0
	var parts []string
	if body != "" {
		parts = append(parts, body)
	}
	for j := idx + 1; j < len(lines) && j <= idx+2; j++ {
		next := strings.TrimSpace(lines[j])
		if next == "" {
			break
		}
		if strings.HasPrefix(next, "※") || strings.HasPrefix(next, "http") || strings.HasPrefix(next, "■") || strings.HasPrefix(next, "●") {
			break
		}
		if len(parts) == 0 {
			parts = append(parts, next)
			consumed++
			continue
		}
		if strings.HasPrefix(next, "さらに") {
			cont := strings.TrimSpace(strings.TrimLeft(strings.TrimPrefix(next, "さらに"), "!！ "))
			if strings.HasPrefix(cont, "さらに") {
				cont = strings.TrimSpace(strings.TrimLeft(strings.TrimPrefix(cont, "さらに"), "!！ "))
			}
			if cont != "" {
				parts = append(parts, cont)
			}
			consumed++
			continue
		}
		break
	}
	return cleanText(strings.Join(parts, " + ")), consumed
}

func explicitRange(line string) (string, string) {
	m := timeRange.FindStringSubmatch(line)
	if len(m) != 5 {
		return "", ""
	}
	var h1, m1, h2, m2 int
	_, err := fmt.Sscanf(m[1]+":"+m[2]+" "+m[3]+":"+m[4], "%d:%d %d:%d", &h1, &m1, &h2, &m2)
	if err != nil || h1 > 29 || h2 > 29 || m1 > 59 || m2 > 59 || h2*60+m2 <= h1*60+m1 {
		return "", ""
	}
	return fmt.Sprintf("%02d:%02d", h1, m1), fmt.Sprintf("%02d:%02d", h2, m2)
}
