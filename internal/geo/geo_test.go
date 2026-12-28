package geo

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	cases := []struct {
		link     string
		lat, lon float64
		approx   bool
		name     string
	}{
		{"https://www.google.com/maps/place/%E0%B8%98%E0%B8%99%E0%B8%A0%E0%B8%93/@16.2419443,103.2445494,13.89z/data=!4m6!3m5!1s0x3122:0xb2!8m2!3d16.2498988!4d103.2617135!16s?entry=tts", 16.2498988, 103.2617135, false, "ธนภณ"},
		{"https://maps.google.com/?q=15.509,103.3793", 15.509, 103.3793, false, ""},
		{"https://www.google.com/maps/search/?api=1&query=15.509%2C103.3793", 15.509, 103.3793, false, ""},
		{"https://www.google.com/maps/search/15.509,+103.3793?entry=tts", 15.509, 103.3793, false, ""},
		{"https://www.google.com/maps/dir/?api=1&destination=15.5,103.4", 15.5, 103.4, false, ""},
		{"https://www.google.com/maps/@15.509,103.3793,15z", 15.509, 103.3793, true, ""},
	}
	for _, c := range cases {
		u, err := url.Parse(c.link)
		if err != nil {
			t.Fatal(err)
		}
		it, _ := parse(u)
		if it == nil || it.Lat != c.lat || it.Lon != c.lon || it.Approx != c.approx || it.Name != c.name {
			t.Errorf("%s: got %+v", c.link, it)
		}
	}
	u, _ := url.Parse("https://www.google.com/maps?q=%E0%B8%A7%E0%B8%B1%E0%B8%94+A&ftid=0x1:0x2")
	if it, name := parse(u); it != nil || name != "วัด A" {
		t.Errorf("name only: %+v %q", it, name)
	}
}

func TestPair(t *testing.T) {
	for s, want := range map[string]bool{
		"15.509, 103.3793": true, "(15.509,103.3793)": true, "15.509 103.3793": true,
		"103.3793, 15.509": false, "0,0": false, "บ้าน 5": false, "15.5": false,
	} {
		if _, _, ok := pair(s); ok != want {
			t.Errorf("pair(%q) = %v", s, ok)
		}
	}
	if lat, lon, ok := pair(`15°30'33.5"N 103°22'58.3"E`); !ok || lat != 15.509306 || lon != 103.382861 {
		t.Errorf("degrees, minutes, seconds: %v %v %v", lat, lon, ok)
	}
	if _, _, ok := pair(`15°75'33.5"N 103°22'58.3"E`); ok {
		t.Error("75 minutes accepted")
	}
}

func TestFindLink(t *testing.T) {
	for s, want := range map[string]string{
		"ร้านแอร์\nhttps://maps.app.goo.gl/uzB1?g_st=ic": "https://maps.app.goo.gl/uzB1?g_st=ic",
		"maps.app.goo.gl/uzB1": "https://maps.app.goo.gl/uzB1",
		"วัดโพธิ์ชัย":          "",
	} {
		if got := findLink(s); got != want {
			t.Errorf("findLink(%q) = %q", s, got)
		}
	}
}

type trip func(*http.Request) (*http.Response, error)

func (f trip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func redirectTo(loc string, asked *[]string) trip {
	return func(r *http.Request) (*http.Response, error) {
		*asked = append(*asked, r.URL.Host)
		return &http.Response{StatusCode: 302, Header: http.Header{"Location": {loc}}, Body: io.NopCloser(strings.NewReader("")), Request: r}, nil
	}
}

func TestResolveFollowsOnlyGoogle(t *testing.T) {
	for _, loc := range []string{"http://169.254.169.254/latest", "http://localhost:5432/", "https://evil.example/@15.5,103.3", "https://google.com.evil.example/maps/@1.5,2.5", "https://www.google.com:8080/maps/@15.5,103.3"} {
		var asked []string
		h := New(nil)
		h.client.Transport = redirectTo(loc, &asked)
		it, _, err := h.resolve(context.Background(), "https://maps.app.goo.gl/x")
		if it != nil || err == nil || len(asked) != 1 {
			t.Errorf("%s: item %+v err %v asked %v", loc, it, err, asked)
		}
	}
	var asked []string
	h := New(nil)
	h.client.Transport = redirectTo("https://consent.google.com/ml?continue="+url.QueryEscape("https://www.google.com/maps/place/A/data=!3d15.5!4d103.3"), &asked)
	if it, _, err := h.resolve(context.Background(), "https://maps.app.goo.gl/x"); err != nil || it == nil || it.Lat != 15.5 {
		t.Errorf("consent page: %+v %v", it, err)
	}
}

func TestMatches(t *testing.T) {
	if matches("บ้านเมืองเตา", "บ้านตับเต่า, จังหวัดยโสธร") || !matches("พยัคฆภูมิพิสัย", "อำเภอพยัคฆภูมิพิสัย, จังหวัดมหาสารคาม") || !matches("Wat Pho", "วัดโพธิ์") {
		t.Error("wrong match")
	}
}
