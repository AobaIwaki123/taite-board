package schedule

import (
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"testing"
)

type stubFingerprinter struct {
	sigs map[string]ImageSignature
	errs map[string]error
}

func (s *stubFingerprinter) Fingerprint(_ context.Context, rawURL string) (ImageSignature, error) {
	if err, ok := s.errs[rawURL]; ok {
		return ImageSignature{}, err
	}
	if sig, ok := s.sigs[rawURL]; ok {
		return sig, nil
	}
	return ImageSignature{}, errors.New("not found")
}

func makeGradientImage(w, h int, invert bool) image.Image {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			v := uint8((x*200)/w + (y*55)/h)
			if invert {
				v = 255 - v
			}
			img.Set(x, y, color.RGBA{R: v, G: v, B: v, A: 255})
		}
	}
	return img
}

func TestComputeImageSignatureMatchesResizedCopy(t *testing.T) {
	large := makeGradientImage(1532, 2048, false)
	resized := makeGradientImage(766, 1024, false)
	different := makeGradientImage(1532, 2048, true)

	sigLarge, err := ComputeImageSignature(large)
	if err != nil {
		t.Fatalf("large: %v", err)
	}
	sigResized, err := ComputeImageSignature(resized)
	if err != nil {
		t.Fatalf("resized: %v", err)
	}
	sigDiff, err := ComputeImageSignature(different)
	if err != nil {
		t.Fatalf("diff: %v", err)
	}

	if !IsVisuallyDuplicate(sigLarge, sigResized) {
		t.Fatalf("expected resized copy to match: %+v vs %+v", sigLarge, sigResized)
	}
	if IsVisuallyDuplicate(sigLarge, sigDiff) {
		t.Fatalf("expected inverted image not to match: %+v vs %+v", sigLarge, sigDiff)
	}
	// Shared blue frame + distinct center content (modeled on flyer vs timetable) must not collide.
	sigDistinctFrame := sigLarge
	for y := 4; y < 12; y++ {
		for x := 4; x < 12; x++ {
			sigDistinctFrame.Grid[y][x] += 40
		}
	}
	if IsVisuallyDuplicate(sigLarge, sigDistinctFrame) {
		t.Fatalf("expected distinct center content with similar border not to match")
	}
}

