package resolve

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/AobaIwaki123/taite-board/internal/candidate"
)

//go:embed entities_default.json
var defaultEntitiesJSON []byte

type EntitiesData struct {
	Entities struct {
		Groups []struct {
			CanonicalID string   `json:"canonical_id"`
			Name        string   `json:"name"`
			ShortName   string   `json:"short_name"`
			Aliases     []string `json:"aliases"`
		} `json:"groups"`
		Venues []struct {
			CanonicalID string   `json:"canonical_id"`
			Name        string   `json:"name"`
			Area        string   `json:"area"`
			MapQuery    string   `json:"map_query"`
			Aliases     []string `json:"aliases"`
		} `json:"venues"`
	} `json:"entities"`
}

// Resolver resolves post content into structured event candidates using deterministic rules.
type Resolver struct {
	entities EntitiesData
}

// NewResolver initializes a resolver with curated entities.
func NewResolver(entitiesPath string) (*Resolver, error) {
	r := &Resolver{}
	// First load embedded defaults
	if len(defaultEntitiesJSON) > 0 {
		_ = json.Unmarshal(defaultEntitiesJSON, &r.entities)
	}

	// Override with external file if provided and readable
	if entitiesPath != "" {
		if data, err := os.ReadFile(entitiesPath); err == nil {
			_ = json.Unmarshal(data, &r.entities)
		}
	}

	return r, nil
}

var (
	fullYearDateRegex = regexp.MustCompile(`(20\d\d)[年/.-](\d{1,2})[月/.-](\d{1,2})`)
	monthDayDateRegex = regexp.MustCompile(`(\d{1,2})[月/](\d{1,2})日?`)

	liveTimeRegex        = regexp.MustCompile(`(?i)(?:LIVE|出演|出番|本番|ライブ)\s*[:：]?\s*(\d{1,2}:\d{2})\s*[-~〜ー―]\s*(\d{1,2}:\d{2})`)
	liveStartOnlyRegex   = regexp.MustCompile(`(?i)(?:LIVE|出演|出番|本番|ライブ)\s*[:：]?\s*(\d{1,2}:\d{2})\s*[~〜ー―-](?:\s*$|\s|[(（※])`)
	micOpenRegex         = regexp.MustCompile(`(?i)🎤\s*(?:開演|START)\s*[:：]?\s*(\d{1,2}:\d{2})(?:\s*[-~〜ー―]\s*(\d{1,2}:\d{2}))?`)
	openStartLineRegex   = regexp.MustCompile(`(?i)(?:OPEN|START|開場|開演)`)
	nonLiveTimeLineRegex = regexp.MustCompile(`(?i)(?:前物販|物販|特典会|販売開始|発売開始|チケ発|OPEN|開場|受付)`)
	benefitTimeRegex     = regexp.MustCompile(`(?i)(?:特典会|終演後物販|並行物販|物販|📸)(?:\s*[（(]([^）)\n\r]+)[）)])?\s*[:：]?\s*(?:終演後\s*[（(]?)?(\d{1,2}:\d{2})\s*[-~〜ー―]\s*(\d{1,2}:\d{2})[）)]?(?:\s*[（(]([^）)\n\r]+)[）)])?`)
	benefitStartRegex    = regexp.MustCompile(`(?i)(?:特典会|終演後物販|並行物販|物販|📸)(?:\s*[（(]([^）)\n\r]+)[）)])?\s*[:：]?\s*(?:終演後\s*[（(]?)?(\d{1,2}:\d{2})\s*[~〜ー―-]`)
	venueFallbackRegex   = regexp.MustCompile(`(?i)(?:会場|場所)\s*[:：]?\s*([^\n\r]+)`)
	genericTimeRegex     = regexp.MustCompile(`(\d{1,2}:\d{2})\s*[-~〜ー―]\s*(\d{1,2}:\d{2})`)

	admissionBonusRegex = regexp.MustCompile(`(?i)(?:入場特典|お目当て特典|指名入場特典|動員特典|来場特典|🎁|🎀入場特典決定🎀)\s*[:：]?\s*([^\n\r]+)`)
	titleQuoteRegex     = regexp.MustCompile(`[『「｢]([^』」｣\n\r]+)[』」｣]`)
	ticketURLRegex      = regexp.MustCompile(`https?://(?:[\w-]+\.)?(?:livepocket\.jp|tiget\.net|t-dv\.com|ticketdive\.com|eplus\.jp|ticketvillage\.jp|pia\.jp|l-tike\.com|buzz-ticket\.com)/[^\s)\]>」』"']+`)
	photoSongRegex      = regexp.MustCompile(`(?i)(?:(?:撮影可能曲|撮可曲|撮影曲|撮可)[^\n【『「｢]{0,20}(?:\n[^\n【『「｢]{0,20})?[【『「｢]([^】』」｣\n\r]+)[】』」｣])|(?:[【『「｢]([^】』」｣\n\r]+)[】』」｣]\s*(?:のみ)?\s*(?:動画|静止画|写真)?\s*(?:の)?\s*(?:撮影可能|撮影OK|撮可))`)
	photoSongNumberRx   = regexp.MustCompile(`(?:^|[^\d])(?:第\s*)?(\d{1,2})\s*曲目?`)
	photoGeneralRegex   = regexp.MustCompile(`(?i)(?:全曲)?(?:動画|静止画|写真)(?:の)?(?:撮影可能|撮影OK|撮可)`)
	photoStillOnlyRegex = regexp.MustCompile(`(?i)(?:静止画のみ|動画禁止|動画撮影不可|動画NG)`)
	photoDeniedRegex    = regexp.MustCompile(`(?i)(?:全面撮影禁止|撮影禁止|撮影NG|撮影不可|撮可なし)`)
	nextLiveMarkerRegex = regexp.MustCompile(`次(?:回|の)(?:の)?ライブはこちら`)
)

