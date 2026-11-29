package resolve

import (
	"regexp"
	"strings"
	"time"

	"github.com/AobaIwaki123/taite-board/internal/candidate"
)

// ResolveOption configures multi-event and contextual resolution.
type ResolveOption func(*resolveOptions)

type resolveOptions struct {
	refTime time.Time
}

// WithReferenceTime supplies a post creation timestamp (JST or any zone; converted to JST)
// so relative date words ("明日", "今日", "今週土曜") can be resolved deterministically.
func WithReferenceTime(t time.Time) ResolveOption {
	return func(o *resolveOptions) {
		o.refTime = t
	}
}

var (
	// Numbered / circled event header markers at start of line
	circledSectionHeaderRegex = regexp.MustCompile(`^\s*([①②③④⑤])\s*(.*)$`)
	bracketSectionHeaderRegex = regexp.MustCompile(`^\s*(?:【(\d+)本目】|≪(\d+)部≫|\[([昼夜]公演)\])\s*(.*)$`)
	numericSectionHeaderRegex = regexp.MustCompile(`^\s*(\d+)[.．]\s+(.+)$`)
	sectionRefLineRegex       = regexp.MustCompile(`^\s*([①②③④⑤])\s*(?:https?://|の|は|[:：]|$)`)
	trailingMultiMarkerRegex  = regexp.MustCompile(`([①②③④⑤](?:の|は|https?://))`)

	dateHeaderLineRegex = regexp.MustCompile(`^\s*(?:🗓️?|📅)?\s*(?:(?:20\d\d)[年/.-])?\d{1,2}[月/]\d{1,2}`)
	eventSignalRegex    = regexp.MustCompile(`(?:『[^』\n]+』|「[^」\n]+」|会場|LIVE|出演|出番|特典会|物販|https?://|SHIBUYA|TOKYO|YOKOHAMA|HALL|RING|O-EAST|WWW|duo)`)
)

// ResolveMulti splits multi-event posts into independent section texts, routes cross-referenced
// ticket URLs/notes to their matching section, and assigns image index slices.
func (r *Resolver) ResolveMulti(text string, images []string, opts ...ResolveOption) ([]candidate.EventCandidate, []candidate.Evidence, bool) {
	var cfg resolveOptions
	for _, o := range opts {
		if o != nil {
			o(&cfg)
		}
	}

	sections, hasSeparateDates := splitMultiEventSections(text)
	if len(sections) <= 1 {
		cand, evs, needsAI := r.resolveSingleWithTime(text, images, cfg.refTime)
		if len(images) > 0 {
			cand.ImageIndices = allImageIndices(len(images))
		}
		return []candidate.EventCandidate{cand}, evs, needsAI
	}

	cands := make([]candidate.EventCandidate, 0, len(sections))
	var allEvidences []candidate.Evidence
	anyNeedsAI := false

	evenSplit := len(images) > 0 && len(images)%len(sections) == 0
	perEventImages := 0
	if evenSplit {
		perEventImages = len(images) / len(sections)
	}

	var sharedDate string
	for idx, secText := range sections {
		var secImages []string
		var imgIndices []int
		if len(images) > 0 {
			if evenSplit {
				start := idx * perEventImages
				end := start + perEventImages
				secImages = images[start:end]
				for i := start; i < end; i++ {
					imgIndices = append(imgIndices, i)
				}
			} else {
				secImages = images
				imgIndices = allImageIndices(len(images))
			}
		}

		cand, evs, needsAI := r.resolveSingleWithTime(secText, secImages, cfg.refTime)
		if idx == 0 && cand.Date != "" {
			sharedDate = cand.Date
		} else if !hasSeparateDates && cand.Date == "" && sharedDate != "" {
			cand.Date = sharedDate
		}
		cand.ImageIndices = imgIndices
		if needsAI {
			anyNeedsAI = true
		}
		cands = append(cands, cand)
		allEvidences = append(allEvidences, evs...)
	}

	return cands, allEvidences, anyNeedsAI
}

func allImageIndices(n int) []int {
	out := make([]int, n)
	for i := 0; i < n; i++ {
		out[i] = i
	}
	return out
}

type indexedSection struct {
	idx   int
	lines []string
}

