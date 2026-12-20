package promexport

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func jsonResponse(body string) *http.Response {
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func TestCollect_AggregatesTrafficAndContainers(t *testing.T) {
	client := &Client{
		BaseURL: "http://prom.local:9090",
		HTTPClient: &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				q := r.URL.Query().Get("query")
				switch {
				case strings.Contains(q, "by (domain)"):
					return jsonResponse(`{"status":"success","data":{"result":[{"metric":{"domain":"ribonclock"},"value":[1700000000,"120"]},{"metric":{"domain":"dollykiss"},"value":[1700000000,"30"]}]}}`), nil
				case strings.Contains(q, "by (route)"):
					return jsonResponse(`{"status":"success","data":{"result":[{"metric":{"route":"document"},"value":[1700000000,"90"]},{"metric":{"route":"schedule"},"value":[1700000000,"60"]}]}}`), nil
				case strings.Contains(q, "by (status)"):
					return jsonResponse(`{"status":"success","data":{"result":[{"metric":{"status":"200"},"value":[1700000000,"145"]},{"metric":{"status":"404"},"value":[1700000000,"4"]},{"metric":{"status":"502"},"value":[1700000000,"1"]}]}}`), nil
				case strings.Contains(q, "max_over_time"):
					return jsonResponse(`{"status":"success","data":{"result":[{"metric":{},"value":[1700000000,"1.25"]}]}}`), nil
				case strings.Contains(q, "container_cpu_usage_seconds_total"):
					return jsonResponse(`{"status":"success","data":{"result":[{"metric":{"container":"web"},"value":[1700000000,"0.015"]}]}}`), nil
				case strings.Contains(q, "container_memory_working_set_bytes"):
					return jsonResponse(`{"status":"success","data":{"result":[{"metric":{"container":"web"},"value":[1700000000,"67108864"]}]}}`), nil
				case strings.Contains(q, "kube_pod_container_resource_limits"):
					return jsonResponse(`{"status":"success","data":{"result":[{"metric":{"container":"web"},"value":[1700000000,"268435456"]}]}}`), nil
				case strings.Contains(q, "container_network_transmit_bytes_total"):
					return jsonResponse(`{"status":"success","data":{"result":[{"metric":{},"value":[1700000000,"2048"]}]}}`), nil
				default:
					return jsonResponse(`{"status":"success","data":{"result":[{"metric":{},"value":[1700000000,"0.5"]}]}}`), nil
				}
			}),
		},
	}

	now := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC) // 2026-12-20 09:00 JST
	report, err := Collect(context.Background(), client, "ribonclock", []string{"24h"}, now)
	if err != nil {
		t.Fatalf("Collect failed: %v", err)
	}
	if report.DateJST != "2026-12-20" {
		t.Errorf("expected DateJST 2026-12-20, got %s", report.DateJST)
	}
	w24 := report.Windows["24h"]
	if w24.TotalRequests != 150 || w24.ByDomain["ribonclock"] != 120 || w24.Errors.Status4xx != 4 || w24.Errors.Status5xx != 1 || w24.PeakRPS != 1.25 {
		t.Errorf("unexpected 24h stats: %+v", w24)
	}
	web := report.Containers["web"]
	if web.CPUMillicores != 15 || web.MemoryMiB != 64 || web.MemoryLimitMiB != 256 || web.MemoryPctOfLimit == nil || *web.MemoryPctOfLimit != 25 {
		t.Errorf("unexpected container load: %+v", web)
	}
	if report.NetworkTxKbps5m != 2 {
		t.Errorf("expected 2 KiB/s, got %v", report.NetworkTxKbps5m)
	}
}