// scopeToNextLiveSection strips post-live thank-you preambles (e.g. "本日は…ありがとうございました / 次回のライブはこちら！")
// when the trailing block independently contains full upcoming-event signals (date + venue/time/title).
func scopeToNextLiveSection(text string) string {
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		if i == 0 || !nextLiveMarkerRegex.MatchString(line) {
			continue
		}
		tail := strings.TrimSpace(strings.Join(lines[i+1:], "\n"))
		if tail == "" {
			continue
		}
		normTail := NormalizeText(tail)
		hasDate := fullYearDateRegex.MatchString(normTail) || monthDayDateRegex.MatchString(normTail)
		hasEventDetail := strings.Contains(normTail, "会場") || strings.Contains(normTail, "出演") || strings.Contains(tail, "『") || strings.Contains(tail, "🎪") || strings.Contains(tail, "📍")
		if hasDate && hasEventDetail {
			return tail
		}
	}
	return text
}

// NormalizeText standardizes full-width digits, punctuation, and whitespace into standard ASCII.
func NormalizeText(s string) string {
	var sb strings.Builder
	for _, r := range s {
		switch {
		case r >= '０' && r <= '９':
			sb.WriteRune(r - '０' + '0')
		case r == '：':
			sb.WriteRune(':')
		case r == '〜' || r == '～' || r == '―':
			sb.WriteRune('-')
		case r == '　':
			sb.WriteRune(' ')
		default:
			sb.WriteRune(r)
		}
	}
	return sb.String()
}

// Resolve analyzes post text and image metadata, returning an EventCandidate and evidence list.
func (r *Resolver) Resolve(text string, images []string) (candidate.EventCandidate, []candidate.Evidence, bool) {
	return r.resolveSingleWithTime(text, images, time.Time{})
}