func splitMultiEventSections(text string) ([]string, bool) {
	lines := strings.Split(text, "\n")
	if len(lines) < 2 {
		return []string{text}, false
	}

	// Pass 1: Look for numbered event sections (e.g. ① 『...』 / ② 『...』)
	var preamble []string
	var sections []indexedSection
	inAdmissionBonus := false

	for _, rawLine := range lines {
		trimmed := strings.TrimSpace(rawLine)
		if trimmed == "" || strings.Contains(trimmed, "『") {
			inAdmissionBonus = false
		} else if admissionBonusRegex.MatchString(trimmed) {
			inAdmissionBonus = true
		}

		// Trailing or cross-reference lines like "①https://..." or "②の撮影可能曲は『...』" route to existing sections
		if len(sections) >= 2 && containsCircledRef(trimmed) {
			routeFooterClause(sections, trimmed)
			continue
		}

		if idx, body, ok := parseEventMarkerHeader(trimmed, inAdmissionBonus); ok {
			if len(sections) >= 2 && idx > 0 && idx <= len(sections) && sectionRefLineRegex.MatchString(trimmed) {
				routeFooterClause(sections, trimmed)
				continue
			}
			sections = append(sections, indexedSection{idx: idx, lines: []string{body}})
			continue
		}

		if len(sections) == 0 {
			preamble = append(preamble, rawLine)
			continue
		}

		sections[len(sections)-1].lines = append(sections[len(sections)-1].lines, rawLine)
	}

	// Verify numbered sections genuinely look like multiple events (>= 2 sections with event signals)
	if len(sections) >= 2 {
		validCount := 0
		dateSet := make(map[string]bool)
		for _, s := range sections {
			joined := strings.Join(s.lines, "\n")
			if eventSignalRegex.MatchString(joined) {
				validCount++
			}
			if m := monthDayDateRegex.FindString(NormalizeText(joined)); m != "" {
				dateSet[m] = true
			}
		}
		if validCount >= 2 {
			headerPrefix := filterPreambleHeader(preamble)
			out := make([]string, 0, len(sections))
			for _, s := range sections {
				body := strings.Join(s.lines, "\n")
				if headerPrefix != "" {
					body = headerPrefix + "\n" + body
				}
				out = append(out, strings.TrimSpace(body))
			}
			return out, len(dateSet) > 1
		}
	}

	// Pass 2: Look for multiple distinct date-headed event blocks in weekend/weekly summaries
	var dateSections [][]string
	var preDate []string
	for _, rawLine := range lines {
		if dateHeaderLineRegex.MatchString(rawLine) {
			dateSections = append(dateSections, []string{rawLine})
		} else if len(dateSections) == 0 {
			preDate = append(preDate, rawLine)
		} else {
			dateSections[len(dateSections)-1] = append(dateSections[len(dateSections)-1], rawLine)
		}
	}
	if len(dateSections) >= 2 {
		signalCount := 0
		for _, ds := range dateSections {
			if eventSignalRegex.MatchString(strings.Join(ds, "\n")) {
				signalCount++
			}
		}
		if signalCount >= 2 {
			headerPrefix := filterPreambleHeader(preDate)
			out := make([]string, 0, len(dateSections))
			for _, ds := range dateSections {
				body := strings.Join(ds, "\n")
				if headerPrefix != "" {
					body = headerPrefix + "\n" + body
				}
				out = append(out, strings.TrimSpace(body))
			}
			return out, true
		}
	}

	return []string{text}, false
}

func parseEventMarkerHeader(trimmed string, inAdmissionBonus bool) (int, string, bool) {
	if inAdmissionBonus {
		return 0, "", false
	}
	if m := circledSectionHeaderRegex.FindStringSubmatch(trimmed); len(m) == 3 {
		idx := circledMarkerIndex(m[1])
		body := strings.TrimSpace(m[2])
		// Keep body even if empty so following lines attach, unless it starts immediately with "の" or "https://" when checking later
		return idx, body, idx > 0
	}
	if m := bracketSectionHeaderRegex.FindStringSubmatch(trimmed); len(m) >= 5 {
		body := strings.TrimSpace(m[len(m)-1])
		return 0, body, true
	}
	if m := numericSectionHeaderRegex.FindStringSubmatch(trimmed); len(m) == 3 {
		body := strings.TrimSpace(m[2])
		if eventSignalRegex.MatchString(body) {
			return 0, body, true
		}
	}
	return 0, "", false
}

func circledMarkerIndex(marker string) int {
	switch marker {
	case "①":
		return 1
	case "②":
		return 2
	case "③":
		return 3
	case "④":
		return 4
	case "⑤":
		return 5
	}
	return 0
}

