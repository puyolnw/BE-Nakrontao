package content

import (
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// A long Thai phrase is more than 100 bytes well before it is 100 characters.
func TestLongThaiSearchStillFilters(t *testing.T) {
	q := strings.Repeat("ศาลเจ้า", 30)
	cond, args := search("", "title")(httptest.NewRequest("GET", "/?q="+url.QueryEscape(q), nil))
	if cond == "" || len([]rune(args[0].(string))) != 102 {
		t.Fatalf("long search ignored: %q %v", cond, args)
	}
}

func TestEventFilterSearchesAndCombines(t *testing.T) {
	cond, args := eventFilter(httptest.NewRequest("GET", "/?q=ศาล&from=2027-01-01&to=2027-12-31&when=upcoming", nil))
	want := "(" + searchable("title") + " ILIKE $1 OR " + searchable("description") + " ILIKE $1 OR source ILIKE $1) AND ends_at >= $2 AND starts_at < $3 AND ends_at >= now()"
	if cond != want || len(args) != 3 || args[0] != "%ศาล%" {
		t.Fatalf("got %q %v", cond, args)
	}
	if cond, args := eventFilter(httptest.NewRequest("GET", "/", nil)); cond != "" || len(args) != 0 {
		t.Fatalf("empty query must not filter, got %q %v", cond, args)
	}
}