func (r *Resolver) resolveSingleWithTime(text string, images []string, refTime time.Time) (candidate.EventCandidate, []candidate.Evidence, bool) {
	text = scopeToNextLiveSection(text)
	norm := NormalizeText(text)
	var cand candidate.EventCandidate
	var evidences []candidate.Evidence

	// 1. Resolve Group
	for _, g := range r.entities.Entities.Groups {
		matched := false
		for _, alias := range g.Aliases {
			if strings.Contains(norm, NormalizeText(alias)) {
				matched = true
				break
			}
		}
		if matched {
			cand.GroupRaw = g.Name
			cand.GroupCanonicalID = g.CanonicalID
			evidences = append(evidences, candidate.Evidence{
				Field:      "group_canonical_id",
				Source:     "text",
				Quote:      g.Name,
				Confidence: 1.0,
			})
			break
		}
	}
	// Default to Ribbon Clock if only one group configured
	if cand.GroupCanonicalID == "" && len(r.entities.Entities.Groups) > 0 {
		cand.GroupRaw = r.entities.Entities.Groups[0].Name
		cand.GroupCanonicalID = r.entities.Entities.Groups[0].CanonicalID
	}

	// 2. Resolve Venue
	for _, v := range r.entities.Entities.Venues {
		matched := false
		for _, alias := range v.Aliases {
			if strings.Contains(norm, NormalizeText(alias)) {
				matched = true
				break
			}
		}
		if matched {
			cand.VenueRaw = v.Name
			cand.VenueCanonicalID = v.CanonicalID
			evidences = append(evidences, candidate.Evidence{
				Field:      "venue_canonical_id",
				Source:     "text",
				Quote:      v.Name,
				Confidence: 1.0,
			})
			break
		}
	}
	if cand.VenueRaw == "" {
		if m := venueFallbackRegex.FindStringSubmatch(norm); len(m) == 2 {
			cand.VenueRaw = strings.TrimSpace(m[1])
			evidences = append(evidences, candidate.Evidence{
				Field:      "venue_raw",
				Source:     "text",
				Quote:      m[0],
				Confidence: 0.8,
			})
		}
	}

	// 3. Resolve Date
	if m := fullYearDateRegex.FindStringSubmatch(norm); len(m) == 4 {
		year := m[1]
		month, _ := strconv.Atoi(m[2])
		day, _ := strconv.Atoi(m[3])
		cand.Date = fmt.Sprintf("%s-%02d-%02d", year, month, day)
		evidences = append(evidences, candidate.Evidence{
			Field:      "date",
			Source:     "text",
			Quote:      m[0],
			Confidence: 1.0,
		})
	} else if m := monthDayDateRegex.FindStringSubmatch(norm); len(m) == 3 {
		month, _ := strconv.Atoi(m[1])
		day, _ := strconv.Atoi(m[2])
		year := 2026
		if !refTime.IsZero() {
			ref := refTime
			Y := ref.Year()
			years := []int{Y - 1, Y, Y + 1}

			type candidateYear struct {
				year  int
				score float64
			}
			var candidates []candidateYear

			extractedWd := extractWeekday(norm, m[0])
			expectedWd, hasWd := weekdayMap[extractedWd]

			for _, y := range years {
				d := time.Date(y, time.Month(month), day, 0, 0, 0, 0, ref.Location())
				if d.Month() != time.Month(month) || d.Day() != day {
					continue
				}

				diffDays := d.Sub(ref).Hours() / 24
				inRange := diffDays >= -90 && diffDays <= 270

				wdMatch := true
				if hasWd {
					wdMatch = (d.Weekday() == expectedWd)
				}

				score := 0.0
				if inRange {
					score += 10.0
				}
				if wdMatch {
					score += 5.0
				}
				absDiff := diffDays
				if absDiff < 0 {
					absDiff = -absDiff
				}
				score += (1000.0 - absDiff) / 10000.0

				candidates = append(candidates, candidateYear{year: y, score: score})
			}

			if len(candidates) > 0 {
				best := candidates[0]
				for _, c := range candidates[1:] {
					if c.score > best.score {
						best = c
					}
				}
				year = best.year
			} else {
				year = Y
			}
		}
		cand.Date = fmt.Sprintf("%04d-%02d-%02d", year, month, day)
		evidences = append(evidences, candidate.Evidence{
			Field:      "date",
			Source:     "text",
			Quote:      m[0],
			Confidence: 0.9,
		})
	} else if !refTime.IsZero() {
		if relDate, quote, ok := resolveRelativeDate(norm, refTime); ok {
			cand.Date = relDate
			evidences = append(evidences, candidate.Evidence{
				Field:      "date",
				Source:     "text",
				Quote:      quote,
				Confidence: 0.85,
			})
		}
	}

	// 4. Resolve Live Time (including multiple slots and open-ended start times)
	liveMatches := liveTimeRegex.FindAllStringSubmatch(norm, -1)
	if len(liveMatches) > 0 {
		cand.LiveStartRaw = padTime(liveMatches[0][1])
		cand.LiveEndRaw = padTime(liveMatches[0][2])
		evidences = append(evidences, candidate.Evidence{
			Field:      "live_start_raw",
			Source:     "text",
			Quote:      liveMatches[0][0],
			Confidence: 0.95,
		})
	} else if m := liveStartOnlyRegex.FindStringSubmatch(norm); len(m) == 2 {
		cand.LiveStartRaw = padTime(m[1])
		evidences = append(evidences, candidate.Evidence{
			Field:      "live_start_raw",
			Source:     "text",
			Quote:      m[0],
			Confidence: 0.85,
		})
	} else if m := micOpenRegex.FindStringSubmatch(norm); len(m) >= 2 {
		cand.LiveStartRaw = padTime(m[1])
		if len(m) >= 3 && m[2] != "" {
			cand.LiveEndRaw = padTime(m[2])
		}
		evidences = append(evidences, candidate.Evidence{
			Field:      "live_start_raw",
			Source:     "text",
			Quote:      m[0],
			Confidence: 0.85,
		})
	}

	// 5. Resolve Benefit Time & Booth (skipping pre-merch 前物販 lines, which belong in special_notes)
	for _, line := range strings.Split(norm, "\n") {
		if strings.Contains(line, "前物販") {
			continue
		}
		if m := benefitTimeRegex.FindStringSubmatch(line); len(m) >= 4 {
			cand.BenefitStartRaw = padTime(m[2])
			cand.BenefitEndRaw = padTime(m[3])
			evidences = append(evidences, candidate.Evidence{
				Field:      "benefit_start_raw",
				Source:     "text",
				Quote:      m[0],
				Confidence: 0.95,
			})
			booth := strings.TrimSpace(m[4])
			if booth == "" {
				booth = strings.TrimSpace(m[1])
			}
			if booth != "" {
				cand.BenefitBoothRaw = booth
				evidences = append(evidences, candidate.Evidence{
					Field:      "benefit_booth_raw",
					Source:     "text",
					Quote:      cand.BenefitBoothRaw,
					Confidence: 0.9,
				})
			} else if strings.Contains(m[0], "終演後") {
				cand.BenefitBoothRaw = "終演後"
			}
			break
		}
		if m := benefitStartRegex.FindStringSubmatch(line); len(m) >= 3 {
			cand.BenefitStartRaw = padTime(m[2])
			evidences = append(evidences, candidate.Evidence{
				Field:      "benefit_start_raw",
				Source:     "text",
				Quote:      m[0],
				Confidence: 0.9,
			})
			if booth := strings.TrimSpace(m[1]); booth != "" {
				cand.BenefitBoothRaw = booth
			} else if strings.Contains(m[0], "終演後") {
				cand.BenefitBoothRaw = "終演後"
			}
			break
		}
	}

	// Extract Ticket URL if present in text
	if m := ticketURLRegex.FindString(text); m != "" {
		cand.TicketURL = m
		evidences = append(evidences, candidate.Evidence{
			Field:      "ticket_url",
			Source:     "text",
			Quote:      m,
			Confidence: 0.95,
		})
	}
	if prices := ExtractTicketPrices(text); len(prices) > 0 {
		cand.TicketPrices = prices
		summary := make([]string, 0, len(prices))
		for _, p := range prices {
			summary = append(summary, strings.TrimSpace(p.Tier+" "+p.Price))
		}
		evidences = append(evidences, candidate.Evidence{
			Field:      "ticket_prices",
			Source:     "text",
			Quote:      strings.Join(summary, " / "),
			Confidence: 0.9,
		})
	}

	// If no liveTime found yet, check genericTimeRegex ignoring OPEN/START, pre-merch, merch, benefit, and ticket sale lines
	if cand.LiveStartRaw == "" {
		for _, line := range strings.Split(norm, "\n") {
			if nonLiveTimeLineRegex.MatchString(line) {
				continue
			}
			if openStartLineRegex.MatchString(line) && !strings.Contains(line, "出演") && !strings.Contains(line, "LIVE") && !strings.Contains(line, "出番") {
				continue
			}
			if m := genericTimeRegex.FindStringSubmatch(line); len(m) == 3 {
				if padTime(m[1]) != cand.BenefitStartRaw {
					cand.LiveStartRaw = padTime(m[1])
					cand.LiveEndRaw = padTime(m[2])
					evidences = append(evidences, candidate.Evidence{
						Field:      "live_start_raw",
						Source:     "text",
						Quote:      m[0],
						Confidence: 0.8,
					})
					break
				}
			}
		}
	}

	// Extract Clean Title (prefer quoted event title, ignoring photo song / bonus gift lines)
	cand.Title = extractCleanTitle(text, cand.LiveStartRaw == "" && cand.VenueRaw == "")

	// 6. Extract Admission Bonus & Photo Regulations (Patch Detection)
	if bonus, quote := extractAdmissionBonus(text); bonus != "" {
		cand.AdmissionBonus = bonus
		evidences = append(evidences, candidate.Evidence{
			Field:      "admission_bonus",
			Source:     "text",
			Quote:      quote,
			Confidence: 0.9,
		})
	}

	// Photo song & fine-grained photo policy extraction
	if photoDeniedRegex.MatchString(text) {
		denied := false
		cand.PhotoAllowed = &denied
		cand.PhotoNotes = strings.TrimSpace(photoDeniedRegex.FindString(text))
		evidences = append(evidences, candidate.Evidence{
			Field:      "photo_allowed",
			Source:     "text",
			Quote:      cand.PhotoNotes,
			Confidence: 0.95,
		})
	} else if song, songNum, matchLine, ok := ExtractPhotoSongDetails(text); ok {
		cand.PhotoSong = song
		cand.PhotoSongNumber = songNum
		allowed := true
		cand.PhotoAllowed = &allowed

		if photoStillOnlyRegex.MatchString(text) || strings.Contains(matchLine, "静止画") {
			cand.PhotoDevice = "still_only"
		} else if strings.Contains(matchLine, "動画") {
			cand.PhotoDevice = "video_ok"
		} else {
			cand.PhotoDevice = "photo_ok"
		}
		evidences = append(evidences, candidate.Evidence{
			Field:      "photo_song",
			Source:     "text",
			Quote:      strings.TrimSpace(matchLine),
			Confidence: 0.95,
		})
	} else if m := photoGeneralRegex.FindStringSubmatch(text); len(m) > 0 {
		allowed := true
		cand.PhotoAllowed = &allowed
		if strings.Contains(m[0], "全曲") {
			cand.PhotoSong = "全曲"
		}
		if photoStillOnlyRegex.MatchString(text) || strings.Contains(m[0], "静止画") {
			cand.PhotoDevice = "still_only"
		} else if strings.Contains(m[0], "動画") {
			cand.PhotoDevice = "video_ok"
		} else {
			cand.PhotoDevice = "photo_ok"
		}
		evidences = append(evidences, candidate.Evidence{
			Field:      "photo_allowed",
			Source:     "text",
			Quote:      m[0],
			Confidence: 0.9,
		})
	} else if m := photoStillOnlyRegex.FindStringSubmatch(text); len(m) > 0 {
		allowed := true
		cand.PhotoAllowed = &allowed
		cand.PhotoDevice = "still_only"
		evidences = append(evidences, candidate.Evidence{
			Field:      "photo_allowed",
			Source:     "text",
			Quote:      m[0],
			Confidence: 0.9,
		})
	}

	// 6.5 Extract Special Notes + multi-slot / cancellation/postponement guards
	cand.EventStatus = detectEventStatus(text)
	var extraNotes []string
	if cand.EventStatus == "cancelled" {
		extraNotes = append(extraNotes, "開催中止・出演辞退の告知")
	} else if cand.EventStatus == "postponed" {
		extraNotes = append(extraNotes, "開催延期・変更の告知")
	}
	if len(liveMatches) > 1 {
		var slots []string
		for _, lm := range liveMatches {
			slots = append(slots, padTime(lm[1])+"-"+padTime(lm[2]))
		}
		extraNotes = append(extraNotes, "出演枠: "+strings.Join(slots, " / "))
	}
	if notes := ExtractSpecialNotes(text, SpecialNotesOptions{Title: cand.Title}); notes != "" {
		extraNotes = append(extraNotes, notes)
	}
	if len(extraNotes) > 0 {
		cand.SpecialNotes = strings.Join(extraNotes, " / ")
		evidences = append(evidences, candidate.Evidence{
			Field:      "special_notes",
			Source:     "text",
			Quote:      cand.SpecialNotes,
			Confidence: 0.85,
		})
	}

	// If no live start time but perk, photo info, status change, or venue-less special note is present, mark as patch
	if cand.LiveStartRaw == "" && (cand.AdmissionBonus != "" || cand.PhotoSong != "" || cand.PhotoAllowed != nil || cand.EventStatus != "" || (cand.VenueRaw == "" && cand.SpecialNotes != "")) {
		cand.IsPatch = true
	}

	// 7. Evaluate NeedsAI
	// If timetable image exists and live start time is missing or incomplete:
	needsAI := false
	if len(images) > 0 {
		if cand.LiveStartRaw == "" || cand.LiveEndRaw == "" {
			needsAI = true
		}
	}

	return cand, evidences, needsAI
}