func TestVisualDedupeScheduleBytesRemovesCrossSourceDuplicateAndKeepsDistinct(t *testing.T) {
	raw := []byte(`{
  "schema_version": 1,
  "timezone": "Asia/Tokyo",
  "sessions": [
    {
      "id": "20261129-1",
      "image_url": "https://attachments.timetreeapp.com/dup-flyer.jpg",
      "images": [
        {"type": "flyer", "label": "告知画像", "url": "https://pbs.twimg.com/media/flyer.jpg?name=large"},
        {"type": "flyer", "label": "告知画像", "url": "https://attachments.timetreeapp.com/dup-flyer.jpg"},
        {"type": "flyer", "label": "告知画像", "url": "https://attachments.timetreeapp.com/timetable.jpg"},
        {"type": "flyer", "label": "告知画像", "url": "https://attachments.timetreeapp.com/unreachable.jpg"}
      ]
    }
  ]
}`)

	fp := &stubFingerprinter{
		sigs: map[string]ImageSignature{
			"https://pbs.twimg.com/media/flyer.jpg?name=large":    {Hash: 0xad0ca323bfcb4f1f, AspectRatio: 0.748, Valid: true},
			"https://attachments.timetreeapp.com/dup-flyer.jpg":   {Hash: 0x2d0ca3a2bbcbd71f, AspectRatio: 0.748, Valid: true}, // hamming=7
			"https://attachments.timetreeapp.com/timetable.jpg":   {Hash: 0xa5eaeaeaebcb5d1f, AspectRatio: 0.748, Valid: true}, // hamming=18
		},
		errs: map[string]error{
			"https://attachments.timetreeapp.com/unreachable.jpg": errors.New("timeout"),
		},
	}

	out, removed, err := VisualDedupeScheduleBytes(context.Background(), raw, fp)
	if err != nil {
		t.Fatalf("VisualDedupeScheduleBytes: %v", err)
	}
	if removed != 1 {
		t.Fatalf("expected 1 removed duplicate, got %d", removed)
	}

	var doc struct {
		Sessions []struct {
			ImageURL string `json:"image_url"`
			Images   []struct {
				URL string `json:"url"`
			} `json:"images"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatal(err)
	}
	got := doc.Sessions[0]
	if len(got.Images) != 3 {
		t.Fatalf("expected 3 images (X flyer + timetable + fail-open unreachable), got %d: %+v", len(got.Images), got.Images)
	}
	if got.ImageURL != "https://pbs.twimg.com/media/flyer.jpg?name=large" {
		t.Fatalf("expected image_url updated to kept representative, got %s", got.ImageURL)
	}
}

func TestVisualDedupePrefersXOverTimeTreeWhenTimeTreeCameFirst(t *testing.T) {
	raw := []byte(`{
  "schema_version": 1,
  "timezone": "Asia/Tokyo",
  "sessions": [
    {
      "id": "20261129-1",
      "image_url": "https://attachments.timetreeapp.com/dup-flyer.jpg",
      "images": [
        {"type": "flyer", "label": "告知画像", "url": "https://attachments.timetreeapp.com/dup-flyer.jpg"},
        {"type": "flyer", "label": "告知画像", "url": "https://pbs.twimg.com/media/flyer.jpg?name=large"},
        {"type": "flyer", "label": "告知画像", "url": "https://pbs.twimg.com/media/timetable.jpg?name=large"}
      ]
    },
    {
      "id": "20261101-1",
      "image_url": "https://attachments.timetreeapp.com/other.jpg",
      "images": [
        {"type": "flyer", "label": "告知画像", "url": "https://attachments.timetreeapp.com/other.jpg"},
        {"type": "flyer", "label": "告知画像", "url": "https://attachments.timetreeapp.com/other-copy.jpg"}
      ]
    }
  ]
}`)

	fp := &stubFingerprinter{
		sigs: map[string]ImageSignature{
			"https://attachments.timetreeapp.com/dup-flyer.jpg":     {Hash: 0x2d0ca3a2bbcbd71f, AspectRatio: 0.748, Valid: true},
			"https://pbs.twimg.com/media/flyer.jpg?name=large":      {Hash: 0xad0ca323bfcb4f1f, AspectRatio: 0.748, Valid: true},
			"https://pbs.twimg.com/media/timetable.jpg?name=large":  {Hash: 0xa5eaeaeaebcb5d1f, AspectRatio: 0.748, Valid: true},
		},
		errs: map[string]error{
			"https://attachments.timetreeapp.com/other.jpg":      errors.New("should not fetch untouched session"),
			"https://attachments.timetreeapp.com/other-copy.jpg": errors.New("should not fetch untouched session"),
		},
	}

	out, removed, err := VisualDedupeSessionByIDBytes(context.Background(), raw, "20261129-1", fp)
	if err != nil {
		t.Fatalf("VisualDedupeSessionByIDBytes: %v", err)
	}
	if removed != 1 {
		t.Fatalf("expected 1 removed duplicate in target session, got %d", removed)
	}

	var doc struct {
		Sessions []struct {
			ID       string `json:"id"`
			ImageURL string `json:"image_url"`
			Images   []struct {
				URL string `json:"url"`
			} `json:"images"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatal(err)
	}
	s0 := doc.Sessions[0]
	if len(s0.Images) != 2 {
		t.Fatalf("expected 2 images in 20261129-1, got %d: %+v", len(s0.Images), s0.Images)
	}
	if s0.Images[0].URL != "https://pbs.twimg.com/media/flyer.jpg?name=large" {
		t.Fatalf("expected X image to replace TimeTree duplicate, got %s", s0.Images[0].URL)
	}
	if s0.ImageURL != "https://pbs.twimg.com/media/flyer.jpg?name=large" {
		t.Fatalf("expected image_url upgraded to X URL, got %s", s0.ImageURL)
	}
	if len(doc.Sessions[1].Images) != 2 {
		t.Fatalf("expected untouched session 20261101-1 to keep 2 images")
	}
}

func uniformGrid(val float64) [16][16]float64 {
	var g [16][16]float64
	for y := 0; y < 16; y++ {
		for x := 0; x < 16; x++ {
			g[y][x] = val
		}
	}
	return g
}

func TestIsVisuallyDuplicate_NearDuplicateLowMAEVsDistinctPage(t *testing.T) {
	base := ImageSignature{
		Hash:        0x0000000000000000,
		Grid:        uniformGrid(100),
		AspectRatio: 0.707,
		Valid:       true,
	}
	// Hamming dist=9, MAE=6.0, arDelta=0.000 -> catches edited/recompressed duplicate flyer (e.g. 20261123-1 pattern)
	nearDup := ImageSignature{
		Hash:        0x01ff,
		Grid:        uniformGrid(106),
		AspectRatio: 0.707,
		Valid:       true,
	}
	if !IsVisuallyDuplicate(base, nearDup) {
		t.Fatal("expected dist=9 low-MAE same-aspect flyer to match as visually duplicate")
	}

	// Hamming dist=10, MAE=18.88, arDelta=0.000 -> distinct flyer vs timetable (e.g. 20261104-1 pattern) MUST NOT match
	distinctTimetable := ImageSignature{
		Hash:        0x03ff,
		Grid:        uniformGrid(118.88),
		AspectRatio: 0.707,
		Valid:       true,
	}
	if IsVisuallyDuplicate(base, distinctTimetable) {
		t.Fatal("expected dist=10 high-MAE timetable not to match flyer")
	}
}

func TestVisualDedupe_PreservesSpecificTimetableMetadataOnUpgrade(t *testing.T) {
	raw := []byte(`{
  "schema_version": 1,
  "timezone": "Asia/Tokyo",
  "sessions": [
    {
      "id": "20261130-1",
      "image_url": "https://attachments.timetreeapp.com/tt-table.jpg",
      "images": [
        {"type": "timetable", "label": "タイムテーブル", "url": "https://attachments.timetreeapp.com/tt-table.jpg"},
        {"type": "flyer", "label": "告知画像", "url": "https://pbs.twimg.com/media/x-table.jpg?name=large"}
      ]
    }
  ]
}`)
	fp := &stubFingerprinter{
		sigs: map[string]ImageSignature{
			"https://attachments.timetreeapp.com/tt-table.jpg":    {Hash: 0x000000000000001f, AspectRatio: 0.707, Valid: true},
			"https://pbs.twimg.com/media/x-table.jpg?name=large":  {Hash: 0x0000000000000000, AspectRatio: 0.707, Valid: true},
		},
	}
	out, removed, err := VisualDedupeSessionByIDBytes(context.Background(), raw, "20261130-1", fp)
	if err != nil {
		t.Fatalf("VisualDedupeSessionByIDBytes: %v", err)
	}
	if removed != 1 {
		t.Fatalf("expected 1 duplicate removed, got %d", removed)
	}
	var doc struct {
		Sessions []struct {
			Images []struct {
				Type  string `json:"type"`
				Label string `json:"label"`
				URL   string `json:"url"`
			} `json:"images"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatal(err)
	}
	got := doc.Sessions[0].Images[0]
	if got.URL != "https://pbs.twimg.com/media/x-table.jpg?name=large" || got.Type != "timetable" || got.Label != "タイムテーブル" {
		t.Fatalf("expected X URL inheriting timetable metadata, got %+v", got)
	}
}

func makeStripedTimetableImage(w, h, rowCount int, shift, rowTint uint8) image.Image {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			// Diagonal pastel border stripes like real festival timetables
			stripe := ((x + y + int(shift)) / 22) % 2
			r, g, b := uint8(236), uint8(214), uint8(196)
			if stripe == 0 {
				r, g, b = 247, 236, 224
			}
			// Header banner area
			if y >= h/16 && y <= h/5 && x >= w/6 && x <= w*5/6 {
				r, g, b = 85, 145, 225
			}
			// Inner white card + horizontal timetable text rows
			if y >= h*28/100 && y <= h*92/100 && x >= w/12 && x <= w*11/12 {
				r, g, b = 252, 252, 250
				rowSpan := (h * 64 / 100) / rowCount
				relY := y - h*28/100
				if relY%rowSpan < rowSpan/3 && x >= w*18/100 && x <= w*82/100 {
					r, g, b = 155-rowTint, 110, 80
				}
			}
			img.Set(x, y, color.RGBA{R: r, G: g, B: b, A: 255})
		}
	}
	return img
}

func TestIsVisuallyDuplicate_DiagonalStripeTimetableResize(t *testing.T) {
	orig := makeStripedTimetableImage(1448, 2048, 16, 0, 0)
	reencoded := makeStripedTimetableImage(1358, 1920, 16, 4, 2)
	differentRows := makeStripedTimetableImage(1448, 2048, 4, 0, 40)

	sigOrig, err := ComputeImageSignature(orig)
	if err != nil {
		t.Fatalf("ComputeImageSignature(orig): %v", err)
	}
	sigReencoded, err := ComputeImageSignature(reencoded)
	if err != nil {
		t.Fatalf("ComputeImageSignature(reencoded): %v", err)
	}
	sigDiff, err := ComputeImageSignature(differentRows)
	if err != nil {
		t.Fatalf("ComputeImageSignature(differentRows): %v", err)
	}

	if !IsVisuallyDuplicate(sigOrig, sigReencoded) {
		mae, maxD, corr := gridMetrics16(sigOrig.Grid, sigReencoded.Grid)
		t.Fatalf("expected resized striped timetable copy to match (mae=%.2f max=%.2f corr=%.4f)", mae, maxD, corr)
	}
	if IsVisuallyDuplicate(sigOrig, sigDiff) {
		mae, maxD, corr := gridMetrics16(sigOrig.Grid, sigDiff.Grid)
		t.Fatalf("expected distinct row density timetable not to false-match (mae=%.2f max=%.2f corr=%.4f)", mae, maxD, corr)
	}
}

func TestIsVisuallyDuplicate_PhotometricAgreementHighHamming1202(t *testing.T) {
	var gridA, gridB [16][16]float64
	for y := 0; y < 16; y++ {
		for x := 0; x < 16; x++ {
			base := 90.0 + float64(y*8) + float64(x*3)
			gridA[y][x] = base
			gridB[y][x] = base + float64(((x+y)%3)-1)*2.0
		}
	}
	sigTT := ImageSignature{Hash: 0x6868646c6c893716, Grid: gridA, AspectRatio: 0.7073, Valid: true}
	sigX := ImageSignature{Hash: 0xeae4eaeeecabb517, Grid: gridB, AspectRatio: 0.7070, Valid: true} // hamming=17
	if !IsVisuallyDuplicate(sigTT, sigX) {
		t.Fatal("expected high-correlation low-MAE resized timetable (ham=17, mae<=4) to match")
	}

	// Same border gradient, shifted middle card must fail photometric check
	gridDiff := gridA
	for y := 4; y < 12; y++ {
		for x := 4; x < 12; x++ {
			gridDiff[y][x] += 45.0
		}
	}
	sigOther := ImageSignature{Hash: 0xeae4eaeeecabb517, Grid: gridDiff, AspectRatio: 0.7070, Valid: true}
	if IsVisuallyDuplicate(sigTT, sigOther) {
		t.Fatal("expected localized center block difference (maxCell=45) to be rejected")
	}
}

func TestVisualDedupeSession_SyncsPrimaryURLOnVariantAndStaleTimeTree(t *testing.T) {
	raw := []byte(`{
  "schema_version": 1,
  "timezone": "Asia/Tokyo",
  "sessions": [
    {
      "id": "20261202-1",
      "image_url": "https://pbs.twimg.com/media/FLYER1.jpg?name=small",
      "images": [
        {"type": "timetable", "label": "タイムテーブル", "url": "https://pbs.twimg.com/media/FLYER1.jpg?name=small"},
        {"type": "flyer", "label": "告知画像", "url": "https://pbs.twimg.com/media/FLYER1.jpg?name=orig"}
      ]
    },
    {
      "id": "20261202-2",
      "image_url": "https://attachments.timetreeapp.com/stale-primary.jpg",
      "images": [
        {"type": "flyer", "label": "告知画像", "url": "https://pbs.twimg.com/media/FLYER2.jpg?name=large"}
      ]
    }
  ]
}`)
	fp := &stubFingerprinter{
		sigs: map[string]ImageSignature{
			"https://attachments.timetreeapp.com/stale-primary.jpg":  {Hash: 0x0000000000000007, AspectRatio: 0.707, Valid: true},
			"https://pbs.twimg.com/media/FLYER2.jpg?name=large":      {Hash: 0x0000000000000000, AspectRatio: 0.707, Valid: true},
		},
	}
	out, _, err := VisualDedupeScheduleBytes(context.Background(), raw, fp)
	if err != nil {
		t.Fatalf("VisualDedupeScheduleBytes: %v", err)
	}
	var doc struct {
		Sessions []struct {
			ID       string `json:"id"`
			ImageURL string `json:"image_url"`
			Images   []struct {
				Type  string `json:"type"`
				Label string `json:"label"`
				URL   string `json:"url"`
			} `json:"images"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatal(err)
	}
	if s0 := doc.Sessions[0]; s0.ImageURL != "https://pbs.twimg.com/media/FLYER1.jpg?name=orig" ||
		len(s0.Images) != 1 || s0.Images[0].Type != "timetable" || s0.Images[0].Label != "タイムテーブル" {
		t.Fatalf("expected ?name=small->orig upgrade to sync image_url and preserve metadata, got %+v", s0)
	}
	if s1 := doc.Sessions[1]; s1.ImageURL != "https://pbs.twimg.com/media/FLYER2.jpg?name=large" {
		t.Fatalf("expected stale TimeTree image_url upgraded to kept X URL, got %+v", s1)
	}
}
