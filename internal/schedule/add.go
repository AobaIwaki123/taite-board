package schedule

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
)

var ErrAmbiguousSession = errors.New("ambiguous sessions; specify target session")

type TicketPrice struct {
	Tier   string `json:"tier"`
	Price  string `json:"price"`
	Amount int    `json:"amount,omitempty"`
}

type AddSessionOptions struct {
	TargetSessionID         string
	Overwrite               bool
	PreserveExisting        bool
	LowPrioritySource       bool
	RequireMatchForFallback bool
	IncomingTimeTreeEventID string
	ActiveTimeTreeEventIDs  map[string]bool
	Date                    string
	Title                   string
	SessionName             string
	VenueName               string
	VenueCanonicalID        string
	LiveStartTime           string
	LiveEndTime             string
	BenefitType             string
	BenefitStartTime        string
	BenefitEndTime          string
	Booth                   string
	TicketPlatform          string
	TicketURL               string
	TicketPrices            []TicketPrice
	ImageURL                string
	ImageURLs               []string
	SourceTweetURL          string
	SpecialNotes            string
	AdmissionBonus          string
	PhotoRule               string
	PhotoSong               string
	PhotoSongNumber         int
	PhotoDevice             string
	PhotoAvailable          *bool
	FilePath                string
	SyncTargets             []string
}

// AddSession appends a new session with an auto-derived ID (YYYYMMDD-N),
// sorts all sessions chronologically, and syncs copies.
func AddSession(opts AddSessionOptions) (string, error) {
	if opts.FilePath == "" {
		opts.FilePath = "data/generated/schedule.json"
	}

	raw, err := os.ReadFile(opts.FilePath)
	if err != nil {
		return "", fmt.Errorf("reading schedule file: %w", err)
	}

	sortedRaw, newID, err := ApplyAddSession(raw, opts)
	if err != nil {
		return "", err
	}

	if err := os.WriteFile(opts.FilePath, sortedRaw, 0644); err != nil {
		return "", fmt.Errorf("writing schedule file: %w", err)
	}

	if len(opts.SyncTargets) > 0 {
		if _, err := Sync(opts.FilePath, opts.SyncTargets...); err != nil {
			return "", fmt.Errorf("syncing after add: %w", err)
		}
	}

	return newID, nil
}