func padTime(t string) string {
	parts := strings.Split(t, ":")
	if len(parts) != 2 {
		return t
	}
	h, err := strconv.Atoi(parts[0])
	if err != nil {
		return t
	}
	m, err := strconv.Atoi(parts[1])
	if err != nil {
		return t
	}
	return fmt.Sprintf("%02d:%02d", h, m)
}

// ResolveVenueName resolves a raw venue string against canonical entities.
func (r *Resolver) ResolveVenueName(venueName string) (canonicalID, displayName string) {
	cid, display, _, _ := r.ResolveVenueDetail(venueName, "")
	return cid, display
}

// ResolveVenueDetail resolves a raw venue string and optional existing canonical ID against curated entities.
func (r *Resolver) ResolveVenueDetail(venueName, existingCanonicalID string) (canonicalID, displayName, mapQuery string, matched bool) {
	rawName := strings.TrimSpace(venueName)
	rawCID := strings.TrimSpace(existingCanonicalID)
	if rawName == "" && rawCID == "" {
		return "", "", "", false
	}

	norm := NormalizeText(rawName)

	// 1. Exact canonical_id, display name, or exact alias match
	for _, v := range r.entities.Entities.Venues {
		if rawCID != "" && strings.EqualFold(v.CanonicalID, rawCID) {
			return v.CanonicalID, v.Name, firstNonEmptyString(v.MapQuery, v.Name), true
		}
		if norm != "" && strings.EqualFold(NormalizeText(v.Name), norm) {
			return v.CanonicalID, v.Name, firstNonEmptyString(v.MapQuery, v.Name), true
		}
		for _, alias := range v.Aliases {
			if norm != "" && strings.EqualFold(NormalizeText(alias), norm) {
				return v.CanonicalID, v.Name, firstNonEmptyString(v.MapQuery, v.Name), true
			}
		}
	}

	// 2. Substring match on multi-character aliases
	if norm != "" {
		for _, v := range r.entities.Entities.Venues {
			for _, alias := range v.Aliases {
				aNorm := NormalizeText(alias)
				if len([]rune(aNorm)) < 4 {
					continue
				}
				if strings.Contains(strings.ToLower(norm), strings.ToLower(aNorm)) {
					return v.CanonicalID, v.Name, firstNonEmptyString(v.MapQuery, v.Name), true
				}
			}
		}
	}

	if rawCID != "" {
		return rawCID, rawName, rawName, false
	}
	slug := strings.ToLower(strings.ReplaceAll(rawName, " ", "-"))
	return fmt.Sprintf("venue:%s", slug), rawName, rawName, false
}

