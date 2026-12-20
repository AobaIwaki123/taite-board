package promexport

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// ErrorCounts summarizes HTTP 4xx and 5xx totals in a time window.
type ErrorCounts struct {
	Status4xx int64 `json:"status_4xx"`
	Status5xx int64 `json:"status_5xx"`
}

// WindowStats holds aggregated traffic stats for one Prometheus range window.
type WindowStats struct {
	TotalRequests int64            `json:"total_requests"`
	PeakRPS       float64          `json:"peak_rps"`
	ByDomain      map[string]int64 `json:"by_domain"`
	ByRoute       map[string]int64 `json:"by_route"`
	Errors        ErrorCounts      `json:"errors"`
}

// ContainerLoad summarizes CPU and memory consumption for one container.
type ContainerLoad struct {
	CPUMillicores    float64  `json:"cpu_millicores"`
	MemoryMiB        float64  `json:"memory_mib"`
	MemoryLimitMiB   float64  `json:"memory_limit_mib"`
	MemoryPctOfLimit *float64 `json:"memory_pct_of_limit"`
}

// Report is the daily Prometheus summary JSON exported to GCS for the Ops Agent.
type Report struct {
	SchemaVersion   int                      `json:"schema_version"`
	GeneratedAt     string                   `json:"generated_at"`
	DateJST         string                   `json:"date_jst"`
	Namespace       string                   `json:"namespace"`
	CurrentRPS5m    float64                  `json:"current_rps_5m"`
	NetworkTxKbps5m float64                  `json:"network_tx_kbps_5m"`
	Windows         map[string]WindowStats   `json:"windows"`
	Containers      map[string]ContainerLoad `json:"containers"`
}

type promResponse struct {
	Status string `json:"status"`
	Data   struct {
		Result []struct {
			Metric map[string]string `json:"metric"`
			Value  []any             `json:"value"`
		} `json:"result"`
	} `json:"data"`
}

// Client queries a Prometheus HTTP API endpoint.
type Client struct {
	BaseURL    string
	HTTPClient *http.Client
}

// Query executes an instant PromQL query against /api/v1/query.
func (c *Client) Query(ctx context.Context, promql string) (*promResponse, error) {
	httpClient := c.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 10 * time.Second}
	}
	base := strings.TrimRight(strings.TrimSpace(c.BaseURL), "/")
	endpoint := fmt.Sprintf("%s/api/v1/query?query=%s", base, url.QueryEscape(promql))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("prometheus HTTP %d for query %q", resp.StatusCode, promql)
	}
	var out promResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	return &out, nil
}

func parseSampleValue(val []any) float64 {
	if len(val) < 2 {
		return 0
	}
	switch v := val[1].(type) {
	case string:
		n, err := strconv.ParseFloat(v, 64)
		if err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
			return 0
		}
		return n
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return 0
		}
		return v
	default:
		return 0
	}
}

func parseScalar(resp *promResponse) float64 {
	if resp == nil || resp.Status != "success" || len(resp.Data.Result) == 0 {
		return 0
	}
	return parseSampleValue(resp.Data.Result[0].Value)
}

func parseVectorByLabel(resp *promResponse, label string) map[string]float64 {
	out := make(map[string]float64)
	if resp == nil || resp.Status != "success" {
		return out
	}
	for _, item := range resp.Data.Result {
		k := strings.TrimSpace(item.Metric[label])
		if k == "" {
			k = "unknown"
		}
		out[k] += parseSampleValue(item.Value)
	}
	return out
}

func roundTo(v float64, decimals int) float64 {
	pow := math.Pow(10, float64(decimals))
	return math.Round(v*pow) / pow
}