// ApplyAddSession appends a new session to schedule JSON bytes, sorts chronologically,
// updates generated_at, and returns the updated JSON bytes and derived session ID.
func ApplyAddSession(raw []byte, opts AddSessionOptions) ([]byte, string, error) {
	if opts.Date == "" {
		return nil, "", fmt.Errorf("date is required")
	}
	if opts.PhotoSongNumber < 0 {
		return nil, "", fmt.Errorf("photo_song_number must be an integer >= 1")
	}
	if opts.LiveStartTime == "" {
		opts.LiveStartTime = "--:--"
	}

	parsedDate, err := time.Parse("2006-01-02", opts.Date)
	if err != nil {
		return nil, "", fmt.Errorf("invalid date format '%s' (expected YYYY-MM-DD): %w", opts.Date, err)
	}

	days := []string{"日", "月", "火", "水", "木", "金", "土"}
	dayOfWeek := days[parsedDate.Weekday()]

	var doc rootDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, "", fmt.Errorf("unmarshaling schedule json: %w", err)
	}
	if doc.SchemaVersion < 1 {
		doc.SchemaVersion = 1
	}
	if doc.Timezone == "" {
		doc.Timezone = "Asia/Tokyo"
	}

	// Calculate next unique session index for this date
	datePrefix := parsedDate.Format("20060102")
	existingIDs := make(map[string]bool)
	count := 0
	for _, sRaw := range doc.Sessions {
		var s struct {
			ID   string `json:"id"`
			Date string `json:"date"`
		}
		_ = json.Unmarshal(sRaw, &s)
		if s.ID != "" {
			existingIDs[s.ID] = true
		}
		if s.Date == opts.Date {
			count++
		}
	}
	idx := count + 1
	newID := fmt.Sprintf("%s-%d", datePrefix, idx)
	for existingIDs[newID] {
		idx++
		newID = fmt.Sprintf("%s-%d", datePrefix, idx)
	}

	// Build Venue object
	venueID := strings.TrimSpace(opts.VenueCanonicalID)
	if venueID == "" && opts.VenueName != "" {
		venueID = fmt.Sprintf("venue:%s", strings.ToLower(strings.ReplaceAll(opts.VenueName, " ", "-")))
	}
	venue := map[string]interface{}{
		"canonical_id": venueID,
		"name":         opts.VenueName,
		"map_query":    opts.VenueName,
		"map_url":      fmt.Sprintf("https://maps.google.com/?q=%s", opts.VenueName),
	}

	// Build Ticket platform & URL
	ticketPlatform := strings.TrimSpace(opts.TicketPlatform)
	if ticketPlatform == "" && opts.TicketURL != "" {
		ticketPlatform = detectTicketPlatform(opts.TicketURL)
	}
	var ticketURL interface{}
	if opts.TicketURL != "" {
		ticketURL = opts.TicketURL
	}
	ticket := map[string]interface{}{
		"platform": ticketPlatform,
		"url":      ticketURL,
		"prices":   buildTicketPricesSlice(opts.TicketPrices),
	}

	// Build Source Refs & official X Tweet URL (validate requires source_tweet_url to be an X status URL when non-empty)
	var sourceRefs []map[string]interface{}
	officialTweetURL := ""
	if ref, isX := buildSourceRefFromURL(opts.SourceTweetURL); ref != nil {
		sourceRefs = append(sourceRefs, ref)
		if isX {
			officialTweetURL = strings.TrimSpace(opts.SourceTweetURL)
			ref["information_score"] = sourceScore(sessionFromAddOptions(opts))
		}
	}

	// Dedupe / Upsert: if an existing session on the same date matches by normalized title or canonical venue (especially placeholder --:-- sessions), merge into it instead of duplicating.
	matchTitle := opts.Title
	if opts.RequireMatchForFallback && (strings.HasPrefix(matchTitle, "ライブ") || strings.HasPrefix(matchTitle, "公演予定")) {
		matchTitle = ""
	}
	candidate := map[string]interface{}{
		"date":         opts.Date,
		"title":        matchTitle,
		"session_name": opts.SessionName,
		"venue":        map[string]interface{}{"canonical_id": opts.VenueCanonicalID, "name": opts.VenueName},
		"live":         map[string]interface{}{"start_time": opts.LiveStartTime, "end_time": opts.LiveEndTime},
		"benefit":      map[string]interface{}{"start_time": opts.BenefitStartTime, "end_time": opts.BenefitEndTime},
		"ticket":       map[string]interface{}{"url": opts.TicketURL},
	}
	type sessionMatch struct {
		index int
		data  map[string]interface{}
	}
	var sameDate, matches []sessionMatch
	for i, sRaw := range doc.Sessions {
		var sMap map[string]interface{}
		if err := json.Unmarshal(sRaw, &sMap); err != nil {
			continue
		}
		if opts.Overwrite && opts.TargetSessionID != "" {
			if stringField(sMap, "id") == opts.TargetSessionID {
				matches = append(matches, sessionMatch{i, sMap})
			}
			continue
		}
		if sDate, _ := sMap["date"].(string); sDate != opts.Date {
			continue
		}
		if !opts.Overwrite && opts.TargetSessionID == "" && opts.IncomingTimeTreeEventID != "" {
			if boundTT := sessionBoundTimeTreeID(sMap); boundTT != "" && boundTT != opts.IncomingTimeTreeEventID && opts.ActiveTimeTreeEventIDs[boundTT] {
				// Distinct active TimeTree events on the same date stay separate sessions.
				continue
			}
		}

		sameDate = append(sameDate, sessionMatch{i, sMap})
		if opts.TargetSessionID != "" {
			if stringField(sMap, "id") == opts.TargetSessionID {
				matches = append(matches, sessionMatch{i, sMap})
			}
		} else if opts.Overwrite {
			continue
		} else if shouldMergeSessions(sMap, candidate) {
			if opts.RequireMatchForFallback {
				titleMatches := matchTitle != "" && keysOverlap(normalizeMatchKey(stringField(sMap, "title")), normalizeMatchKey(matchTitle))
				existingTime, existingOK := parseHHMM(nestedStringField(sMap, "live", "start_time"))
				incomingTime, incomingOK := parseHHMM(opts.LiveStartTime)
				if !titleMatches && !(existingOK && incomingOK && existingTime == incomingTime) {
					continue
				}
			}
			matches = append(matches, sessionMatch{i, sMap})
		}
	}
	if opts.Overwrite {
		if opts.TargetSessionID != "" {
			if len(matches) == 0 {
				return nil, "", fmt.Errorf("target session not found")
			}
		} else {
			if len(sameDate) > 1 {
				return nil, "", fmt.Errorf("%w on %s", ErrAmbiguousSession, opts.Date)
			}
			if len(sameDate) == 0 {
				return nil, "", fmt.Errorf("no existing session on %s to overwrite", opts.Date)
			}
			matches = sameDate
		}
	} else {
		if opts.TargetSessionID != "" && len(matches) == 0 {
			return nil, "", fmt.Errorf("target session not found on date")
		}
		if len(matches) == 0 && len(sameDate) == 1 && sessionsCompatible(sameDate[0].data, candidate) {
			if opts.RequireMatchForFallback {
				return nil, "", fmt.Errorf("%w on %s", ErrAmbiguousSession, opts.Date)
			}
			matches = sameDate
		}
		if len(matches) > 1 {
			return nil, "", fmt.Errorf("%w on %s", ErrAmbiguousSession, opts.Date)
		}
		if len(matches) == 0 && len(sameDate) > 1 {
			compatible := 0
			for _, s := range sameDate {
				if sessionsCompatible(s.data, candidate) {
					compatible++
				}
			}
			if compatible > 0 {
				return nil, "", fmt.Errorf("%w on %s", ErrAmbiguousSession, opts.Date)
			}
		}
	}
	if len(matches) == 1 {
		i, sMap := matches[0].index, matches[0].data
		existingID := stringField(sMap, "id")
		if opts.Overwrite {
			if opts.Title == "" || opts.VenueName == "" {
				return nil, "", fmt.Errorf("title and venue name are required to overwrite a session")
			}
			sMap = buildSessionMap(existingID, dayOfWeek, opts, venue, ticket, officialTweetURL, sourceRefs)
		} else {
			mergeSessionFields(sMap, opts, venue, ticketPlatform, officialTweetURL, sourceRefs)
		}
		mergedBytes, mErr := json.Marshal(sMap)
		if mErr != nil {
			return nil, "", fmt.Errorf("marshaling merged session %s: %w", existingID, mErr)
		}
		doc.Sessions[i] = json.RawMessage(mergedBytes)
		updatedRaw, mErr := json.Marshal(doc)
		if mErr != nil {
			return nil, "", fmt.Errorf("marshaling merged doc: %w", mErr)
		}
		sortedRaw, _, mErr := ApplySortSchedule(updatedRaw)
		if mErr != nil {
			return nil, "", fmt.Errorf("sorting after merge: %w", mErr)
		}
		return sortedRaw, existingID, nil
	}
	if opts.Title == "" || opts.VenueName == "" {
		return nil, "", fmt.Errorf("title and venue name are required for a new session")
	}

	newSession := buildSessionMap(newID, dayOfWeek, opts, venue, ticket, officialTweetURL, sourceRefs)

	sessBytes, err := json.Marshal(newSession)
	if err != nil {
		return nil, "", fmt.Errorf("marshaling new session: %w", err)
	}

	doc.Sessions = append(doc.Sessions, json.RawMessage(sessBytes))

	updatedRaw, err := json.Marshal(doc)
	if err != nil {
		return nil, "", fmt.Errorf("marshaling updated doc: %w", err)
	}

	sortedRaw, _, err := ApplySortSchedule(updatedRaw)
	if err != nil {
		return nil, "", fmt.Errorf("sorting after add: %w", err)
	}

	return sortedRaw, newID, nil
}

