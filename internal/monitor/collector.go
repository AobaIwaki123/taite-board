package monitor

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/AobaIwaki123/taite-board/internal/candidate"
	"github.com/AobaIwaki123/taite-board/internal/gcs"
	"github.com/AobaIwaki123/taite-board/internal/telemetry"
)

// LogEntry represents an anonymous Nginx access log entry.
type LogEntry struct {
	Timestamp string `json:"ts"`
	Domain    string `json:"domain,omitempty"`
	Route     string `json:"route"`
	Status    int    `json:"status"`
}

// RequestRecord stores a single recent request record.
type RequestRecord struct {
	Time   string `json:"time"`
	Domain string `json:"domain,omitempty"`
	Route  string `json:"route"`
	Status int    `json:"status"`
}

// HourlyCount stores count of requests for a specific hour.
type HourlyCount struct {
	Hour          string `json:"hour"`  // "15:00"
	TotalRequests int64  `json:"total_requests"`
	PageViews     int64  `json:"page_views"`
	Count         int64  `json:"count"` // backward compatible alias
}

// ActivityEntry records a schedule promotion/update or failure and its notification status.
type ActivityEntry struct {
	ID                 string `json:"id"`
	Timestamp          string `json:"timestamp"`
	Action             string `json:"action"` // "promote" | "patch" | "intake_error" | "promote_error" | "patch_error"
	Group              string `json:"group"`
	GroupName          string `json:"group_name,omitempty"`
	SessionID          string `json:"session_id"`
	Date               string `json:"date"`
	Title              string `json:"title"`
	Venue              string `json:"venue,omitempty"`
	Summary            string `json:"summary"`
	Error              string `json:"error,omitempty"`
	SourceURL          string `json:"source_url,omitempty"`
	Domain             string `json:"domain"`
	NotificationStatus string `json:"notification_status"` // "sent" | "skipped_unconfigured" | "failed" | "pending"
	NotificationDetail string `json:"notification_detail,omitempty"`
}

// StatsSnapshot contains full aggregated metrics for API and Dashboard.
type StatsSnapshot struct {
	Version              string                   `json:"version"`
	UptimeSeconds        int64                    `json:"uptime_seconds"`
	TotalRequests        int64                    `json:"total_requests"`
	TodayRequests        int64                    `json:"today_requests"`
	TotalPageViews       int64                    `json:"total_page_views"`
	TodayPageViews       int64                    `json:"today_page_views"`
	LastHourCount        int64                    `json:"last_hour_count"`
	ErrorRate            float64                  `json:"error_rate"`
	ByRoute              map[string]int64         `json:"by_route"`
	ByDomain             map[string]int64         `json:"by_domain"`
	ByStatus             map[string]int64         `json:"by_status"`
	Hourly               []HourlyCount            `json:"hourly"`
	RecentRequests       []RequestRecord          `json:"recent_requests"`
	RecentIntakes        []candidate.IntakeResult `json:"recent_intakes"`
	RecentActivities     []ActivityEntry          `json:"recent_activities"`
	Pipeline             telemetry.PipelineStats  `json:"pipeline"`
	CloudStorageEnabled  bool                     `json:"cloud_storage_enabled"`
	DataBucket           string                   `json:"data_bucket,omitempty"`
	DiscordNotifyEnabled bool                     `json:"discord_notify_enabled"`
}

type requestMetricKey struct {
	Domain string
	Route  string
	Status string
}

// Collector collects, aggregates, and stores access statistics in memory.
type Collector struct {
	mu            sync.RWMutex
	version       string
	startTime     time.Time
	totalRequests int64

	byMetric      map[requestMetricKey]int64
	byDomain      map[string]int64
	byRoute       map[string]int64 // "document" -> count
	byStatusGroup map[string]int64 // "2xx", "3xx", "4xx", "5xx" -> count
	hourly        map[string]int64 // "2006-01-02 15:00" -> total count
	hourlyRoute   map[string]int64 // "route:2006-01-02 15:00" -> route count
	recent        []RequestRecord  // ring buffer (max 50)
	maxRecent     int
	recentIntakes []candidate.IntakeResult // ring buffer (max 20)
	maxIntakes    int
	intakesPath   string

	recentActivities     []ActivityEntry // ring buffer (max 30)
	maxActivities        int
	activitiesPath       string
	discordNotifyEnabled bool

	dataDir             string
	stateFilePath       string
	pipelineStats       telemetry.PipelineStats
	lastPipelineScan    time.Time
	pipelineScanPeriod  time.Duration
	stateStore          gcs.ObjectStore
	dataBucket          string
	stateBucket         string
	cloudStorageEnabled bool
}