func firstNonEmptyString(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// ExtractPhotoSongDetails extracts a track-specific photo-allowed song name, 1-based song number (if specified),
// and matched snippet/line from arbitrary Japanese event announcement text.
func ExtractPhotoSongDetails(text string) (song string, songNumber int, matchLine string, ok bool) {
	if strings.TrimSpace(text) == "" {
		return "", 0, "", false
	}
	if m := photoSongRegex.FindStringSubmatch(text); len(m) > 1 {
		s := m[1]
		if s == "" && len(m) > 2 {
			s = m[2]
		}
		song = strings.TrimSpace(s)
		matchLine = m[0]
		normLine := NormalizeText(matchLine)
		if nm := photoSongNumberRx.FindStringSubmatch(normLine); len(nm) > 1 {
			if n, err := strconv.Atoi(nm[1]); err == nil && n >= 1 {
				songNumber = n
			}
		}
		for _, line := range strings.Split(text, "\n") {
			if strings.Contains(line, m[0]) || (song != "" && strings.Contains(line, song)) {
				matchLine = line
				if songNumber == 0 {
					if nm := photoSongNumberRx.FindStringSubmatch(NormalizeText(line)); len(nm) > 1 {
						if n, err := strconv.Atoi(nm[1]); err == nil && n >= 1 {
							songNumber = n
						}
					}
				}
				break
			}
		}
		return song, songNumber, strings.TrimSpace(matchLine), song != ""
	}
	if m := photoSongNumberRx.FindStringSubmatch(NormalizeText(text)); len(m) > 1 && strings.Contains(text, "曲目") {
		if n, err := strconv.Atoi(m[1]); err == nil && n >= 1 {
			return "", n, strings.TrimSpace(text), false
		}
	}
	return "", 0, "", false
}

// CleanWhitespace trims extra spacing and preserves newlines.
func CleanWhitespace(s string) string {
	lines := strings.Split(s, "\n")
	var cleaned []string
	for _, l := range lines {
		trimmed := strings.TrimRightFunc(l, unicode.IsSpace)
		cleaned = append(cleaned, trimmed)
	}
	return strings.TrimSpace(strings.Join(cleaned, "\n"))
}

func extractCleanTitle(text string, strictPatchNoFallback ...bool) string {
	skipUnquotedFallback := len(strictPatchNoFallback) > 0 && strictPatchNoFallback[0]
	for _, line := range strings.Split(text, "\n") {
		t := strings.TrimSpace(line)
		if t == "" || strings.Contains(t, "撮影") || strings.Contains(t, "撮可") {
			continue
		}
		if m := titleQuoteRegex.FindStringSubmatch(t); len(m) == 2 {
			if isNonTitleQuotedLine(t, m[0], m[1]) {
				continue
			}
			return strings.TrimSpace(m[1])
		}
	}
	if skipUnquotedFallback {
		return ""
	}
	for _, line := range strings.Split(text, "\n") {
		t := strings.TrimSpace(line)
		if isNonTitleUnquotedLine(t) {
			continue
		}
		cleaned := strings.TrimFunc(t, func(r rune) bool {
			return unicode.IsSpace(r) || r == '🎀' || r == '✨' || r == '🎂' || r == '🤍' || r == '🕰' || r == '\ufe0f'
		})
		if cleaned != "" {
			return cleaned
		}
	}
	return ""
}

func isNonTitleQuotedLine(line, fullMatch, inner string) bool {
	if strings.HasPrefix(strings.TrimSpace(line), "🎁") {
		return true
	}
	for _, kw := range []string{"入場特典", "お目当て特典", "指名入場特典", "動員特典", "来場特典", "新規特典", "特典情報"} {
		if strings.Contains(line, kw) || strings.Contains(inner, kw) {
			return true
		}
	}
	outside := strings.Replace(line, fullMatch, "", 1)
	for _, kw := range []string{"プレゼント", "配布", "贈呈", "進呈", "お渡し", "を特典", "が特典", "ハッシュタグ", "タグ"} {
		if strings.Contains(outside, kw) {
			return true
		}
	}
	return false
}

func isNonTitleUnquotedLine(line string) bool {
	if line == "" || strings.HasPrefix(line, "/") || strings.HasPrefix(line, "\\") ||
		strings.HasPrefix(line, "http://") || strings.HasPrefix(line, "https://") ||
		strings.HasPrefix(line, "※") || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "🎁") ||
		strings.HasPrefix(line, "①") || strings.HasPrefix(line, "②") || strings.HasPrefix(line, "③") || strings.HasPrefix(line, "④") ||
		strings.HasPrefix(line, "・") || strings.HasPrefix(line, "▶") {
		return true
	}
	norm := strings.TrimSpace(NormalizeText(line))
	for _, kw := range []string{
		"明日のライブ", "次回LIVE", "次回のライブ",
		"入場特典", "お目当て特典", "指名入場特典", "動員特典", "来場特典", "新規特典",
		"特典情報", "プレゼント", "お渡し", "配布",
		"前売りチケット", "予定枚数終了", "完売", "当日券", "チケット販売", "先行予約", "一般発売",
		"ご来場", "お待ちして", "お楽しみに", "ありがとうございま", "お目当てでご入場",
		"について", "お知らせ", "ご案内",
	} {
		if strings.Contains(norm, kw) {
			return true
		}
	}
	for _, prefix := range []string{
		"🗓", "📅", "📍", "🎪", "🎤", "📸", "🎟", "🪄", "⏰", "🚨", "⚠", "🉐", "🌹",
		"日付:", "日時:", "会場:", "場所:", "開場:", "開演:", "出演:", "出番:", "LIVE:", "特典会:", "物販:", "料金:", "チケット:",
	} {
		if strings.HasPrefix(line, prefix) || strings.HasPrefix(norm, prefix) {
			return true
		}
	}
	for _, suffix := range []string{"、", "。", "ください", "方に", "ます!", "ます！", "です!", "です！", "ました!", "ました！", "となります"} {
		if strings.HasSuffix(norm, suffix) {
			return true
		}
	}
	return false
}

