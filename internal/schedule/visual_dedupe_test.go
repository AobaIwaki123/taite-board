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
