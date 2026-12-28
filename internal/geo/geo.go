// Package geo turns what an editor pastes or types into coordinates: a Google Maps link, a
// "lat, lon" pair, or a place name.
package geo

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/reclover/sinakhontao/internal/httpx"
)

const (
	userAgent    = "tourism-cms/1.0"
	maxRedirects = 5
	maxResults   = 6
)

type Item struct {
	Name   string  `json:"name"`
	Detail string  `json:"detail"`
	Lat    float64 `json:"lat"`
	Lon    float64 `json:"lon"`
	Source string  `json:"source"` // link, coords, site or osm
	// Approx marks the centre of the map view: the link named no exact pin.
	Approx bool `json:"approx"`
}

type Handler struct {
	Pool    *pgxpool.Pool
	Limiter *httpx.Limiter

	client    *http.Client
	searchURL string
	mu        sync.Mutex
	last      time.Time
}

func New(pool *pgxpool.Pool) *Handler {
	return &Handler{
		Pool:      pool,
		Limiter:   httpx.NewLimiter(30, 10),
		searchURL: "https://nominatim.openstreetmap.org/search",
		client: &http.Client{
			Timeout: 8 * time.Second,
			// Redirects are followed by hand so that every hop is checked against the allowed hosts.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

var errBadLink = fail(http.StatusUnprocessableEntity, "bad_link", "ใช้ได้เฉพาะลิงก์จาก Google Maps")

func fail(status int, code, msg string) error {
	return &httpx.Error{Status: status, Code: code, Message: msg}
}

// Find answers POST /api/v1/admin/geo {"q": "..."}.
func (h *Handler) Find(w http.ResponseWriter, r *http.Request) error {
	var req struct {
		Q string `json:"q"`
	}
	if err := httpx.Decode(w, r, &req); err != nil {
		return err
	}
	q := strings.TrimSpace(req.Q)
	if q == "" || len(q) > 4000 {
		return httpx.BadRequest("วางลิงก์ Google Maps หรือพิมพ์ชื่อสถานที่ก่อน")
	}
	if !h.Limiter.Allow(httpx.ClientIP(r)) {
		return httpx.TooMany()
	}
	if lat, lon, ok := pair(q); ok {
		return httpx.JSON(w, http.StatusOK, map[string]any{"items": []Item{{Name: "พิกัดที่วาง", Lat: lat, Lon: lon, Source: "coords"}}})
	}
	if pairRe.MatchString(q) || dmsRe.MatchString(q) {
		return httpx.BadRequest("พิกัดไม่ถูกต้อง ละติจูดต้องอยู่ระหว่าง -90 ถึง 90 และลองจิจูดระหว่าง -180 ถึง 180")
	}
	if link := findLink(q); link != "" {
		it, name, err := h.resolve(r.Context(), link)
		if err != nil {
			return err
		}
		if it != nil {
			return httpx.JSON(w, http.StatusOK, map[string]any{"items": []Item{*it}})
		}
		if name == "" {
			return fail(http.StatusUnprocessableEntity, "no_coordinates", "ลิงก์นี้ไม่มีพิกัด เปิดใน Google Maps กดที่สถานที่ แล้วกด “แชร์” เพื่อคัดลอกลิงก์ใหม่")
		}
		q = name // some shared links carry only the place's name
	} else if strings.Contains(q, "://") {
		return errBadLink
	}
	if utf8.RuneCountInString(q) < 2 || utf8.RuneCountInString(q) > 200 {
		return httpx.BadRequest("ชื่อสถานที่ต้องยาว 2–200 ตัวอักษร")
	}
	items, err := h.site(r.Context(), q)
	if err != nil {
		return err
	}
	found, err := h.osm(r.Context(), q)
	if err != nil {
		if r.Context().Err() != nil {
			return err
		}
		slog.Warn("place search failed", "err", err)
		if len(items) == 0 {
			return fail(http.StatusBadGateway, "search_failed", "ค้นหาชื่อไม่ได้ตอนนี้ ลองใหม่ หรือวางลิงก์ Google Maps แทน")
		}
	}
	items = append(items, found...)
	return httpx.JSON(w, http.StatusOK, map[string]any{"items": items[:min(len(items), maxResults)]})
}

var (
	linkRe = regexp.MustCompile(`(?i)(?:https?://)?(?:maps\.app\.goo\.gl|goo\.gl/maps|(?:www\.|maps\.)?google\.(?:com|co\.th))/?[^\s<>"]*`)
	pairRe = regexp.MustCompile(`^\s*(?:loc:)?\(?\s*(-?\d{1,3}(?:\.\d+)?)\s*°?\s*[, ]\s*(-?\d{1,3}(?:\.\d+)?)\s*°?\s*\)?\s*$`)
	// dmsRe reads what Google Maps shows under a pin: 15°30'33.5"N 103°22'58.3"E
	dmsRe  = regexp.MustCompile(`(?i)^\s*(\d{1,2})°\s*(\d{1,2})['′’]\s*(\d{1,2}(?:\.\d+)?)(?:"|″|”|'')\s*([NS])[\s,]+(\d{1,3})°\s*(\d{1,2})['′’]\s*(\d{1,2}(?:\.\d+)?)(?:"|″|”|'')\s*([EW])\s*$`)
	pinRe  = regexp.MustCompile(`!3d(-?\d+(?:\.\d+)?)!4d(-?\d+(?:\.\d+)?)`)
	viewRe = regexp.MustCompile(`/@(-?\d+(?:\.\d+)?),(-?\d+(?:\.\d+)?)`)
)

func findLink(s string) string {
	l := linkRe.FindString(s)
	if l != "" && !strings.Contains(l, "://") {
		l = "https://" + l
	}
	return l
}

func coords(a, b string) (lat, lon float64, ok bool) {
	lat, e1 := strconv.ParseFloat(a, 64)
	lon, e2 := strconv.ParseFloat(b, 64)
	if e1 != nil || e2 != nil || lat < -90 || lat > 90 || lon < -180 || lon > 180 || (lat == 0 && lon == 0) {
		return 0, 0, false
	}
	return lat, lon, true
}

func degrees(d, m, s string, negative bool) (float64, bool) {
	dd, _ := strconv.ParseFloat(d, 64)
	mm, _ := strconv.ParseFloat(m, 64)
	ss, _ := strconv.ParseFloat(s, 64)
	v := dd + mm/60 + ss/3600
	if negative {
		v = -v
	}
	return v, mm < 60 && ss < 60
}

func pair(s string) (lat, lon float64, ok bool) {
	if m := pairRe.FindStringSubmatch(s); m != nil {
		return coords(m[1], m[2])
	}
	if m := dmsRe.FindStringSubmatch(s); m != nil {
		lat, okLat := degrees(m[1], m[2], m[3], strings.EqualFold(m[4], "S"))
		lon, okLon := degrees(m[5], m[6], m[7], strings.EqualFold(m[8], "W"))
		if okLat && okLon {
			return coords(strconv.FormatFloat(lat, 'f', 6, 64), strconv.FormatFloat(lon, 'f', 6, 64))
		}
	}
	return 0, 0, false
}

// allowed keeps the server from being used to reach any address but Google Maps.
func allowed(u *url.URL) bool {
	if u.Scheme != "https" && u.Scheme != "http" || u.User != nil || u.Port() != "" {
		return false
	}
	switch strings.ToLower(u.Host) {
	case "maps.app.goo.gl", "goo.gl", "google.com", "www.google.com", "maps.google.com",
		"google.co.th", "www.google.co.th", "maps.google.co.th", "consent.google.com":
		return true
	}
	return false
}

// parse reads the coordinates, or at least the name, out of a full Google Maps address.
func parse(u *url.URL) (it *Item, name string) {
	path := u.Path
	if _, rest, ok := strings.Cut(path, "/place/"); ok {
		name, _, _ = strings.Cut(rest, "/")
		name = strings.TrimSpace(strings.ReplaceAll(name, "+", " "))
	}
	full := path + "?" + u.RawQuery
	if un, err := url.QueryUnescape(u.RawQuery); err == nil {
		full = path + "?" + un
	}
	if all := pinRe.FindAllStringSubmatch(full, -1); all != nil {
		m := all[len(all)-1]
		if lat, lon, ok := coords(m[1], m[2]); ok {
			return &Item{Name: name, Lat: lat, Lon: lon, Source: "link"}, name
		}
	}
	qs := u.Query()
	for _, k := range []string{"q", "query", "destination", "daddr", "ll"} {
		v := qs.Get(k)
		if lat, lon, ok := pair(v); ok {
			return &Item{Name: name, Lat: lat, Lon: lon, Source: "link"}, name
		}
		if name == "" && k != "ll" {
			name = strings.TrimSpace(v)
		}
	}
	for _, p := range []string{"/search/", "/place/", "/dir//"} {
		if _, rest, ok := strings.Cut(path, p); ok {
			seg, _, _ := strings.Cut(rest, "/")
			if lat, lon, ok := pair(strings.ReplaceAll(seg, "+", " ")); ok {
				return &Item{Lat: lat, Lon: lon, Source: "link"}, ""
			}
			if name == "" && p == "/search/" {
				name = strings.TrimSpace(strings.ReplaceAll(seg, "+", " "))
			}
		}
	}
	if m := viewRe.FindStringSubmatch(path); m != nil {
		if lat, lon, ok := coords(m[1], m[2]); ok {
			return &Item{Name: name, Lat: lat, Lon: lon, Source: "link", Approx: true}, name
		}
	}
	return nil, name
}

func (h *Handler) resolve(ctx context.Context, link string) (*Item, string, error) {
	dead := fail(http.StatusBadGateway, "link_failed", "เปิดลิงก์นี้ไม่ได้ ตรวจว่าคัดลอกครบ แล้วลองใหม่")
	u, err := url.Parse(link)
	if err != nil {
		return nil, "", errBadLink
	}
	name := ""
	for range maxRedirects {
		if !allowed(u) {
			return nil, "", errBadLink
		}
		if strings.EqualFold(u.Host, "consent.google.com") { // the cookie page wraps the real address
			next, err := url.Parse(u.Query().Get("continue"))
			if err != nil || !allowed(next) {
				return nil, "", dead
			}
			u = next
		}
		it, n := parse(u)
		if it != nil {
			return it, "", nil
		}
		if n != "" {
			name = n
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
		if err != nil {
			return nil, "", errBadLink
		}
		req.Header.Set("User-Agent", userAgent)
		res, err := h.client.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return nil, "", ctx.Err()
			}
			return nil, "", dead
		}
		res.Body.Close()
		loc, err := res.Location()
		if err != nil { // no further redirect
			if name == "" && res.StatusCode >= 400 {
				return nil, "", dead
			}
			return nil, name, nil
		}
		u = loc
	}
	return nil, name, nil
}

// site looks through the places and shops already in the database.
func (h *Handler) site(ctx context.Context, q string) ([]Item, error) {
	if h.Pool == nil {
		return nil, nil
	}
	rows, err := h.Pool.Query(ctx, `
		SELECT COALESCE(name->>'th', ''), lat, lon FROM (
			SELECT name, lat, lon FROM places WHERE deleted_at IS NULL
			UNION ALL SELECT name, lat, lon FROM shops WHERE deleted_at IS NULL
		) x
		WHERE lat IS NOT NULL AND lon IS NOT NULL AND strpos(lower(concat_ws(' ', name->>'th', name->>'en', name->>'zh')), lower($1)) > 0
		ORDER BY 1 LIMIT 4`, q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []Item{}
	for rows.Next() {
		it := Item{Source: "site", Detail: "มีอยู่ในเว็บนี้แล้ว"}
		if err := rows.Scan(&it.Name, &it.Lat, &it.Lon); err != nil {
			return nil, err
		}
		items = append(items, it)
	}
	return items, rows.Err()
}

func hasThai(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool { return unicode.Is(unicode.Thai, r) })
}

// matches drops the far-fetched guesses the search service returns for names it does not know.
func matches(q, text string) bool {
	if !hasThai(q) {
		return true // results come back in Thai, so an English query cannot be compared
	}
	text = strings.ToLower(text)
	for _, word := range strings.Fields(strings.ToLower(q)) {
		if !strings.Contains(text, word) {
			return false
		}
	}
	return true
}

// osm asks OpenStreetMap's Nominatim, whose terms allow one request a second for the whole site.
func (h *Handler) osm(ctx context.Context, q string) ([]Item, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if wait := time.Second - time.Since(h.last); wait > 0 {
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	defer func() { h.last = time.Now() }()
	v := url.Values{
		"q": {q}, "format": {"jsonv2"}, "limit": {"8"}, "countrycodes": {"th"}, "accept-language": {"th"},
		"viewbox": {"102.6,16.4,104.2,14.7"}, // prefer the area around Mueang Tao
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, h.searchURL+"?"+v.Encode(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", userAgent)
	res, err := h.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, errors.New("place search: " + res.Status)
	}
	var raw []struct {
		Lat     string `json:"lat"`
		Lon     string `json:"lon"`
		Name    string `json:"name"`
		Display string `json:"display_name"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&raw); err != nil {
		return nil, err
	}
	items := []Item{}
	for _, x := range raw {
		lat, lon, ok := coords(x.Lat, x.Lon)
		if !ok || !matches(q, x.Display) {
			continue
		}
		if x.Name == "" {
			x.Name, _, _ = strings.Cut(x.Display, ",")
		}
		detail := strings.TrimSuffix(strings.TrimPrefix(x.Display, x.Name+", "), ", ประเทศไทย")
		items = append(items, Item{Name: x.Name, Detail: detail, Lat: lat, Lon: lon, Source: "osm"})
	}
	return items, nil
}
