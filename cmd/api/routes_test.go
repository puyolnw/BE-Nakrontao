package main

import (
	"os"
	"testing"
)

// The server answers 404 for unknown pages, so its list must follow the web app's routes folder.
func TestPagesMatchWebRoutes(t *testing.T) {
	entries, err := os.ReadDir("../../../web/src/routes")
	if err != nil {
		t.Skip("web sources not next to the server")
	}
	for _, e := range entries {
		if e.IsDir() && !pages[e.Name()] {
			t.Errorf("page /%s is missing from pages in main.go", e.Name())
		}
	}
	admin, _ := os.ReadDir("../../../web/src/routes/admin")
	for _, e := range admin {
		if e.IsDir() && !adminPages[e.Name()] {
			t.Errorf("page /admin/%s is missing from adminPages in main.go", e.Name())
		}
	}
	switchedOff["/survey"], switchedOff["/admin/eval"] = true, true
	defer clear(switchedOff)
	if isPage("/survey") || isPage("/admin/eval") || isPage("/admin/nope") || !isPage("/admin") || !isPage("/admin/c/places/3") {
		t.Error("isPage is wrong for admin or switched-off pages")
	}
	if isPage("/no-such-page") || !isPage("/places/3") || !isPage("/") {
		t.Error("isPage is wrong")
	}
}