func extractAdmissionBonus(text string) (string, string) {
	m := admissionBonusRegex.FindStringSubmatch(text)
	if len(m) <= 1 {
		return "", ""
	}
	header := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(m[1]), "🎁"))
	if header == "" {
		return "", ""
	}
	if choiceSummary := extractBonusChoiceLines(text, m[0]); choiceSummary != "" && !strings.Contains(header, "①") {
		return header + "（" + choiceSummary + "）", m[0]
	}
	if isBonusAnnouncementHeader(header) {
		if detail := extractFollowingBonusDetail(text, m[0]); detail != "" {
			return detail, m[0] + " / " + detail
		}
	}
	return header, m[0]
}

func isBonusAnnouncementHeader(header string) bool {
	for _, concrete := range []string{"チェキ", "写メ", "動画", "トーク", "券", "ポイント", "ブロマイド", "写真", "グッズ", "ステッカー", "無料", "引換", "円", "1D", "ドリンク", "サイン", "特典:"} {
		if strings.Contains(header, concrete) {
			return false
		}
	}
	norm := NormalizeText(header)
	for _, ann := range []string{"決定", "お知らせ", "解禁", "発表", "詳細", "こちら"} {
		if strings.Contains(norm, ann) {
			return true
		}
	}
	return false
}