func buildSessionMap(id, dayOfWeek string, opts AddSessionOptions, venue, ticket map[string]interface{}, officialTweetURL string, sourceRefs []map[string]interface{}) map[string]interface{} {
	live := map[string]interface{}{
		"start_time": opts.LiveStartTime,
		"end_time":   opts.LiveEndTime,
		"stage":      nil,
	}
	benType := opts.BenefitType
	if benType == "" {
		benType = "並行"
	}
	benStart := opts.BenefitStartTime
	if benStart == "" {
		benStart = "--:--"
	}
	benefit := map[string]interface{}{
		"type":       benType,
		"start_time": benStart,
		"end_time":   opts.BenefitEndTime,
		"booth":      opts.Booth,
	}
	optionImgs := collectOptionImageURLs(opts)
	primaryImageURL := ""
	images := []interface{}{}
	for i, imgURL := range optionImgs {
		if i == 0 {
			primaryImageURL = imgURL
		}
		images = append(images, map[string]interface{}{
			"type":  "flyer",
			"label": "告知画像",
			"url":   imgURL,
		})
	}
	var photoObj interface{}
	if opts.PhotoSong != "" || opts.PhotoSongNumber > 0 || opts.PhotoRule != "" || opts.PhotoAvailable != nil {
		photoObj = buildPhotoMapFromAdd(opts)
	}
	return map[string]interface{}{
		"id":               id,
		"title":            opts.Title,
		"date":             opts.Date,
		"day_of_week":      dayOfWeek,
		"session_name":     opts.SessionName,
		"venue":            venue,
		"live":             live,
		"benefit":          benefit,
		"photo":            photoObj,
		"special_notes":    opts.SpecialNotes,
		"admission_bonus":  opts.AdmissionBonus,
		"ticket":           ticket,
		"image_url":        primaryImageURL,
		"source_tweet_url": officialTweetURL,
		"images":           images,
		"source_refs":      sourceRefs,
	}
}

