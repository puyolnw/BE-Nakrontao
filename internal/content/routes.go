package content

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/reclover/sinakhontao/internal/httpx"
)

func search(param string, cols ...string) Filter {
	return func(r *http.Request) (string, []any) {
		q := strings.TrimSpace(strings.ToValidUTF8(strings.ReplaceAll(r.URL.Query().Get("q"), "\x00", ""), ""))
		if rs := []rune(q); len(rs) > 100 {
			q = string(rs[:100])
		}
		cat := r.URL.Query().Get(param)
		var conds []string
		var args []any
		if q != "" {
			args = append(args, "%"+likeEscaper.Replace(q)+"%")
			var or []string
			for _, c := range cols {
				or = append(or, searchable(c)+" ILIKE $1")
			}
			conds = append(conds, "("+strings.Join(or, " OR ")+")")
		}
		if cat != "" && param != "" && len(cat) <= 40 {
			args = append(args, cat)
			conds = append(conds, param+" = $"+itoa(len(args)))
		}
		return strings.Join(conds, " AND "), args
	}
}

// translated lists the JSON columns holding {th, zh, en} text.
var translated = map[string]bool{"title": true, "body": true, "name": true, "description": true, "products": true, "question": true, "answer": true}

// searchable is what the reader sees in a column: the words of each language, without the JSON
// keys and HTML tags around them.
func searchable(col string) string {
	if !translated[col] {
		return col
	}
	return "regexp_replace(concat_ws(' ', " + col + "->>'th', " + col + "->>'zh', " + col + "->>'en'), '<[^>]*>', ' ', 'g')"
}