// NewCollector creates a new Collector instance.
func NewCollector(version string) *Collector {
	return &Collector{
		version:            version,
		startTime:          time.Now(),
		byMetric:           make(map[requestMetricKey]int64),
		byDomain:           make(map[string]int64),
		byRoute:            make(map[string]int64),
		byStatusGroup:      make(map[string]int64),
		hourly:             make(map[string]int64),
		hourlyRoute:        make(map[string]int64),
		recent:             make([]RequestRecord, 0, 50),
		maxRecent:          50,
		recentIntakes:      make([]candidate.IntakeResult, 0, 20),
		maxIntakes:         20,
		recentActivities:   make([]ActivityEntry, 0, 30),
		maxActivities:      30,
		pipelineScanPeriod: 10 * time.Second,
	}
}

// SetDiscordNotifyEnabled records whether Discord webhook notifications are configured.
func (c *Collector) SetDiscordNotifyEnabled(enabled bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.discordNotifyEnabled = enabled
}

// SetDataDir sets the repository data directory for reading pipeline telemetry.
func (c *Collector) SetDataDir(path string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.dataDir = path
	c.doRefreshPipelineStatsLocked()
}

// SetStateFilePath sets the persistence path for pipeline state retention across restarts.
func (c *Collector) SetStateFilePath(path string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.stateFilePath = path
	c.doRefreshPipelineStatsLocked()
}

// SetPipelineStats explicitly injects pipeline telemetry (useful for testing or direct event push).
func (c *Collector) SetPipelineStats(stats telemetry.PipelineStats) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.pipelineStats = stats
	c.lastPipelineScan = time.Now()
}

func (c *Collector) refreshPipelineStatsLocked() {
	if c.dataDir == "" && c.stateFilePath == "" {
		return
	}
	if time.Since(c.lastPipelineScan) < c.pipelineScanPeriod {
		return
	}
	c.doRefreshPipelineStatsLocked()
}

func (c *Collector) doRefreshPipelineStatsLocked() {
	if c.cloudStorageEnabled {
		c.lastPipelineScan = time.Now()
		return
	}
	stats, err := telemetry.CollectAndPersist(c.dataDir, c.stateFilePath)
	if err == nil {
		c.pipelineStats = stats
	}
	c.lastPipelineScan = time.Now()
}

// SetIntakesPath sets the persistence path for intake items and loads existing records if present.
func (c *Collector) SetIntakesPath(path string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.intakesPath = path
	if path == "" {
		return
	}
	data, err := os.ReadFile(path)
	if err == nil {
		var loaded []candidate.IntakeResult
		if err := json.Unmarshal(data, &loaded); err == nil && len(loaded) > 0 {
			c.recentIntakes = loaded
			if len(c.recentIntakes) > c.maxIntakes {
				c.recentIntakes = c.recentIntakes[:c.maxIntakes]
			}
		}
	}
}

// SetCloudStorage configures GCS backing for schedule metadata and state persistence.
func (c *Collector) SetCloudStorage(store gcs.ObjectStore, dataBucket, stateBucket string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.stateStore = store
	c.dataBucket = dataBucket
	c.stateBucket = stateBucket
	c.cloudStorageEnabled = store != nil && dataBucket != ""

	if store == nil || stateBucket == "" {
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if data, err := store.GetObject(ctx, stateBucket, "intakes.json"); err == nil {
		var loaded []candidate.IntakeResult
		if err := json.Unmarshal(data, &loaded); err == nil && len(loaded) > 0 {
			if len(loaded) > c.maxIntakes {
				loaded = loaded[:c.maxIntakes]
			}
			c.recentIntakes = loaded
			if c.intakesPath != "" {
				_ = os.WriteFile(c.intakesPath, data, 0644)
			}
		}
	}

	if data, err := store.GetObject(ctx, stateBucket, "activities.json"); err == nil {
		var loaded []ActivityEntry
		if err := json.Unmarshal(data, &loaded); err == nil && len(loaded) > 0 {
			if len(loaded) > c.maxActivities {
				loaded = loaded[:c.maxActivities]
			}
			c.recentActivities = loaded
			if c.activitiesPath != "" {
				_ = os.WriteFile(c.activitiesPath, data, 0644)
			}
		}
	}

	if data, err := store.GetObject(ctx, stateBucket, "pipeline_state.json"); err == nil {
		var saved telemetry.PipelineStats
		if err := json.Unmarshal(data, &saved); err == nil {
			if saved.AIDispatched > c.pipelineStats.AIDispatched {
				c.pipelineStats.AIDispatched = saved.AIDispatched
			}
			if saved.PromotedSessions > c.pipelineStats.PromotedSessions {
				c.pipelineStats.PromotedSessions = saved.PromotedSessions
			}
			if saved.DetectedPosts > c.pipelineStats.DetectedPosts {
				c.pipelineStats.DetectedPosts = saved.DetectedPosts
			}
			if c.stateFilePath != "" {
				_ = telemetry.SavePipelineState(c.stateFilePath, c.pipelineStats)
			}
		}
	}
}

func (c *Collector) persistIntakesLocked() {
	data, err := json.MarshalIndent(c.recentIntakes, "", "  ")
	if err != nil {
		return
	}
	if c.intakesPath != "" {
		_ = os.WriteFile(c.intakesPath, data, 0644)
	}
	if c.stateStore != nil && c.stateBucket != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = c.stateStore.PutObject(ctx, c.stateBucket, "intakes.json", "application/json; charset=utf-8", "no-cache, max-age=0", data)
	}
}