func extractFollowingBonusDetail(text, matchLine string) string {
	lines := strings.Split(text, "\n")
	startIdx := -1
	for i, l := range lines {
		if strings.Contains(l, matchLine) {
			startIdx = i
			break
		}
	}
	if startIdx < 0 {
		return ""
	}
	blankGapUsed := false
	scanned := 0
	for i := startIdx + 1; i < len(lines) && scanned < 5; i++ {
		t := strings.TrimSpace(lines[i])
		if t == "" {
			if scanned == 0 && !blankGapUsed {
				blankGapUsed = true
				continue
			}
			break
		}
		scanned++
		if isBonusStopLine(t) {
			break
		}
		if q := titleQuoteRegex.FindStringSubmatch(t); len(q) == 2 && !strings.Contains(t, "撮影") && !strings.Contains(t, "撮可") {
			if val := strings.TrimSpace(q[1]); val != "" {
				return val
			}
		}
	}
	return ""
}

func isBonusStopLine(t string) bool {
	norm := NormalizeText(t)
	for _, p := range []string{"http://", "https://", "🗓", "📅", "📍", "🎪", "🎤", "📸", "🎟", "日付:", "日時:", "会場:", "場所:", "料金:", "チケット:", "前売り", "当日券", "皆さま", "皆様"} {
		if strings.HasPrefix(t, p) || strings.HasPrefix(norm, p) {
			return true
		}
	}
	return false
}