func containsCircledRef(line string) bool {
	return trailingMultiMarkerRegex.MatchString(line)
}

func routeFooterClause(sections []indexedSection, line string) {
	// Split combined multi-reference sentences like "②の撮影可能曲は『A』、①の撮影可能曲は『B』"
	locs := trailingMultiMarkerRegex.FindAllStringIndex(line, -1)
	if len(locs) == 0 {
		return
	}
	var clauses []string
	for i, loc := range locs {
		end := len(line)
		if i+1 < len(locs) {
			end = locs[i+1][0]
		}
		clause := strings.TrimSpace(strings.TrimRight(line[loc[0]:end], "、。,. "))
		if clause != "" {
			clauses = append(clauses, clause)
		}
	}
	for _, clause := range clauses {
		idx := 0
		for _, r := range clause {
			idx = circledMarkerIndex(string(r))
			break
		}
		if idx >= 1 && idx <= len(sections) {
			// Strip leading circled marker + "の"/"は" only for non-URL notes? Wait: keep "撮影可能曲『...』" clean!
			cleaned := strings.TrimLeft(clause, "①②③④⑤")
			cleaned = strings.TrimPrefix(cleaned, "の")
			cleaned = strings.TrimPrefix(cleaned, "は")
			cleaned = strings.TrimSpace(cleaned)
			sections[idx-1].lines = append(sections[idx-1].lines, cleaned)
		}
	}
}

func filterPreambleHeader(lines []string) string {
	var kept []string
	for _, l := range lines {
		t := strings.TrimSpace(l)
		if t == "" {
			continue
		}
		// Keep date/relative-date context lines from preamble; drop generic hype intros like "明日は2本回し！"
		if fullYearDateRegex.MatchString(NormalizeText(t)) ||
			monthDayDateRegex.MatchString(NormalizeText(t)) ||
			strings.Contains(t, "本日") || strings.Contains(t, "今日") ||
			strings.Contains(t, "明日") || strings.Contains(t, "明後日") ||
			strings.Contains(t, "今夜") {
			kept = append(kept, t)
		}
	}
	return strings.Join(kept, "\n")
}

func resolveRelativeDate(norm string, refTime time.Time) (string, string, bool) {
	jst := time.FixedZone("Asia/Tokyo", 9*60*60)
	base := refTime.In(jst)
	baseDay := time.Date(base.Year(), base.Month(), base.Day(), 0, 0, 0, 0, jst)

	switch {
	case strings.Contains(norm, "明後日"):
		return baseDay.AddDate(0, 0, 2).Format("2006-01-02"), "明後日", true
	case strings.Contains(norm, "明日"):
		return baseDay.AddDate(0, 0, 1).Format("2006-01-02"), "明日", true
	case strings.Contains(norm, "本日"):
		return baseDay.Format("2006-01-02"), "本日", true
	case strings.Contains(norm, "今日"):
		return baseDay.Format("2006-01-02"), "今日", true
	case strings.Contains(norm, "今夜"):
		return baseDay.Format("2006-01-02"), "今夜", true
	}

	weekdays := []struct {
		token string
		day   time.Weekday
	}{
		{"日曜", time.Sunday},
		{"月曜", time.Monday},
		{"火曜", time.Tuesday},
		{"水曜", time.Wednesday},
		{"木曜", time.Thursday},
		{"金曜", time.Friday},
		{"土曜", time.Saturday},
	}
	for _, prefix := range []struct {
		label  string
		minAdd int
	}{{"来週", 7}, {"今週", 0}} {
		if !strings.Contains(norm, prefix.label) {
			continue
		}
		for _, wd := range weekdays {
			if strings.Contains(norm, prefix.label+wd.token) || strings.Contains(norm, prefix.label+strings.TrimSuffix(wd.token, "曜")) {
				delta := (int(wd.day) - int(baseDay.Weekday()) + 7) % 7
				target := baseDay.AddDate(0, 0, delta+prefix.minAdd)
				return target.Format("2006-01-02"), prefix.label + wd.token, true
			}
		}
	}
	return "", "", false
}

func detectEventStatus(text string) string {
	switch {
	case strings.Contains(text, "出演辞退") ||
		strings.Contains(text, "出演キャンセル") ||
		strings.Contains(text, "開催中止") ||
		strings.Contains(text, "イベント中止"):
		return "cancelled"
	case strings.Contains(text, "開催延期") ||
		strings.Contains(text, "公演延期"):
		return "postponed"
	default:
		return ""
	}
}