func (c *Collector) persistPipelineStateLocked() {
	if c.stateFilePath != "" {
		_ = telemetry.SavePipelineState(c.stateFilePath, c.pipelineStats)
	}
	if c.stateStore != nil && c.stateBucket != "" {
		if data, err := json.MarshalIndent(c.pipelineStats, "", "  "); err == nil {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = c.stateStore.PutObject(ctx, c.stateBucket, "pipeline_state.json", "application/json; charset=utf-8", "no-cache, max-age=0", data)
		}
	}
}

func (c *Collector) persistActivitiesLocked() {
	data, err := json.MarshalIndent(c.recentActivities, "", "  ")
	if err != nil {
		return
	}
	if c.activitiesPath != "" {
		_ = os.WriteFile(c.activitiesPath, data, 0644)
	}
	if c.stateStore != nil && c.stateBucket != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = c.stateStore.PutObject(ctx, c.stateBucket, "activities.json", "application/json; charset=utf-8", "no-cache, max-age=0", data)
	}
}

// RecordActivity prepends a schedule activity entry and persists it to disk and GCS.
func (c *Collector) RecordActivity(entry ActivityEntry) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.recentActivities = append([]ActivityEntry{entry}, c.recentActivities...)
	if len(c.recentActivities) > c.maxActivities {
		c.recentActivities = c.recentActivities[:c.maxActivities]
	}
	c.persistActivitiesLocked()
}

// UpdateActivityNotificationStatus updates notification status/detail on a recorded activity entry.
func (c *Collector) UpdateActivityNotificationStatus(id, status, detail string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i := range c.recentActivities {
		if c.recentActivities[i].ID == id {
			c.recentActivities[i].NotificationStatus = status
			c.recentActivities[i].NotificationDetail = detail
			c.persistActivitiesLocked()
			return
		}
	}
}

// RecentActivities returns a copy of recent schedule activity entries.
func (c *Collector) RecentActivities() []ActivityEntry {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make([]ActivityEntry, len(c.recentActivities))
	copy(out, c.recentActivities)
	return out
}

// IncrementPromoted increments the promoted sessions counter and persists state.
func (c *Collector) IncrementPromoted() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.pipelineStats.PromotedSessions++
	c.persistPipelineStateLocked()
}

// AddIntake records an intake result to the recent intakes list and persists it to disk and GCS.
func (c *Collector) AddIntake(res candidate.IntakeResult) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.recentIntakes = append([]candidate.IntakeResult{res}, c.recentIntakes...)
	if len(c.recentIntakes) > c.maxIntakes {
		c.recentIntakes = c.recentIntakes[:c.maxIntakes]
	}
	c.persistIntakesLocked()
}