// likeEscaper stops user input from acting as ILIKE wildcards (expensive full scans, data probing).
var likeEscaper = strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`)

func itoa(i int) string { return string(rune('0' + i)) }

var eventText = search("", "title", "description", "source")

// eventFilter combines the text search with a date range (from, to) and when=upcoming|past.
func eventFilter(r *http.Request) (string, []any) {
	var conds []string
	cond, args := eventText(r)
	if cond != "" {
		conds = append(conds, cond)
	}
	add := func(c string, t time.Time) {
		args = append(args, t)
		conds = append(conds, c+" $"+itoa(len(args)))
	}
	from, err1 := time.ParseInLocation("2006-01-02", r.URL.Query().Get("from"), httpx.Bangkok)
	to, err2 := time.ParseInLocation("2006-01-02", r.URL.Query().Get("to"), httpx.Bangkok)
	if err1 == nil {
		add("ends_at >=", from)
	}
	if err1 == nil && err2 == nil {
		add("starts_at <", to.AddDate(0, 0, 1))
	}
	switch r.URL.Query().Get("when") {
	case "upcoming":
		conds = append(conds, "ends_at >= now()")
	case "past":
		conds = append(conds, "ends_at < now()")
	}
	return strings.Join(conds, " AND "), args
}

// Register mounts every CMS resource. reindex is called after a change to anything the assistant answers from.
func Register(mux *http.ServeMux, db *pgxpool.Pool, editor func(http.Handler) http.Handler, reindex func(context.Context)) {
	onKB := func(ctx context.Context, _ int64) { reindex(ctx) }

	(&Resource[Knowledge]{DB: db, Name: "knowledge", Table: "knowledge",
		Stage: "status", Texts: []string{"title", "body"}, MainText: "body",
		SetPublished: "status = CASE WHEN $2 THEN 'published' ELSE 'hidden' END, publish_at = CASE WHEN $2 AND publish_at > now() THEN NULL ELSE publish_at END",
		Columns:      []string{"doc_code", "category", "kind", "title", "body", "source", "informant", "reviewer", "status", "cover_url", "images", "video_url", "video_url_zh", "video_url_en", "sort", "publish_at"},
		PublicCond:   "status = 'published' AND (publish_at IS NULL OR publish_at <= now())",
		ScheduleCond: "status = 'published' AND publish_at IS NOT NULL AND publish_at > now()",
		Order:        "sort, id", HasUpdated: true,
		Filter: search("kind", "doc_code", "title", "body"), OnChange: onKB}).Mount(mux, "knowledge", editor)

	(&Resource[Place]{DB: db, Name: "place", Table: "places",
		Stage: "stage", Texts: []string{"name", "description", "open_hours", "fee", "contact"}, MainText: "description",
		SetPublished: "published = $2, stage = CASE WHEN $2 THEN stage ELSE 'hidden' END, publish_at = CASE WHEN $2 AND publish_at > now() THEN NULL ELSE publish_at END",
		Columns:      []string{"code", "category", "name", "description", "lat", "lon", "open_hours", "visit_minutes", "fee", "contact", "tags", "images", "source", "published", "stage", "publish_at"},
		PublicCond:   "published AND (publish_at IS NULL OR publish_at <= now())",
		ScheduleCond: "published AND publish_at IS NOT NULL AND publish_at > now()",
		Order:        "id", HasUpdated: true,
		Filter: search("category", "code", "name", "description"), OnChange: onKB}).Mount(mux, "places", editor)

	(&Resource[Route]{DB: db, Name: "route", Table: "routes",
		Stage: "stage", Texts: []string{"name", "description"}, MainText: "description",
		SetPublished: "published = $2, stage = CASE WHEN $2 THEN stage ELSE 'hidden' END, publish_at = CASE WHEN $2 AND publish_at > now() THEN NULL ELSE publish_at END",
		Columns:      []string{"name", "description", "place_ids", "minutes", "published", "stage", "publish_at"},
		PublicCond:   "published AND (publish_at IS NULL OR publish_at <= now())",
		ScheduleCond: "published AND publish_at IS NOT NULL AND publish_at > now()",
		Order:        "id", HasUpdated: true,
		Filter: search("", "name", "description")}).Mount(mux, "routes", editor)

	(&Resource[Event]{DB: db, Name: "event", Table: "events",
		Stage: "stage", EndedCond: "ends_at < now()", Texts: []string{"title", "description", "preparation", "lunar", "contact"}, MainText: "description",
		SetPublished: "published = $2, stage = CASE WHEN $2 THEN stage ELSE 'hidden' END, publish_at = CASE WHEN $2 AND publish_at > now() THEN NULL ELSE publish_at END",
		Columns:      []string{"title", "description", "preparation", "starts_at", "ends_at", "date_status", "all_day", "cancelled", "lunar", "place_id", "cover_url", "contact", "source", "published", "stage", "publish_at"},
		PublicCond:   "published AND (publish_at IS NULL OR publish_at <= now())",
		ScheduleCond: "published AND publish_at IS NOT NULL AND publish_at > now()",
		Order:        "starts_at", HasUpdated: true, Filter: eventFilter, OnChange: onKB}).Mount(mux, "events", editor)

	(&Resource[Shop]{DB: db, Name: "shop", Table: "shops",
		Stage: "stage", Texts: []string{"name", "products", "description", "contact", "price_unit", "how_to_buy", "story", "sellers"}, MainText: "description",
		SetPublished: "published = $2, stage = CASE WHEN $2 THEN stage ELSE 'hidden' END, publish_at = CASE WHEN $2 AND publish_at > now() THEN NULL ELSE publish_at END",
		Columns:      []string{"name", "kind", "products", "description", "lat", "lon", "contact", "link", "images", "published", "stage", "price_from", "price_to", "price_unit", "how_to_buy", "story", "ships", "sellers", "publish_at"},
		PublicCond:   "published AND (publish_at IS NULL OR publish_at <= now())",
		ScheduleCond: "published AND publish_at IS NOT NULL AND publish_at > now()",
		Order:        "id", HasUpdated: true,
		Filter: search("kind", "name", "products"), OnChange: onKB}).Mount(mux, "shops", editor)

	(&Resource[News]{DB: db, Name: "news", Table: "news",
		Stage: "stage", Texts: []string{"title", "body"}, MainText: "body",
		SetPublished: "published = $2, stage = CASE WHEN $2 THEN stage ELSE 'hidden' END, published_at = CASE WHEN $2 AND (published_at IS NULL OR published_at > now()) THEN now() ELSE published_at END",
		Columns:      []string{"title", "body", "cover_url", "images", "video_url", "video_url_zh", "video_url_en", "is_banner", "published", "stage", "published_at"},
		PublicCond:   "published AND published_at <= now()",
		ScheduleCond: "published AND published_at > now()",
		Order:        "published_at DESC NULLS FIRST, id DESC", HasUpdated: true,
		Filter: search("", "title", "body")}).Mount(mux, "news", editor)

	(&Resource[FAQ]{DB: db, Name: "faq", Table: "faq",
		Stage: "stage", Texts: []string{"question", "answer"}, MainText: "answer",
		SetPublished: "published = $2, stage = CASE WHEN $2 THEN stage ELSE 'hidden' END, publish_at = CASE WHEN $2 AND publish_at > now() THEN NULL ELSE publish_at END",
		Columns:      []string{"category", "question", "answer", "doc_code", "reviewer", "published", "stage", "publish_at"},
		PublicCond:   "published AND (publish_at IS NULL OR publish_at <= now())",
		ScheduleCond: "published AND publish_at IS NOT NULL AND publish_at > now()",
		Order:        "category, id", HasUpdated: true,
		Filter: search("category", "doc_code", "question", "answer"), OnChange: onKB}).Mount(mux, "faq", editor)
}
