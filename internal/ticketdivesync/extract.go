package ticketdivesync

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/AobaIwaki123/taite-board/internal/candidate"
	"github.com/AobaIwaki123/taite-board/internal/groups"
	"github.com/AobaIwaki123/taite-board/internal/resolve"
	"github.com/AobaIwaki123/taite-board/internal/schedule"
	"github.com/AobaIwaki123/taite-board/internal/source/ticketdive"
)

var (
	jstZone               = time.FixedZone("JST", 9*60*60)
	leadingTitleDateRegex = regexp.MustCompile(`^(?:20\d\d[./年-])?\d{1,2}[./月]\d{1,2}(?:日)?\s*(?:[（(][月火水木金土日祝][）)])?\s*`)
	detailVenueRegex      = regexp.MustCompile(`^(?:【\s*(?:会場|場所)\s*】|(?:会場|場所)\s*[:：])\s*(.+)$`)
	timeRangeRegex        = regexp.MustCompile(`(\d{1,2}):(\d{2})\s*[-~〜～ー―]\s*(\d{1,2}):(\d{2})`)
	tierPriceSuffixRegex  = regexp.MustCompile(`(?:[・\s]+\d[\d,]*円.*|\s*(?:前売り?|当日(?:券|会場払い)?)\s*$|※.*$)`)
)

// Extract converts a TicketDive artist summary and optional detailed event
// payload into low-priority AddSessionOptions. It only sets LiveStartTime when
// the event's timetable explicitly lists the group's own slot.
func Extract(group groups.Entry, summary ticketdive.ArtistEvent, detail *ticketdive.Event, resolver *resolve.Resolver) (schedule.AddSessionOptions, error) {
	var opts schedule.AddSessionOptions

	startRaw := firstStageStartAt(detail)
	if startRaw == "" {
		startRaw = strings.TrimSpace(summary.StartAt)
	}
	if startRaw == "" {
		return opts, fmt.Errorf("ticketdive event %q missing startAt", nonEmpty(summary.Slug, summary.ID))
	}
	startAt, err := parseTimestamp(startRaw)
	if err != nil {
		return opts, fmt.Errorf("ticketdive event %q invalid startAt %q: %w", nonEmpty(summary.Slug, summary.ID), startRaw, err)
	}
	startJST := startAt.In(jstZone)
	opts.Date = startJST.Format("2006-01-02")

	rawTitle := strings.TrimSpace(summary.Title)
	var rawDetail, rawVenue string
	var openTime, eventStartTime string
	eventStartTime = startJST.Format("15:04")

	if detail != nil {
		if t := strings.TrimSpace(detail.Name); t != "" {
			rawTitle = t
		}
		rawDetail = detail.Detail
		if len(detail.Stages) > 0 {
			st := detail.Stages[0]
			rawVenue = strings.TrimSpace(st.Venue.Name)
			if rawVenue == "" {
				rawVenue = strings.TrimSpace(st.StageName)
			}
			if openRaw := strings.TrimSpace(st.OpenAt); openRaw != "" {
				if ot, err := parseTimestamp(openRaw); err == nil {
					openTime = ot.In(jstZone).Format("15:04")
				}
			}
			if sRaw := strings.TrimSpace(st.StartAt); sRaw != "" {
				if stTime, err := parseTimestamp(sRaw); err == nil {
					eventStartTime = stTime.In(jstZone).Format("15:04")
				}
			}
		}
	}
	if rawVenue == "" {
		rawVenue = strings.TrimSpace(summary.VenueName)
	}
	if v := extractDetailVenue(rawDetail); v != "" && (rawVenue == "" || (resolver != nil && resolvesSameCanonical(resolver, rawVenue, v))) {
		rawVenue = v
	}

	opts.Title = cleanTicketDiveTitle(rawTitle)
	if opts.Title == "" {
		opts.Title = "ライブ出演 (" + opts.Date + ")"
	}

	if rawVenue == "" {
		opts.VenueName = "未定"
	} else if resolver != nil {
		cid, display, _, _ := resolver.ResolveVenueDetail(rawVenue, "")
		opts.VenueCanonicalID = cid
		opts.VenueName = nonEmpty(display, rawVenue)
	} else {
		opts.VenueName = rawVenue
	}

	aliases := buildGroupAliases(group)
	if rawDetail != "" && len(aliases) > 0 {
		slot := extractGroupTimetableSlot(rawDetail, aliases)
		opts.LiveStartTime = slot.liveStart
		opts.LiveEndTime = slot.liveEnd
		opts.BenefitStartTime = slot.benefitStart
		opts.BenefitEndTime = slot.benefitEnd
		opts.BenefitType = slot.benefitType
		if slot.extraNote != "" {
			opts.SpecialNotes = slot.extraNote
		}
	}

	slug := nonEmpty(summary.Slug, "")
	id := strings.TrimSpace(summary.ID)
	if detail != nil {
		slug = nonEmpty(detail.Slug, slug)
		id = nonEmpty(detail.ID, id)
	}
	opts.TicketURL = ticketdive.CanonicalEventURL(slug, id, summary.URL)
	opts.TicketPlatform = "TicketDive"
	opts.SourceTweetURL = opts.TicketURL

	if detail != nil {
		opts.TicketPrices = extractTicketDivePrices(detail.TicketGroups, rawDetail)
		for _, img := range detail.Images {
			if u := strings.TrimSpace(img); u != "" {
				opts.ImageURLs = append(opts.ImageURLs, u)
			}
		}
	} else {
		opts.TicketPrices = convertResolvePrices(resolve.ExtractTicketPrices(rawDetail))
	}
	if len(opts.ImageURLs) == 0 && strings.TrimSpace(summary.ImageSource) != "" {
		opts.ImageURLs = []string{strings.TrimSpace(summary.ImageSource)}
	}

	var noteParts []string
	if opts.LiveStartTime == "" && eventStartTime != "" {
		if openTime != "" && openTime != eventStartTime {
			noteParts = append(noteParts, fmt.Sprintf("イベント OPEN %s / START %s", openTime, eventStartTime))
		} else {
			noteParts = append(noteParts, fmt.Sprintf("イベント START %s", eventStartTime))
		}
	}
	if opts.SpecialNotes != "" {
		noteParts = append(noteParts, opts.SpecialNotes)
	}
	if extractedNotes := resolve.ExtractSpecialNotes(rawDetail, resolve.SpecialNotesOptions{
		Title: opts.Title,
	}); extractedNotes != "" {
		noteParts = append(noteParts, extractedNotes)
	}
	opts.SpecialNotes = ""
	for _, part := range noteParts {
		opts.SpecialNotes = schedule.MergeSpecialNotes(opts.SpecialNotes, part)
	}

	opts.PreserveExisting = true
	opts.LowPrioritySource = true
	opts.RequireMatchForFallback = true
	return opts, nil
}