// UpdateIntakeAIResult updates an existing intake record with Cloud Run AI Vision results.
func (c *Collector) UpdateIntakeAIResult(sourceID string, cand candidate.EventCandidate, evidence []candidate.Evidence, modelID string) {
	c.mu.Lock()
	defer c.mu.Unlock()

	found := false
	for i := range c.recentIntakes {
		if c.recentIntakes[i].SourceID == sourceID {
			if cand.Title != "" {
				c.recentIntakes[i].Candidate.Title = cand.Title
			}
			if cand.LiveStartRaw != "" {
				c.recentIntakes[i].Candidate.LiveStartRaw = cand.LiveStartRaw
			}
			if cand.LiveEndRaw != "" {
				c.recentIntakes[i].Candidate.LiveEndRaw = cand.LiveEndRaw
			}
			if cand.BenefitStartRaw != "" {
				c.recentIntakes[i].Candidate.BenefitStartRaw = cand.BenefitStartRaw
			}
			if cand.BenefitEndRaw != "" {
				c.recentIntakes[i].Candidate.BenefitEndRaw = cand.BenefitEndRaw
			}
			if cand.BenefitBoothRaw != "" {
				c.recentIntakes[i].Candidate.BenefitBoothRaw = cand.BenefitBoothRaw
			}
			if cand.AdmissionBonus != "" {
				c.recentIntakes[i].Candidate.AdmissionBonus = cand.AdmissionBonus
			}
			if cand.TicketURL != "" {
				c.recentIntakes[i].Candidate.TicketURL = cand.TicketURL
			}
			if cand.PhotoSong != "" {
				c.recentIntakes[i].Candidate.PhotoSong = cand.PhotoSong
			}
			if cand.PhotoSongNumber > 0 {
				c.recentIntakes[i].Candidate.PhotoSongNumber = cand.PhotoSongNumber
			}
			if cand.PhotoDevice != "" {
				c.recentIntakes[i].Candidate.PhotoDevice = cand.PhotoDevice
			}
			if cand.Date != "" {
				c.recentIntakes[i].Candidate.Date = cand.Date
			}
			if cand.VenueRaw != "" {
				c.recentIntakes[i].Candidate.VenueRaw = cand.VenueRaw
			}
			if cand.SpecialNotes != "" && c.recentIntakes[i].Candidate.SpecialNotes == "" {
				c.recentIntakes[i].Candidate.SpecialNotes = cand.SpecialNotes
			}
			c.recentIntakes[i].Evidence = append(c.recentIntakes[i].Evidence, evidence...)
			c.recentIntakes[i].Status = candidate.StatusCompleted
			c.recentIntakes[i].NeedsAI = false
			found = true
			break
		}
	}

	// Increment pipeline AI dispatched counter
	c.pipelineStats.AIDispatched++
	c.persistPipelineStateLocked()

	if found {
		c.persistIntakesLocked()
	}
}

// RecentIntakes returns a copy of recent intake records.
func (c *Collector) RecentIntakes() []candidate.IntakeResult {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make([]candidate.IntakeResult, len(c.recentIntakes))
	copy(out, c.recentIntakes)
	return out
}

func normalizeMetricDomain(raw string) string {
	d := strings.ToLower(strings.TrimSpace(raw))
	if d == "" {
		return "unknown"
	}
	if len(d) > 32 {
		return "other"
	}
	for i := 0; i < len(d); i++ {
		ch := d[i]
		isLower := ch >= 'a' && ch <= 'z'
		isDigit := ch >= '0' && ch <= '9'
		if !isLower && !isDigit && ch != '-' && ch != '_' {
			return "other"
		}
	}
	return d
}