func detectTicketPlatform(rawURL string) string {
	u := strings.ToLower(rawURL)
	switch {
	case strings.Contains(u, "ticketdive") || strings.Contains(u, "t-dv.com"):
		return "TicketDive"
	case strings.Contains(u, "livepocket"):
		return "LivePocket"
	case strings.Contains(u, "tiget.net"):
		return "TIGET"
	case strings.Contains(u, "eplus.jp"):
		return "イープラス"
	case strings.Contains(u, "ticketvillage"):
		return "TicketVillage"
	case strings.Contains(u, "pia.jp"):
		return "チケットぴあ"
	case strings.Contains(u, "l-tike.com"):
		return "ローチケ"
	case strings.Contains(u, "buzz-ticket.com"):
		return "BuzzTicket"
	default:
		return ""
	}
}

func normalizeMatchKey(s string) string {
	var sb strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || (r >= 0x3040 && r <= 0x9fff) || (r >= 0xac00 && r <= 0xd7af) {
			sb.WriteRune(r)
		}
	}
	return sb.String()
}

func keysOverlap(a, b string) bool {
	if len(a) < 3 || len(b) < 3 {
		return false
	}
	return a == b || strings.Contains(a, b) || strings.Contains(b, a)
}

func mergeSessionFields(sMap map[string]interface{}, opts AddSessionOptions, newVenue map[string]interface{}, ticketPlatform, officialTweetURL string, newRefs []map[string]interface{}) {
	// Track whether the existing record came solely from TicketDive or TimeTree/lower
	// before adding new refs so higher-priority sources (X, TimeTree, manual) take precedence.
	existingOnlyTicketDive := isTicketDiveOnlySession(sMap)
	existingOnlyTimeTreeOrLower := isTimeTreeOrLowerOnlySession(sMap)
	upgradeFromLowPriority := !opts.LowPrioritySource && existingOnlyTicketDive
	preserveFields := opts.PreserveExisting && !upgradeFromLowPriority

	incomingRef, incomingIsX := buildSourceRefFromURL(opts.SourceTweetURL)
	incomingRefType, _ := incomingRef["type"].(string)
	incomingIsTimeTree := incomingRefType == "timetree_event"
	curTitle := stringField(sMap, "title")
	stripTimeTreeAreaSuffix := hasTimeTreeSource(sMap) && !opts.LowPrioritySource && !incomingIsTimeTree && (incomingIsX || !opts.PreserveExisting) && opts.Title != "" && (strings.HasPrefix(curTitle, opts.Title+"@") || strings.HasPrefix(curTitle, opts.Title+"＠"))
	overrideTimeTreeTitle := (existingOnlyTimeTreeOrLower && !opts.LowPrioritySource && !incomingIsTimeTree && (incomingIsX || !opts.PreserveExisting)) || stripTimeTreeAreaSuffix

	// Compare each source's own information before combining session fields.
	incoming := sessionFromAddOptions(opts)
	selectSource(sMap, incoming, newRefs)
	if (isPlaceholderTitle(curTitle) || upgradeFromLowPriority || overrideTimeTreeTitle) && opts.Title != "" && !isPlaceholderTitle(opts.Title) {
		sMap["title"] = opts.Title
	}
	if stringField(sMap, "session_name") == "" && opts.SessionName != "" {
		sMap["session_name"] = opts.SessionName
	}
	// Venue: prefer resolved canonical venue or replace placeholder/lower-priority venue
	if vMap, ok := sMap["venue"].(map[string]interface{}); ok {
		exName, _ := vMap["name"].(string)
		if exName == "" || exName == "未定" || exName == "告知待ち" || upgradeFromLowPriority || (!preserveFields && strings.HasPrefix(opts.VenueCanonicalID, "venue:")) {
			if opts.VenueName != "" && opts.VenueName != "未定" {
				sMap["venue"] = newVenue
			}
		}
	} else {
		sMap["venue"] = newVenue
	}

	// Live times: update when existing is placeholder, lower-priority, or overwrite-style input brings concrete time
	liveMap, _ := sMap["live"].(map[string]interface{})
	if liveMap == nil {
		liveMap = map[string]interface{}{"stage": nil}
	}
	if opts.LiveStartTime != "" && opts.LiveStartTime != "--:--" && (!preserveFields || stringField(liveMap, "start_time") == "" || stringField(liveMap, "start_time") == "--:--") {
		liveMap["start_time"] = opts.LiveStartTime
		if opts.LiveEndTime != "" && (!preserveFields || stringField(liveMap, "end_time") == "" || stringField(liveMap, "end_time") == "--:--") {
			liveMap["end_time"] = opts.LiveEndTime
		}
	} else if preserveFields && opts.LiveEndTime != "" && opts.LiveEndTime != "--:--" && (stringField(liveMap, "end_time") == "" || stringField(liveMap, "end_time") == "--:--") && stringField(liveMap, "start_time") == opts.LiveStartTime {
		liveMap["end_time"] = opts.LiveEndTime
	}
	sMap["live"] = liveMap

	// Benefit: update times and non-placeholder booth
	benMap, _ := sMap["benefit"].(map[string]interface{})
	if benMap == nil {
		benMap = map[string]interface{}{}
	}
	benStartWasPlaceholder := stringField(benMap, "start_time") == "" || stringField(benMap, "start_time") == "--:--"
	if opts.BenefitStartTime != "" && opts.BenefitStartTime != "--:--" && (!preserveFields || benStartWasPlaceholder) {
		benMap["start_time"] = opts.BenefitStartTime
		if opts.BenefitEndTime != "" && (!preserveFields || stringField(benMap, "end_time") == "" || stringField(benMap, "end_time") == "--:--") {
			benMap["end_time"] = opts.BenefitEndTime
		}
	} else if preserveFields && opts.BenefitEndTime != "" && opts.BenefitEndTime != "--:--" && (stringField(benMap, "end_time") == "" || stringField(benMap, "end_time") == "--:--") && stringField(benMap, "start_time") == opts.BenefitStartTime {
		benMap["end_time"] = opts.BenefitEndTime
	}
	if opts.BenefitStartTime != "" && opts.BenefitStartTime != "--:--" && stringField(benMap, "start_time") == opts.BenefitStartTime {
		if exType, _ := benMap["type"].(string); exType == "" || exType == "未定" || upgradeFromLowPriority || (benStartWasPlaceholder && opts.BenefitType != "") {
			if opts.BenefitType != "" {
				benMap["type"] = opts.BenefitType
			} else if exType == "" || exType == "未定" {
				benMap["type"] = "並行"
			}
		}
	}
	if opts.Booth != "" {
		exBooth, _ := benMap["booth"].(string)
		if exBooth == "" || exBooth == "告知待ち" || exBooth == "通常" || upgradeFromLowPriority {
			benMap["booth"] = opts.Booth
		}
	}
	sMap["benefit"] = benMap

	// Ticket: populate missing URL/platform and empty prices while preserving curated prices
	if opts.TicketURL != "" || len(opts.TicketPrices) > 0 {
		tMap, _ := sMap["ticket"].(map[string]interface{})
		if tMap == nil {
			tMap = map[string]interface{}{"prices": []interface{}{}}
		}
		changed := false
		if opts.TicketURL != "" {
			exURL, _ := tMap["url"].(string)
			if exURL == "" {
				tMap["url"] = opts.TicketURL
				if ticketPlatform != "" {
					tMap["platform"] = ticketPlatform
				}
				changed = true
			}
		}
		if len(opts.TicketPrices) > 0 {
			exPrices, _ := tMap["prices"].([]interface{})
			if len(exPrices) == 0 {
				tMap["prices"] = buildTicketPricesSlice(opts.TicketPrices)
				changed = true
			}
		}
		if changed {
			sMap["ticket"] = tMap
		}
	}

	// Admission bonus: fill if missing
	if opts.AdmissionBonus != "" {
		exBonus, _ := sMap["admission_bonus"].(string)
		if exBonus == "" {
			sMap["admission_bonus"] = opts.AdmissionBonus
		}
	}

	// Special notes: low-priority sources do not overwrite or clutter curated sessions
	// that already have higher-priority concrete title/live times or existing notes.
	if opts.SpecialNotes != "" {
		exNotes, _ := sMap["special_notes"].(string)
		_, hasConcreteLive := parseHHMM(nestedStringField(sMap, "live", "start_time"))
		hasCuratedOverview := !isPlaceholderTitle(stringField(sMap, "title")) && hasConcreteLive
		switch {
		case opts.LowPrioritySource && !existingOnlyTicketDive && (exNotes != "" || hasCuratedOverview):
			// Keep curated X / TimeTree sessions free of low-priority backfill noise.
		case upgradeFromLowPriority:
			if merged := MergeSpecialNotes(opts.SpecialNotes, exNotes); merged != "" {
				sMap["special_notes"] = merged
			}
		default:
			if merged := MergeSpecialNotes(exNotes, opts.SpecialNotes); merged != "" {
				sMap["special_notes"] = merged
			}
		}
	}

	// Photo regulation: set or enrich existing session photo
	if opts.PhotoSong != "" || opts.PhotoSongNumber > 0 || opts.PhotoRule != "" || opts.PhotoAvailable != nil {
		if sMap["photo"] == nil {
			sMap["photo"] = buildPhotoMapFromAdd(opts)
		} else if existingPhoto, ok := sMap["photo"].(map[string]interface{}); ok {
			for key, value := range buildPhotoMapFromAdd(opts) {
				if old, exists := existingPhoto[key]; !exists || old == nil || old == "" {
					existingPhoto[key] = value
				}
			}
			if opts.PhotoSongNumber > 0 {
				if _, hasNum := existingPhoto["song_number"]; !hasNum {
					existingPhoto["song_number"] = opts.PhotoSongNumber
				}
			}
			if opts.PhotoSong != "" {
				if _, hasSongs := existingPhoto["allowed_songs"]; !hasSongs {
					existingPhoto["allowed_songs"] = []string{strings.TrimSpace(opts.PhotoSong)}
				}
			}
		}
	}

	// Image: low-priority sources do not append thumbnails on top of curated images unless missing.
	if optionImgs := collectOptionImageURLs(opts); len(optionImgs) > 0 {
		exImg, _ := sMap["image_url"].(string)
		imgs, _ := sMap["images"].([]interface{})
		if opts.LowPrioritySource && !existingOnlyTicketDive && (exImg != "" || len(imgs) > 0) {
			// Skip appending lower-priority TicketDive thumbnails over existing curated flyers.
		} else {
			if exImg == "" {
				sMap["image_url"] = optionImgs[0]
			}
			for _, imgURL := range optionImgs {
				imgs = append(imgs, map[string]interface{}{
					"type": "flyer", "label": "告知画像", "url": imgURL,
				})
			}
			sMap["images"] = imgs
			dedupeImages(sMap)
		}
	}

	// Source refs merge
	if len(newRefs) > 0 {
		refsRaw, _ := sMap["source_refs"].([]interface{})
		for _, nr := range newRefs {
			nID, _ := nr["source_id"].(string)
			nURL, _ := nr["url"].(string)
			exists := false
			for _, er := range refsRaw {
				em, _ := er.(map[string]interface{})
				if em == nil {
					continue
				}
				eID, _ := em["source_id"].(string)
				eURL, _ := em["url"].(string)
				if (nID != "" && eID == nID) || (nURL != "" && eURL == nURL) {
					exists = true
					break
				}
			}
			if !exists {
				refsRaw = append(refsRaw, nr)
			}
		}
		sMap["source_refs"] = refsRaw
	}
}

