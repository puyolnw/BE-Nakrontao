package content

import (
	"strings"
	"testing"
)

// Thai takes three bytes per character, so the limit has to count characters.
func TestTextLimitCountsCharacters(t *testing.T) {
	if err := (I18n{"th": strings.Repeat("ก", 200)}).check("title", 200, true); err != nil {
		t.Fatalf("200 Thai characters rejected: %v", err)
	}
	err := (I18n{"th": strings.Repeat("ก", 201)}).check("title", 200, true)
	if err == nil || err.Error() != "title.th: too long (max 200 characters)" {
		t.Fatalf("got %v", err)
	}
	if err := checkLen("source", strings.Repeat("ก", 100), 100); err != nil {
		t.Fatalf("100 Thai characters rejected: %v", err)
	}
}