// ProcessLine parses a single JSON line and updates metrics.
func (c *Collector) ProcessLine(line string) error {
	line = strings.TrimSpace(line)
	if line == "" || !strings.HasPrefix(line, "{") {
		return nil
	}

	var entry LogEntry
	if err := json.Unmarshal([]byte(line), &entry); err != nil {
		return err
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	c.totalRequests++

	route := entry.Route
	if route == "" {
		route = "other"
	}
	domain := normalizeMetricDomain(entry.Domain)
	c.byRoute[route]++
	c.byDomain[domain]++

	statusGroup := "other"
	switch {
	case entry.Status >= 200 && entry.Status < 300:
		statusGroup = "2xx"
	case entry.Status >= 300 && entry.Status < 400:
		statusGroup = "3xx"
	case entry.Status >= 400 && entry.Status < 500:
		statusGroup = "4xx"
	case entry.Status >= 500 && entry.Status < 600:
		statusGroup = "5xx"
	}
	c.byStatusGroup[statusGroup]++

	mKey := requestMetricKey{
		Domain: domain,
		Route:  route,
		Status: fmt.Sprintf("%d", entry.Status),
	}
	c.byMetric[mKey]++

	// Parse timestamp for hourly bucket (Asia/Tokyo)
	jst := time.FixedZone("Asia/Tokyo", 9*60*60)
	t, err := time.Parse(time.RFC3339, entry.Timestamp)
	if err != nil {
		t = time.Now().In(jst)
	} else {
		t = t.In(jst)
	}

	hourKey := t.Format("2006-01-02 15:00")
	c.hourly[hourKey]++
	c.hourlyRoute[fmt.Sprintf("%s:%s", route, hourKey)]++

	// Append to recent ring buffer
	rec := RequestRecord{
		Time:   t.Format("15:04:05"),
		Domain: domain,
		Route:  route,
		Status: entry.Status,
	}
	if len(c.recent) >= c.maxRecent {
		c.recent = append(c.recent[1:], rec)
	} else {
		c.recent = append(c.recent, rec)
	}

	return nil
}

// Snapshot returns a copy of current aggregated statistics.
func (c *Collector) Snapshot() StatsSnapshot {
	c.mu.Lock()
	c.refreshPipelineStatsLocked()
	c.mu.Unlock()

	c.mu.RLock()
	defer c.mu.RUnlock()

	jst := time.FixedZone("Asia/Tokyo", 9*60*60)
	now := time.Now().In(jst)
	todayPrefix := now.Format("2006-01-02")
	lastHourKey := now.Format("2006-01-02 15:00")

	var todayCount int64
	var todayPV int64
	for k, count := range c.hourly {
		if strings.HasPrefix(k, todayPrefix) {
			todayCount += count
		}
	}
	for k, count := range c.hourlyRoute {
		if strings.HasPrefix(k, "document:"+todayPrefix) {
			todayPV += count
		}
	}

	// Calculate error rate (4xx + 5xx)
	var errCount int64
	errCount += c.byStatusGroup["4xx"]
	errCount += c.byStatusGroup["5xx"]
	var errorRate float64
	if c.totalRequests > 0 {
		errorRate = float64(errCount) / float64(c.totalRequests) * 100.0
	}

	// Build last 24 hours timeline
	hourlyList := make([]HourlyCount, 0, 24)
	for i := 23; i >= 0; i-- {
		targetHour := now.Add(-time.Duration(i) * time.Hour)
		hKey := targetHour.Format("2006-01-02 15:00")
		dispKey := targetHour.Format("15:00")
		tCount := c.hourly[hKey]
		pvCount := c.hourlyRoute["document:"+hKey]
		hourlyList = append(hourlyList, HourlyCount{
			Hour:          dispKey,
			TotalRequests: tCount,
			PageViews:     pvCount,
			Count:         tCount,
		})
	}

	// Clone byRoute map
	routes := make(map[string]int64, len(c.byRoute))
	for k, v := range c.byRoute {
		routes[k] = v
	}

	// Clone byDomain map
	domains := make(map[string]int64, len(c.byDomain))
	for k, v := range c.byDomain {
		domains[k] = v
	}

	// Clone byStatusGroup map
	statuses := make(map[string]int64, len(c.byStatusGroup))
	for k, v := range c.byStatusGroup {
		statuses[k] = v
	}

	// Clone recent (reverse order for latest first)
	recentReversed := make([]RequestRecord, len(c.recent))
	for i, r := range c.recent {
		recentReversed[len(c.recent)-1-i] = r
	}

	// Clone recent intakes
	intakesCopy := make([]candidate.IntakeResult, len(c.recentIntakes))
	copy(intakesCopy, c.recentIntakes)

	// Clone recent activities
	activitiesCopy := make([]ActivityEntry, len(c.recentActivities))
	copy(activitiesCopy, c.recentActivities)

	return StatsSnapshot{
		Version:              c.version,
		UptimeSeconds:        int64(time.Since(c.startTime).Seconds()),
		TotalRequests:        c.totalRequests,
		TodayRequests:        todayCount,
		TotalPageViews:       c.byRoute["document"],
		TodayPageViews:       todayPV,
		LastHourCount:        c.hourly[lastHourKey],
		ErrorRate:            errorRate,
		ByRoute:              routes,
		ByDomain:             domains,
		ByStatus:             statuses,
		Hourly:               hourlyList,
		RecentRequests:       recentReversed,
		RecentIntakes:        intakesCopy,
		RecentActivities:     activitiesCopy,
		Pipeline:             c.pipelineStats,
		CloudStorageEnabled:  c.cloudStorageEnabled,
		DataBucket:           c.dataBucket,
		DiscordNotifyEnabled: c.discordNotifyEnabled,
	}
}

// PrometheusMetrics formats the counters in Prometheus text exposition format.
func (c *Collector) PrometheusMetrics() string {
	c.mu.RLock()
	defer c.mu.RUnlock()

	var sb strings.Builder

	sb.WriteString("# HELP ribonclock_http_requests_total Total HTTP requests handled by Ribbon Clock Nginx.\n")
	sb.WriteString("# TYPE ribonclock_http_requests_total counter\n")

	keys := make([]requestMetricKey, 0, len(c.byMetric))
	for k := range c.byMetric {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].Domain != keys[j].Domain {
			return keys[i].Domain < keys[j].Domain
		}
		if keys[i].Route != keys[j].Route {
			return keys[i].Route < keys[j].Route
		}
		return keys[i].Status < keys[j].Status
	})

	for _, k := range keys {
		sb.WriteString(fmt.Sprintf("ribonclock_http_requests_total{domain=\"%s\",route=\"%s\",status=\"%s\"} %d\n",
			k.Domain, k.Route, k.Status, c.byMetric[k]))
	}

	sb.WriteString("\n# HELP ribonclock_monitor_uptime_seconds Uptime of the access monitor service.\n")
	sb.WriteString("# TYPE ribonclock_monitor_uptime_seconds gauge\n")
	sb.WriteString(fmt.Sprintf("ribonclock_monitor_uptime_seconds %d\n", int64(time.Since(c.startTime).Seconds())))

	// Pipeline Ingestion & Cost Shield Funnel Metrics
	sb.WriteString("\n# HELP ribonclock_pipeline_detected_posts_total Total raw posts detected across crawl runs.\n")
	sb.WriteString("# TYPE ribonclock_pipeline_detected_posts_total counter\n")
	sb.WriteString(fmt.Sprintf("ribonclock_pipeline_detected_posts_total %d\n", c.pipelineStats.DetectedPosts))

	sb.WriteString("\n# HELP ribonclock_pipeline_filtered_posts_total Total posts filtered out by local pre-filter stage.\n")
	sb.WriteString("# TYPE ribonclock_pipeline_filtered_posts_total counter\n")
	sb.WriteString(fmt.Sprintf("ribonclock_pipeline_filtered_posts_total{stage=\"media\"} %d\n", c.pipelineStats.FilterBreakdown.Media))
	sb.WriteString(fmt.Sprintf("ribonclock_pipeline_filtered_posts_total{stage=\"age\"} %d\n", c.pipelineStats.FilterBreakdown.Age))
	sb.WriteString(fmt.Sprintf("ribonclock_pipeline_filtered_posts_total{stage=\"keyword\"} %d\n", c.pipelineStats.FilterBreakdown.Keyword))
	sb.WriteString(fmt.Sprintf("ribonclock_pipeline_filtered_posts_total{stage=\"duplicate\"} %d\n", c.pipelineStats.FilterBreakdown.Duplicate))

	sb.WriteString("\n# HELP ribonclock_pipeline_ai_dispatched_total Total candidate posts dispatched to Cloud Run AI parser.\n")
	sb.WriteString("# TYPE ribonclock_pipeline_ai_dispatched_total counter\n")
	sb.WriteString(fmt.Sprintf("ribonclock_pipeline_ai_dispatched_total %d\n", c.pipelineStats.AIDispatched))

	sb.WriteString("\n# HELP ribonclock_pipeline_ai_cache_hits_total Total AI parser invocations saved via fingerprint cache.\n")
	sb.WriteString("# TYPE ribonclock_pipeline_ai_cache_hits_total counter\n")
	sb.WriteString(fmt.Sprintf("ribonclock_pipeline_ai_cache_hits_total %d\n", c.pipelineStats.AICacheHits))

	sb.WriteString("\n# HELP ribonclock_pipeline_promoted_sessions_total Total timetable sessions promoted to schedule.json.\n")
	sb.WriteString("# TYPE ribonclock_pipeline_promoted_sessions_total gauge\n")
	sb.WriteString(fmt.Sprintf("ribonclock_pipeline_promoted_sessions_total %d\n", c.pipelineStats.PromotedSessions))

	sb.WriteString("\n# HELP ribonclock_pipeline_estimated_cost_saved_usd Cumulative estimated API cost saved in USD via local filtering.\n")
	sb.WriteString("# TYPE ribonclock_pipeline_estimated_cost_saved_usd gauge\n")
	sb.WriteString(fmt.Sprintf("ribonclock_pipeline_estimated_cost_saved_usd %.4f\n", c.pipelineStats.EstimatedCostSavedUSD))

	return sb.String()
}