func buildPhotoObject(availablePtr *bool, rule, rawText, song, device string, songNumber int) map[string]interface{} {
	available := true
	if availablePtr != nil {
		available = *availablePtr
	}
	ruleTrim := strings.TrimSpace(rule)
	songTrim := strings.TrimSpace(song)
	rawTrim := strings.TrimSpace(rawText)
	if ruleTrim == "" {
		switch {
		case songNumber > 0 && songTrim != "":
			ruleTrim = fmt.Sprintf("%d曲目『%s』撮影可能", songNumber, songTrim)
		case songNumber > 0:
			ruleTrim = fmt.Sprintf("%d曲目撮影可能", songNumber)
		case songTrim != "":
			ruleTrim = fmt.Sprintf("撮可: %s", songTrim)
		}
	}
	if rawTrim == "" {
		rawTrim = ruleTrim
	}
	photoMap := map[string]interface{}{
		"available": available,
		"rule":      ruleTrim,
		"raw_text":  rawTrim,
	}
	if songNumber > 0 {
		photoMap["song_number"] = songNumber
	}
	if songTrim != "" {
		photoMap["allowed_songs"] = []string{songTrim}
	}
	if dev := strings.TrimSpace(device); dev != "" {
		photoMap["device"] = dev
	}
	return photoMap
}

