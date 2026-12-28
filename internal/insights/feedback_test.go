package insights

import "testing"

func TestWebURL(t *testing.T) {
	for in, want := range map[string]bool{
		"https://forms.gle/abc123": true, "http://example.com/?a=ก": true,
		"javascript:alert(1)": false, "//evil.example": false, "/survey": false, "https://": false, "https://user:pw@example.com": false,
	} {
		if got := webURL(in); got != want {
			t.Errorf("webURL(%q) = %v, want %v", in, got, want)
		}
	}
}
