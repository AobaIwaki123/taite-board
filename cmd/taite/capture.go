package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/AobaIwaki123/taite-board/internal/raw"
	"github.com/AobaIwaki123/taite-board/internal/resolve"
	"github.com/AobaIwaki123/taite-board/internal/source/x"
)

func runCaptureCase(args []string) {
	fs := flag.NewFlagSet("capture-case", flag.ExitOnError)
	sessionID := fs.String("session", "", "Session ID to capture (e.g. 20261206-1)")
	group := fs.String("group", "ribonclock", "Target group ID")
	schedSource := fs.String("schedule", "", "Optional local file or HTTP URL to schedule.json (defaults to public GCS)")
	postURLOverride := fs.String("url", "", "Optional source X URL override")
	postJSONFile := fs.String("post-json", "", "Optional local raw.Post JSON file (skips remote X fetch)")
	outPath := fs.String("out", "", "Output golden fixture path (defaults to internal/resolve/testdata/cases/<session>.json)")
	_ = fs.Parse(args)

	if strings.TrimSpace(*sessionID) == "" {
		fmt.Fprintln(os.Stderr, "Usage: taite capture-case --session <id> [--group <group>] [--schedule <path-or-url>] [--out <path>]")
		os.Exit(2)
	}

	src := strings.TrimSpace(*schedSource)
	if src == "" {
		src = fmt.Sprintf("https://storage.googleapis.com/taite-board-data/data/groups/%s/schedule.json?t=%d", *group, time.Now().Unix())
	}

	schedBytes, err := readFileOrHTTP(src, 15*time.Second)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Failed reading schedule %s: %v\n", src, err)
		os.Exit(1)
	}

	var doc struct {
		Sessions []map[string]any `json:"sessions"`
	}
	if err := json.Unmarshal(schedBytes, &doc); err != nil {
		fmt.Fprintf(os.Stderr, "Failed parsing schedule JSON: %v\n", err)
		os.Exit(1)
	}

	var targetSess map[string]any
	for _, s := range doc.Sessions {
		if id, _ := s["id"].(string); id == *sessionID {
			targetSess = s
			break
		}
	}
	if targetSess == nil {
		fmt.Fprintf(os.Stderr, "Session %q not found in %s\n", *sessionID, src)
		os.Exit(1)
	}

	var post *raw.Post
	if strings.TrimSpace(*postJSONFile) != "" {
		b, err := os.ReadFile(*postJSONFile)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Read %s failed: %v\n", *postJSONFile, err)
			os.Exit(1)
		}
		var p raw.Post
		if err := json.Unmarshal(b, &p); err != nil {
			fmt.Fprintf(os.Stderr, "Parse post JSON failed: %v\n", err)
			os.Exit(1)
		}
		post = &p
	} else {
		sourceURL := strings.TrimSpace(*postURLOverride)
		if sourceURL == "" {
			sourceURL = findXSourceURL(targetSess)
		}
		if sourceURL != "" {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			fetched, err := x.NewClient(15 * time.Second).FetchPost(ctx, sourceURL)
			if err != nil {
				fmt.Fprintf(os.Stderr, "Warning: failed fetching X post %s: %v (continuing with empty text)\n", sourceURL, err)
			} else {
				post = fetched
			}
		}
	}

	gc, err := resolve.BuildGoldenCaseFromSession(*group, targetSess, post)
	if err != nil {
		fmt.Fprintf(os.Stderr, "BuildGoldenCaseFromSession failed: %v\n", err)
		os.Exit(1)
	}
	encoded, err := resolve.MarshalGoldenCase(gc)
	if err != nil {
		fmt.Fprintf(os.Stderr, "MarshalGoldenCase failed: %v\n", err)
		os.Exit(1)
	}

	dest := strings.TrimSpace(*outPath)
	if dest == "" {
		dest = filepath.Join("internal", "resolve", "testdata", "cases", *sessionID+".json")
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0755); err != nil {
		fmt.Fprintf(os.Stderr, "Create dir failed: %v\n", err)
		os.Exit(1)
	}
	if err := os.WriteFile(dest, encoded, 0644); err != nil {
		fmt.Fprintf(os.Stderr, "Write %s failed: %v\n", dest, err)
		os.Exit(1)
	}

	fmt.Printf("Wrote golden case draft: %s\n", dest)
	fmt.Println("Next: double-check expected fields against raw text and attached flyer images (review_required=true), then run:")
	fmt.Println("  go test -v ./internal/resolve -run TestResolve_GoldenCases")
}

func readFileOrHTTP(src string, timeout time.Duration) ([]byte, error) {
	if strings.HasPrefix(src, "http://") || strings.HasPrefix(src, "https://") {
		client := &http.Client{Timeout: timeout}
		resp, err := client.Get(src)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("HTTP %d from %s", resp.StatusCode, src)
		}
		return io.ReadAll(resp.Body)
	}
	return os.ReadFile(src)
}

func findXSourceURL(sess map[string]any) string {
	if refs, ok := sess["source_refs"].([]any); ok {
		for _, item := range refs {
			if m, ok := item.(map[string]any); ok {
				if tp, _ := m["type"].(string); tp == "x_post" {
					if u, _ := m["url"].(string); u != "" {
						return u
					}
				}
			}
		}
	}
	u, _ := sess["source_tweet_url"].(string)
	return u
}