func collectOptionImageURLs(opts AddSessionOptions) []string {
	seen := make(map[string]bool)
	var out []string
	add := func(raw string) {
		u := strings.TrimSpace(raw)
		if u == "" {
			return
		}
		key, _ := imageKey(u)
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, u)
	}
	add(opts.ImageURL)
	for _, u := range opts.ImageURLs {
		add(u)
	}
	return out
}

func buildPhotoMapFromAdd(opts AddSessionOptions) map[string]interface{} {
	return buildPhotoObject(opts.PhotoAvailable, opts.PhotoRule, "", opts.PhotoSong, opts.PhotoDevice, opts.PhotoSongNumber)
}

func buildTicketPricesSlice(prices []TicketPrice) []interface{} {
	if len(prices) == 0 {
		return []interface{}{}
	}
	out := make([]interface{}, 0, len(prices))
	for _, p := range prices {
		tier := strings.TrimSpace(p.Tier)
		price := strings.TrimSpace(p.Price)
		if tier == "" && price == "" {
			continue
		}
		entry := map[string]interface{}{
			"tier":  tier,
			"price": price,
		}
		if p.Amount > 0 || (p.Amount == 0 && isZeroYenPriceLabel(price)) {
			entry["amount"] = p.Amount
		}
		out = append(out, entry)
	}
	return out
}

func isZeroYenPriceLabel(price string) bool {
	return strings.Contains(price, "無料") || price == "¥0" || price == "￥0" || price == "0円"
}

func sessionBoundTimeTreeID(sMap map[string]interface{}) string {
	if refs, ok := sMap["source_refs"].([]interface{}); ok {
		for _, r := range refs {
			rm, ok := r.(map[string]interface{})
			if !ok {
				continue
			}
			if t, _ := rm["type"].(string); t == "timetree_event" {
				if id := strings.TrimSpace(stringField(rm, "source_id")); id != "" {
					return id
				}
			}
		}
	}
	return strings.TrimSpace(stringField(sMap, "source_timetree_id"))
}