func extractBonusChoiceLines(text, matchLine string) string {
	lines := strings.Split(text, "\n")
	startIdx := -1
	for i, l := range lines {
		if strings.Contains(l, matchLine) {
			startIdx = i
			break
		}
	}
	if startIdx < 0 {
		return ""
	}
	var choices []string
	blankGapUsed := false
	for i := startIdx + 1; i < len(lines) && len(choices) < 4; i++ {
		t := strings.TrimSpace(lines[i])
		if t == "" {
			if len(choices) == 0 && !blankGapUsed {
				blankGapUsed = true
				continue
			}
			break
		}
		if strings.HasPrefix(t, "①") || strings.HasPrefix(t, "②") || strings.HasPrefix(t, "③") || strings.HasPrefix(t, "④") {
			choices = append(choices, t)
		} else {
			break
		}
	}
	return strings.Join(choices, " / ")
}

var (
	weekdayMap = map[string]time.Weekday{
		"日": time.Sunday,
		"月": time.Monday,
		"火": time.Tuesday,
		"水": time.Wednesday,
		"木": time.Thursday,
		"金": time.Friday,
		"土": time.Saturday,
	}
	weekdayTailRegex = regexp.MustCompile(`^\s*[([（【≪]?([日月火水木金土])`)
)

func extractWeekday(norm string, match string) string {
	idx := strings.Index(norm, match)
	if idx == -1 {
		return ""
	}
	tail := norm[idx+len(match):]
	m := weekdayTailRegex.FindStringSubmatch(tail)
	if len(m) == 2 {
		return m[1]
	}
	return ""
}