// Collect queries Prometheus for all configured windows and pod container load metrics.
func Collect(ctx context.Context, client *Client, namespace string, windows []string, now time.Time) (*Report, error) {
	if strings.TrimSpace(namespace) == "" {
		namespace = "ribonclock"
	}
	if len(windows) == 0 {
		windows = []string{"1h", "24h", "7d"}
	}
	jst := time.FixedZone("Asia/Tokyo", 9*60*60)
	nowJST := now.In(jst)

	winStats := make(map[string]WindowStats, len(windows))
	for _, w := range windows {
		domResp, err := client.Query(ctx, fmt.Sprintf(`sum by (domain) (round(increase(ribonclock_http_requests_total[%s])))`, w))
		if err != nil {
			return nil, fmt.Errorf("window %s byDomain: %w", w, err)
		}
		routeResp, err := client.Query(ctx, fmt.Sprintf(`sum by (route) (round(increase(ribonclock_http_requests_total[%s])))`, w))
		if err != nil {
			return nil, fmt.Errorf("window %s byRoute: %w", w, err)
		}
		statusResp, err := client.Query(ctx, fmt.Sprintf(`sum by (status) (round(increase(ribonclock_http_requests_total[%s])))`, w))
		if err != nil {
			return nil, fmt.Errorf("window %s byStatus: %w", w, err)
		}
		peakResp, err := client.Query(ctx, fmt.Sprintf(`max_over_time((sum(rate(ribonclock_http_requests_total[1m])))[%s:1m])`, w))
		if err != nil {
			return nil, fmt.Errorf("window %s peakRps: %w", w, err)
		}

		rawDomain := parseVectorByLabel(domResp, "domain")
		rawRoute := parseVectorByLabel(routeResp, "route")
		rawStatus := parseVectorByLabel(statusResp, "status")

		byDomain := make(map[string]int64, len(rawDomain))
		var total int64
		for k, v := range rawDomain {
			r := int64(math.Round(v))
			byDomain[k] = r
			total += r
		}
		byRoute := make(map[string]int64, len(rawRoute))
		for k, v := range rawRoute {
			byRoute[k] = int64(math.Round(v))
		}
		var err4xx, err5xx int64
		for code, v := range rawStatus {
			r := int64(math.Round(v))
			if strings.HasPrefix(code, "4") {
				err4xx += r
			} else if strings.HasPrefix(code, "5") {
				err5xx += r
			}
		}

		winStats[w] = WindowStats{
			TotalRequests: total,
			PeakRPS:       roundTo(parseScalar(peakResp), 4),
			ByDomain:      byDomain,
			ByRoute:       byRoute,
			Errors: ErrorCounts{
				Status4xx: err4xx,
				Status5xx: err5xx,
			},
		}
	}

	rpsResp, err := client.Query(ctx, `sum(rate(ribonclock_http_requests_total[5m]))`)
	if err != nil {
		return nil, fmt.Errorf("currentRps: %w", err)
	}
	cpuResp, err := client.Query(ctx, fmt.Sprintf(`sum by (container) (rate(container_cpu_usage_seconds_total{namespace=%q,container!=""}[5m]))`, namespace))
	if err != nil {
		return nil, fmt.Errorf("podCpu: %w", err)
	}
	memResp, err := client.Query(ctx, fmt.Sprintf(`sum by (container) (container_memory_working_set_bytes{namespace=%q,container!=""})`, namespace))
	if err != nil {
		return nil, fmt.Errorf("podMem: %w", err)
	}
	limitResp, err := client.Query(ctx, fmt.Sprintf(`sum by (container) (kube_pod_container_resource_limits{namespace=%q,resource="memory"})`, namespace))
	if err != nil {
		return nil, fmt.Errorf("podMemLimit: %w", err)
	}
	txResp, err := client.Query(ctx, fmt.Sprintf(`sum(rate(container_network_transmit_bytes_total{namespace=%q}[5m]))`, namespace))
	if err != nil {
		return nil, fmt.Errorf("podTx: %w", err)
	}

	cpuMap := parseVectorByLabel(cpuResp, "container")
	memMap := parseVectorByLabel(memResp, "container")
	limitMap := parseVectorByLabel(limitResp, "container")

	names := make(map[string]struct{})
	for k := range cpuMap {
		names[k] = struct{}{}
	}
	for k := range memMap {
		names[k] = struct{}{}
	}
	containers := make(map[string]ContainerLoad, len(names))
	for name := range names {
		usedMiB := roundTo(memMap[name]/(1024*1024), 2)
		limitMiB := roundTo(limitMap[name]/(1024*1024), 2)
		var pct *float64
		if limitMiB > 0 {
			v := roundTo((usedMiB/limitMiB)*100, 1)
			pct = &v
		}
		containers[name] = ContainerLoad{
			CPUMillicores:    roundTo(cpuMap[name]*1000, 2),
			MemoryMiB:        usedMiB,
			MemoryLimitMiB:   limitMiB,
			MemoryPctOfLimit: pct,
		}
	}

	return &Report{
		SchemaVersion:   1,
		GeneratedAt:     nowJST.Format(time.RFC3339),
		DateJST:         nowJST.Format("2006-01-02"),
		Namespace:       namespace,
		CurrentRPS5m:    roundTo(parseScalar(rpsResp), 4),
		NetworkTxKbps5m: roundTo(parseScalar(txResp)/1024, 2),
		Windows:         winStats,
		Containers:      containers,
	}, nil
}
