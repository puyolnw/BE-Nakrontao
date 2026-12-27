package content

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

// I18n is a translated text: {"th": "...", "zh": "...", "en": "..."}. Thai is mandatory.
// Limits count characters, not bytes: one Thai character takes three bytes.
type I18n map[string]string

func (t I18n) check(field string, maxLen int, required bool) error {
	for k, v := range t {
		if k != "th" && k != "zh" && k != "en" {
			return fmt.Errorf("%s: unsupported language %q", field, k)
		}
		if utf8.RuneCountInString(v) > maxLen {
			return fmt.Errorf("%s.%s: too long (max %d characters)", field, k, maxLen)
		}
	}
	if required && strings.TrimSpace(t["th"]) == "" {
		return fmt.Errorf("%s.th is required", field)
	}
	return nil
}

// List is a string array that encodes nil as [] so NOT NULL array columns accept it.
type List []string

func (l List) MarshalJSON() ([]byte, error) {
	if l == nil {
		return []byte("[]"), nil
	}
	return json.Marshal([]string(l))
}

var codeRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,40}$`)

func checkURL(field, s string) error {
	if s == "" {
		return nil
	}
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http" && !strings.HasPrefix(s, "/uploads/")) {
		return fmt.Errorf("%s must be an http(s) URL", field)
	}
	return nil
}

func checkURLs(field string, list List) error {
	if len(list) > 30 {
		return fmt.Errorf("%s: too many items", field)
	}
	for _, s := range list {
		if err := checkURL(field, s); err != nil {
			return err
		}
	}
	return nil
}

func checkLen(field, s string, max int) error {
	if utf8.RuneCountInString(s) > max {
		return fmt.Errorf("%s: too long (max %d characters)", field, max)
	}
	return nil
}

func firstErr(errs ...error) error { return errors.Join(errs...) }

func oneOf(field, v string, allowed ...string) error {
	for _, a := range allowed {
		if v == a {
			return nil
		}
	}
	return fmt.Errorf("%s must be one of %s", field, strings.Join(allowed, ", "))
}

// checkStage accepts the reasons an item can be off the public site; "published" is a field of its own.
func checkStage(v string) error { return oneOf("stage", v, "draft", "review", "hidden", "ended") }

type Knowledge struct {
	DocCode   string     `json:"doc_code"`
	Category  string     `json:"category"`
	Kind      string     `json:"kind"`
	Title     I18n       `json:"title"`
	Body      I18n       `json:"body"`
	Source    string     `json:"source"`
	Informant string     `json:"informant"`
	Reviewer  string     `json:"reviewer"`
	Status    string     `json:"status"`
	CoverURL  string     `json:"cover_url"`
	Images    List       `json:"images"`
	VideoURL  string     `json:"video_url"`
	VideoZH   string     `json:"video_url_zh"`
	VideoEN   string     `json:"video_url_en"`
	Sort      int        `json:"sort"`
	PublishAt *time.Time `json:"publish_at"`
}

func (k Knowledge) Validate() error {
	if !codeRe.MatchString(k.DocCode) {
		return errors.New("doc_code must be 1-40 letters, digits, - or _")
	}
	return firstErr(
		oneOf("kind", k.Kind, "article", "history", "belief", "ritual", "practice", "community"),
		oneOf("status", k.Status, "draft", "review", "published", "hidden", "ended"),
		k.Title.check("title", 300, true), k.Body.check("body", 60_000, true),
		checkLen("category", k.Category, 100), checkLen("source", k.Source, 2000),
		checkLen("informant", k.Informant, 300), checkLen("reviewer", k.Reviewer, 300),
		checkURL("cover_url", k.CoverURL), checkURLs("images", k.Images), checkURL("video_url", k.VideoURL),
		checkURL("video_url_zh", k.VideoZH), checkURL("video_url_en", k.VideoEN),
	)
}

type Place struct {
	Code         string     `json:"code"`
	Category     string     `json:"category"`
	Name         I18n       `json:"name"`
	Description  I18n       `json:"description"`
	Lat          float64    `json:"lat"`
	Lon          float64    `json:"lon"`
	OpenHours    I18n       `json:"open_hours"`
	VisitMinutes int        `json:"visit_minutes"`
	Fee          I18n       `json:"fee"`
	Contact      I18n       `json:"contact"`
	Tags         List       `json:"tags"`
	Images       List       `json:"images"`
	Source       string     `json:"source"`
	Published    bool       `json:"published"`
	Stage        string     `json:"stage"`
	PublishAt    *time.Time `json:"publish_at"`
}

func (p Place) Validate() error {
	if !codeRe.MatchString(p.Code) {
		return errors.New("code must be 1-40 letters, digits, - or _")
	}
	if p.Lat < -90 || p.Lat > 90 || p.Lon < -180 || p.Lon > 180 {
		return errors.New("lat/lon out of range")
	}
	if p.VisitMinutes <= 0 || p.VisitMinutes > 600 {
		return errors.New("visit_minutes must be 1-600")
	}
	if len(p.Tags) > 20 {
		return errors.New("too many tags")
	}
	return firstErr(
		checkStage(p.Stage), oneOf("category", p.Category, "sacred", "culture", "history", "community", "food", "stay"),
		p.Name.check("name", 200, true), p.Description.check("description", 20_000, false),
		p.OpenHours.check("open_hours", 200, false), p.Fee.check("fee", 200, false), p.Contact.check("contact", 300, false),
		checkURLs("images", p.Images), checkLen("source", p.Source, 2000),
	)
}

type Route struct {
	Name        I18n       `json:"name"`
	Description I18n       `json:"description"`
	PlaceIDs    []int64    `json:"place_ids"`
	Minutes     int        `json:"minutes"`
	Published   bool       `json:"published"`
	Stage       string     `json:"stage"`
	PublishAt   *time.Time `json:"publish_at"`
}

func (r Route) Validate() error {
	if len(r.PlaceIDs) < 1 || len(r.PlaceIDs) > 30 {
		return errors.New("route needs 1-30 places")
	}
	if r.Minutes <= 0 || r.Minutes > 24*60 {
		return errors.New("minutes must be 1-1440")
	}
	return firstErr(checkStage(r.Stage), r.Name.check("name", 200, true), r.Description.check("description", 5000, false))
}

type Event struct {
	Title       I18n       `json:"title"`
	Description I18n       `json:"description"`
	Preparation I18n       `json:"preparation"`
	StartsAt    time.Time  `json:"starts_at"`
	EndsAt      time.Time  `json:"ends_at"`
	DateStatus  string     `json:"date_status"`
	AllDay      bool       `json:"all_day"`
	Cancelled   bool       `json:"cancelled"`
	Lunar       I18n       `json:"lunar"`
	PlaceID     *int64     `json:"place_id"`
	CoverURL    string     `json:"cover_url"`
	Contact     I18n       `json:"contact"`
	Source      string     `json:"source"`
	Published   bool       `json:"published"`
	Stage       string     `json:"stage"`
	PublishAt   *time.Time `json:"publish_at"`
}

func (e Event) Validate() error {
	if e.StartsAt.IsZero() || e.EndsAt.Before(e.StartsAt) {
		return errors.New("ends_at must be after starts_at")
	}
	// A Buddhist-era year (2570) typed as is would land five centuries ahead.
	if e.StartsAt.Year() < 2000 || e.EndsAt.Year() > 2200 {
		return errors.New("event year out of range")
	}
	return firstErr(
		checkStage(e.Stage), e.Title.check("title", 300, true), e.Description.check("description", 20_000, false),
		oneOf("date_status", e.DateStatus, "confirmed", "estimated", "pending"), e.Lunar.check("lunar", 200, false),
		e.Preparation.check("preparation", 20_000, false),
		e.Contact.check("contact", 300, false), checkLen("source", e.Source, 2000), checkURL("cover_url", e.CoverURL),
	)
}

type Shop struct {
	Name        I18n       `json:"name"`
	Kind        string     `json:"kind"`
	Products    I18n       `json:"products"`
	Description I18n       `json:"description"`
	Lat         *float64   `json:"lat"`
	Lon         *float64   `json:"lon"`
	Contact     I18n       `json:"contact"`
	Link        string     `json:"link"`
	Images      List       `json:"images"`
	Published   bool       `json:"published"`
	Stage       string     `json:"stage"`
	PriceFrom   *int       `json:"price_from"`
	PriceTo     *int       `json:"price_to"`
	PriceUnit   I18n       `json:"price_unit"`
	HowToBuy    I18n       `json:"how_to_buy"`
	Story       I18n       `json:"story"`
	Ships       bool       `json:"ships"`
	Sellers     Sellers    `json:"sellers"`
	PublishAt   *time.Time `json:"publish_at"`
}

// Seller is one household or shop that sells a product. Only people who agreed to be
// published may be entered: everything here is shown on the public site.
type Seller struct {
	Name    string   `json:"name"`
	Village string   `json:"village"`
	Phone   string   `json:"phone"`
	Line    string   `json:"line"`
	Wechat  string   `json:"wechat"`
	Hours   I18n     `json:"hours"`
	Lat     *float64 `json:"lat"`
	Lon     *float64 `json:"lon"`
	Note    I18n     `json:"note"`
}

// Sellers encodes nil as [] so the NOT NULL jsonb column accepts it.
type Sellers []Seller

func (l Sellers) MarshalJSON() ([]byte, error) {
	if l == nil {
		return []byte("[]"), nil
	}
	return json.Marshal([]Seller(l))
}

func (v Seller) validate(i int) error {
	f := fmt.Sprintf("sellers[%d]", i)
	if strings.TrimSpace(v.Name) == "" {
		return fmt.Errorf("%s.name is required", f)
	}
	if (v.Lat == nil) != (v.Lon == nil) {
		return fmt.Errorf("%s: lat and lon go together", f)
	}
	if v.Lat != nil && (*v.Lat < -90 || *v.Lat > 90 || *v.Lon < -180 || *v.Lon > 180) {
		return fmt.Errorf("%s: lat/lon out of range", f)
	}
	return firstErr(
		checkLen(f+".name", v.Name, 200), checkLen(f+".village", v.Village, 100),
		checkLen(f+".phone", v.Phone, 40), checkLen(f+".line", v.Line, 100),
		checkLen(f+".wechat", v.Wechat, 100), v.Hours.check(f+".hours", 200, false),
		v.Note.check(f+".note", 1000, false),
	)
}

func (s Shop) Validate() error {
	errs := []error{
		checkStage(s.Stage), oneOf("kind", s.Kind, "shop", "food", "stay", "product"),
		s.Name.check("name", 200, true), s.Products.check("products", 5000, false),
		s.Description.check("description", 10_000, false), s.Contact.check("contact", 300, false),
		checkURL("link", s.Link), checkURLs("images", s.Images),
		s.PriceUnit.check("price_unit", 60, false), s.HowToBuy.check("how_to_buy", 3000, false),
		s.Story.check("story", 10_000, false),
	}
	if (s.Lat == nil) != (s.Lon == nil) {
		errs = append(errs, errors.New("lat and lon go together"))
	} else if s.Lat != nil && (*s.Lat < -90 || *s.Lat > 90 || *s.Lon < -180 || *s.Lon > 180) {
		errs = append(errs, errors.New("lat/lon out of range"))
	}
	if (s.PriceFrom != nil && *s.PriceFrom < 0) || (s.PriceTo != nil && *s.PriceTo < 0) {
		errs = append(errs, errors.New("price must not be negative"))
	}
	if s.PriceFrom != nil && s.PriceTo != nil && *s.PriceTo < *s.PriceFrom {
		errs = append(errs, errors.New("price_to must be at least price_from"))
	}
	if len(s.Sellers) > 50 {
		errs = append(errs, errors.New("sellers: too many items"))
	}
	for i, v := range s.Sellers {
		errs = append(errs, v.validate(i))
	}
	return firstErr(errs...)
}

type News struct {
	Title       I18n       `json:"title"`
	Body        I18n       `json:"body"`
	CoverURL    string     `json:"cover_url"`
	Images      List       `json:"images"`
	VideoURL    string     `json:"video_url"`
	VideoZH     string     `json:"video_url_zh"`
	VideoEN     string     `json:"video_url_en"`
	IsBanner    bool       `json:"is_banner"`
	Published   bool       `json:"published"`
	Stage       string     `json:"stage"`
	PublishedAt *time.Time `json:"published_at"`
}

func (n News) Validate() error {
	if n.Published && n.PublishedAt == nil {
		return errors.New("published_at is required")
	}
	return firstErr(checkStage(n.Stage), n.Title.check("title", 300, true), n.Body.check("body", 60_000, false),
		checkURL("cover_url", n.CoverURL), checkURLs("images", n.Images), checkURL("video_url", n.VideoURL),
		checkURL("video_url_zh", n.VideoZH), checkURL("video_url_en", n.VideoEN))
}

type FAQ struct {
	Category  string     `json:"category"`
	Question  I18n       `json:"question"`
	Answer    I18n       `json:"answer"`
	DocCode   string     `json:"doc_code"`
	Reviewer  string     `json:"reviewer"`
	Published bool       `json:"published"`
	Stage     string     `json:"stage"`
	PublishAt *time.Time `json:"publish_at"`
}

func (f FAQ) Validate() error {
	return firstErr(checkStage(f.Stage), f.Question.check("question", 1000, true), f.Answer.check("answer", 10_000, true),
		checkLen("category", f.Category, 100), checkLen("doc_code", f.DocCode, 40), checkLen("reviewer", f.Reviewer, 300))
}