func firstStageStartAt(detail *ticketdive.Event) string {
	if detail == nil || len(detail.Stages) == 0 {
		return ""
	}
	return strings.TrimSpace(detail.Stages[0].StartAt)
}

func parseTimestamp(raw string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return t, nil
	}
	return time.Parse(time.RFC3339, raw)
}

func cleanTicketDiveTitle(raw string) string {
	s := resolve.CleanWhitespace(resolve.StripDecorativeEmojis(raw))
	s = leadingTitleDateRegex.ReplaceAllString(s, "")
	s = strings.TrimSpace(s)
	s = strings.Trim(s, "『』「」｢｣")
	return resolve.CleanWhitespace(strings.TrimSpace(s))
}

func extractDetailVenue(detail string) string {
	for _, line := range strings.Split(detail, "\n") {
		t := resolve.NormalizeText(strings.TrimSpace(line))
		if m := detailVenueRegex.FindStringSubmatch(t); len(m) == 2 {
			return strings.TrimSpace(m[1])
		}
	}
	return ""
}

func resolvesSameCanonical(resolver *resolve.Resolver, a, b string) bool {
	ca, _, _, okA := resolver.ResolveVenueDetail(a, "")
	cb, _, _, okB := resolver.ResolveVenueDetail(b, "")
	return okA && okB && ca != "" && ca == cb
}

type groupSlotResult struct {
	liveStart    string
	liveEnd      string
	benefitStart string
	benefitEnd   string
	benefitType  string
	extraNote    string
}

func buildGroupAliases(group groups.Entry) []string {
	seen := make(map[string]bool)
	var out []string
	add := func(raw string) {
		norm := strings.ToLower(strings.TrimSpace(resolve.NormalizeText(raw)))
		if norm == "" || seen[norm] {
			return
		}
		seen[norm] = true
		out = append(out, norm)
	}
	add(group.Name)
	add(group.ShortName)
	for _, a := range group.Aliases {
		add(a)
	}
	return out
}

func lineMentionsAlias(line string, aliases []string) bool {
	norm := strings.ToLower(resolve.NormalizeText(line))
	for _, alias := range aliases {
		if strings.Contains(norm, alias) {
			return true
		}
	}
	return false
}

