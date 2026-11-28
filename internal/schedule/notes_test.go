package schedule

import "testing"

func TestMergeSpecialNotes_DeduplicatesSegments(t *testing.T) {
	cases := []struct {
		name      string
		primary   string
		secondary string
		want      string
	}{
		{
			name:      "overlapping slash-joined notes",
			primary:   "動員重要ライブ / 前売完売",
			secondary: "前売完売 / 早割¥1,000キャッシュバック",
			want:      "動員重要ライブ / 前売完売 / 早割¥1,000キャッシュバック",
		},
		{
			name:      "multiline and blank lines",
			primary:   "私服出演\n\n並行物販A",
			secondary: "並行物販A / クレジットカードのみ",
			want:      "私服出演 / 並行物販A / クレジットカードのみ",
		},
		{
			name:      "only secondary",
			primary:   "",
			secondary: "ソロ出演",
			want:      "ソロ出演",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := MergeSpecialNotes(tc.primary, tc.secondary); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}