func extractGroupTimetableSlot(detail string, aliases []string) groupSlotResult {
	var res groupSlotResult
	var liveRanges []string
	matchedGroupInTimetable := false

	for _, rawLine := range strings.Split(detail, "\n") {
		line := resolve.NormalizeText(strings.TrimSpace(rawLine))
		if line == "" {
			continue
		}
		start, end := extractFirstTimeRange(line)
		if start == "" {
			continue
		}
		mentionsGroup := lineMentionsAlias(line, aliases)
		isBenefit := strings.Contains(line, "特典会") || strings.Contains(line, "物販")
		if mentionsGroup && isBenefit {
			if res.benefitStart == "" {
				res.benefitStart, res.benefitEnd = start, end
				if strings.Contains(line, "終演後") {
					res.benefitType = "終演後"
				} else {
					res.benefitType = "並行"
				}
			}
			continue
		}
		if mentionsGroup {
			matchedGroupInTimetable = true
			liveRanges = append(liveRanges, start+"-"+end)
			if res.liveStart == "" {
				res.liveStart, res.liveEnd = start, end
			}
			continue
		}
		if matchedGroupInTimetable && res.benefitStart == "" && (strings.Contains(line, "終演後特典会") || line == start+"〜"+end+" 特典会" || strings.HasSuffix(line, " 特典会") || strings.HasSuffix(line, "　特典会") || strings.HasPrefix(strings.TrimSpace(strings.ReplaceAll(line, "〜", "-")), start+"-"+end+" 特典会") || looksLikeGenericBenefitRow(line, start, end)) {
			res.benefitStart, res.benefitEnd = start, end
			res.benefitType = "終演後"
		}
	}
	if len(liveRanges) > 1 {
		res.extraNote = "複数出演: " + strings.Join(liveRanges, " / ")
	}
	return res
}

func looksLikeGenericBenefitRow(normLine, start, end string) bool {
	if !strings.Contains(normLine, "特典会") {
		return false
	}
	stripped := timeRangeRegex.ReplaceAllString(normLine, "")
	stripped = strings.TrimSpace(strings.Trim(stripped, "・:：()（）【】"))
	return stripped == "特典会" || stripped == "終演後特典会" || stripped == "終演後物販" || stripped == "終演後特典会・物販"
}

func extractFirstTimeRange(line string) (string, string) {
	m := timeRangeRegex.FindStringSubmatch(line)
	if len(m) != 5 {
		return "", ""
	}
	return padHHMM(m[1], m[2]), padHHMM(m[3], m[4])
}

func padHHMM(hStr, mStr string) string {
	h, err1 := strconv.Atoi(hStr)
	m, err2 := strconv.Atoi(mStr)
	if err1 != nil || err2 != nil || h < 0 || h > 29 || m < 0 || m > 59 {
		return ""
	}
	return fmt.Sprintf("%02d:%02d", h, m)
}

func extractTicketDivePrices(groupsList []ticketdive.TicketGroup, detail string) []schedule.TicketPrice {
	var primary []ticketdive.TicketGroup
	for _, g := range groupsList {
		nameNorm := strings.ToUpper(resolve.NormalizeText(g.Name))
		if strings.Contains(nameNorm, "OP") || strings.Contains(nameNorm, "オプション") || len(g.Types) > 8 {
			continue
		}
		primary = append(primary, g)
	}
	if len(primary) == 0 && len(groupsList) > 0 && len(groupsList[0].Types) <= 8 {
		primary = append(primary, groupsList[0])
	}

	var out []schedule.TicketPrice
	seen := make(map[string]bool)
	for _, g := range primary {
		for _, t := range g.Types {
			tier := cleanTicketDiveTier(t.Name)
			if tier == "" {
				continue
			}
			price := formatTicketDiveYen(t.Price)
			key := fmt.Sprintf("%s|%d", tier, t.Price)
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, schedule.TicketPrice{
				Tier:   tier,
				Price:  price,
				Amount: t.Price,
			})
		}
	}
	if len(out) > 0 {
		return out
	}
	return convertResolvePrices(resolve.ExtractTicketPrices(detail))
}

func cleanTicketDiveTier(raw string) string {
	s := resolve.CleanWhitespace(resolve.NormalizeText(raw))
	s = tierPriceSuffixRegex.ReplaceAllString(s, "")
	s = strings.TrimSpace(strings.TrimRight(s, "・:："))
	if strings.Count(s, "(") > strings.Count(s, ")") {
		s += ")"
	}
	return resolve.CleanWhitespace(s)
}

func formatTicketDiveYen(amount int) string {
	if amount <= 0 {
		return "¥0"
	}
	raw := strconv.Itoa(amount)
	if len(raw) <= 3 {
		return "¥" + raw
	}
	var b strings.Builder
	b.WriteRune('¥')
	rem := len(raw) % 3
	if rem > 0 {
		b.WriteString(raw[:rem])
		b.WriteByte(',')
	}
	for i := rem; i < len(raw); i += 3 {
		if i > rem {
			b.WriteByte(',')
		}
		b.WriteString(raw[i : i+3])
	}
	return b.String()
}

func convertResolvePrices(in []candidate.TicketPrice) []schedule.TicketPrice {
	if len(in) == 0 {
		return nil
	}
	out := make([]schedule.TicketPrice, 0, len(in))
	for _, p := range in {
		out = append(out, schedule.TicketPrice{
			Tier:   p.Tier,
			Price:  p.Price,
			Amount: p.Amount,
		})
	}
	return out
}

func nonEmpty(v, fallback string) string {
	if strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	return fallback
}
