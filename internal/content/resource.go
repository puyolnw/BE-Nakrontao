// Package content serves the CMS entities (places, knowledge, events, shops, news, routes, faq).
//
// Each entity is a Go struct with a Validate method. Writes are decoded strictly into that struct,
// validated, re-marshalled and inserted with jsonb_populate_record, so only whitelisted columns can
// ever be written and SQL stays generic.
package content

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/reclover/sinakhontao/internal/auth"
	"github.com/reclover/sinakhontao/internal/httpx"
)

type Validator interface{ Validate() error }

// Filter turns query parameters into an extra SQL condition. Placeholders start at $1.
type Filter func(r *http.Request) (cond string, args []any)

type Resource[T Validator] struct {
	DB           *pgxpool.Pool
	Name         string   // audit entity name
	Table        string   // trusted constant
	Columns      []string // writable columns, trusted constants
	PublicCond   string   // condition for public listing
	ScheduleCond string   // condition for scheduled (future publish) listing
	// Stage is the SQL for why an item is not public: draft, review, hidden or ended.
	Stage string
	// EndedCond marks a public item whose time is over; it stays on the site.
	EndedCond string
	// Texts are the translated columns; MainText is the one an item should not be without.
	Texts      []string
	MainText   string
	Order      string
	HasUpdated bool
	// SetPublished is the SET clause that shows ($2 = true) or hides an item without touching its text.
	SetPublished string
	Filter       Filter
	OnChange     func(ctx context.Context, id int64) // e.g. re-index RAG
}

func (res *Resource[T]) cols() string { return strings.Join(res.Columns, ", ") }

// source is what a read selects from: the public site sees only id, the writable columns and
// updated_at, so a column added to the table later is never exposed by accident.
func (res *Resource[T]) source(public bool) string {
	if !public {
		return res.Table
	}
	cols := "id, " + res.cols()
	if res.HasUpdated {
		cols += ", updated_at"
	}
	return fmt.Sprintf("(SELECT %s FROM %s WHERE deleted_at IS NULL)", cols, res.Table)
}

// stateExpr is the one state of an item that the back office shows, filters and counts by.
func (res *Resource[T]) stateExpr() string {
	ended := ""
	if res.EndedCond != "" {
		ended = fmt.Sprintf("WHEN (%s) AND (%s) THEN 'ended' ", res.PublicCond, res.EndedCond)
	}
	return fmt.Sprintf("(CASE WHEN (%s) THEN 'scheduled' %sWHEN (%s) THEN 'published' ELSE %s END)", res.ScheduleCond, ended, res.PublicCond, res.Stage)
}

// lackingExpr is true for an item with a Thai text that has no Chinese or English version, or with
// no main text at all.
func (res *Resource[T]) lackingExpr() string {
	gap := func(col string) string {
		return fmt.Sprintf(`(coalesce(btrim(%[1]s->>'th'),'') <> '' AND (coalesce(btrim(%[1]s->>'zh'),'') = '' OR coalesce(btrim(%[1]s->>'en'),'') = ''))`, col)
	}
	var or []string
	for _, c := range res.Texts {
		if c == "sellers" {
			or = append(or, fmt.Sprintf("EXISTS (SELECT 1 FROM jsonb_array_elements(sellers) v WHERE %s OR %s)", gap("(v->'note')"), gap("(v->'hours')")))
			continue
		}
		or = append(or, gap(c))
	}
	if res.MainText != "" {
		or = append(or, fmt.Sprintf("coalesce(btrim(%s->>'th'),'') = ''", res.MainText))
	}
	return "(" + strings.Join(or, " OR ") + ")"
}

func (res *Resource[T]) list(w http.ResponseWriter, r *http.Request, public bool) error {
	status := strings.TrimSpace(r.URL.Query().Get("status"))
	baseConds := []string{"TRUE"}
	if !public {
		baseConds = []string{"deleted_at IS NULL"}
	}
	var args []any
	if public && res.PublicCond != "" {
		baseConds = append(baseConds, res.PublicCond)
	}
	if res.Filter != nil {
		if c, a := res.Filter(r); c != "" {
			// Renumber placeholders: filters are written from $1.
			for i := len(a); i >= 1; i-- {
				c = strings.ReplaceAll(c, fmt.Sprintf("$%d", i), fmt.Sprintf("$%d", len(args)+i))
			}
			baseConds = append(baseConds, c)
			args = append(args, a...)
		}
	}

	pageStr := strings.TrimSpace(r.URL.Query().Get("page"))
	if pageStr == "" {
		// Backward-compatible plain array response for public pages and legacy callers.
		q := fmt.Sprintf(`SELECT coalesce(jsonb_agg(to_jsonb(t) ORDER BY %s), '[]') FROM (SELECT * FROM %s x WHERE %s ORDER BY %s LIMIT 500) t`,
			res.Order, res.source(public), strings.Join(baseConds, " AND "), res.Order)
		var out json.RawMessage
		if err := res.DB.QueryRow(r.Context(), q, args...).Scan(&out); err != nil {
			return err
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, err := w.Write(out)
		return err
	}

	page, err := strconv.Atoi(pageStr)
	if err != nil || page < 1 {
		page = 1
	}
	limit := 20
	if l, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && l >= 1 {
		if l > 100 {
			l = 100
		}
		limit = l
	}

	// Filter-only conditions (without deleted_at), so the counts cover every tab, trash included.
	filterWhere := "TRUE"
	if res.Filter != nil {
		if c, _ := res.Filter(r); c != "" {
			filterWhere = c
		}
	}
	state, lacking := res.stateExpr(), res.lackingExpr()
	counts := map[string]int{}
	if !public && res.PublicCond != "" {
		rows, err := res.DB.Query(r.Context(), fmt.Sprintf(`SELECT s, count(*)::int, count(*) FILTER (WHERE l)::int FROM (
			SELECT CASE WHEN deleted_at IS NOT NULL THEN 'trash' ELSE %s END AS s, %s AS l FROM %s x WHERE %s) t GROUP BY s`,
			state, lacking, res.source(public), filterWhere), args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var s string
			var n, l int
			if err := rows.Scan(&s, &n, &l); err != nil {
				return err
			}
			counts[s] = n
			if s != "trash" {
				counts["incomplete"] += l
			}
		}
		if err := rows.Err(); err != nil {
			return err
		}
	}

	conds := baseConds
	if !public && res.PublicCond != "" {
		switch status {
		case "trash":
			conds = []string{"deleted_at IS NOT NULL", filterWhere}
		case "incomplete":
			conds = append(conds, lacking)
		case "draft", "review", "published", "scheduled", "hidden", "ended":
			conds = append(conds, fmt.Sprintf("(%s) = '%s'", state, status))
		}
	}
	where := strings.Join(conds, " AND ")

	var total int
	if err := res.DB.QueryRow(r.Context(), fmt.Sprintf(`SELECT count(*)::int FROM %s x WHERE %s`, res.source(public), where), args...).Scan(&total); err != nil {
		return err
	}
	pages := (total + limit - 1) / limit
	if pages < 1 {
		pages = 1
	}
	if page > pages {
		page = pages
	}
	offset := (page - 1) * limit

	itemArgs := append(append([]any{}, args...), limit, offset)
	fields := "*"
	if !public && res.PublicCond != "" {
		fields = "*, " + state + " AS state"
	}
	limPH := len(args) + 1
	offPH := len(args) + 2
	itemsQ := fmt.Sprintf(`SELECT coalesce(jsonb_agg(to_jsonb(t) ORDER BY %s), '[]') FROM (SELECT %s FROM %s x WHERE %s ORDER BY %s LIMIT $%d OFFSET $%d) t`,
		res.Order, fields, res.source(public), where, res.Order, limPH, offPH)
	var items json.RawMessage
	if err := res.DB.QueryRow(r.Context(), itemsQ, itemArgs...).Scan(&items); err != nil {
		return err
	}

	return httpx.JSON(w, http.StatusOK, map[string]any{
		"items":  items,
		"total":  total,
		"page":   page,
		"limit":  limit,
		"pages":  pages,
		"counts": counts,
	})
}

func (res *Resource[T]) get(w http.ResponseWriter, r *http.Request, public bool) error {
	id, err := httpx.PathID(r)
	if err != nil {
		return err
	}
	cond := "TRUE"
	if public && res.PublicCond != "" {
		cond = res.PublicCond
	}
	var out json.RawMessage
	err = res.DB.QueryRow(r.Context(), fmt.Sprintf(`SELECT to_jsonb(t) FROM %s t WHERE id=$1 AND %s`, res.source(public), cond), id).Scan(&out)
	if errors.Is(err, pgx.ErrNoRows) {
		return httpx.NotFound()
	}
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, err = w.Write(out)
	return err
}

func (res *Resource[T]) decode(w http.ResponseWriter, r *http.Request) ([]byte, error) {
	var v T
	if err := httpx.Decode(w, r, &v); err != nil {
		return nil, err
	}
	if err := v.Validate(); err != nil {
		return nil, httpx.BadRequest(err.Error())
	}
	return json.Marshal(v)
}

func (res *Resource[T]) create(w http.ResponseWriter, r *http.Request) error {
	body, err := res.decode(w, r)
	if err != nil {
		return err
	}
	var id int64
	q := fmt.Sprintf(`INSERT INTO %[1]s (%[2]s) SELECT %[2]s FROM jsonb_populate_record(NULL::%[1]s, $1) RETURNING id`, res.Table, res.cols())
	if err := res.DB.QueryRow(r.Context(), q, body).Scan(&id); err != nil {
		return mapPgError(err)
	}
	res.changed(r, "create", id)
	return httpx.JSON(w, http.StatusCreated, map[string]int64{"id": id})
}

func (res *Resource[T]) update(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathID(r)
	if err != nil {
		return err
	}
	body, err := res.decode(w, r)
	if err != nil {
		return err
	}
	set := fmt.Sprintf(`(%[1]s) = (SELECT %[1]s FROM jsonb_populate_record(NULL::%[2]s, $2))`, res.cols(), res.Table)
	if res.HasUpdated {
		set += ", updated_at = now()"
	}
	// ?rev= is the updated_at the editor started from: a save must not wipe out somebody else's newer edit.
	cond, args := "id=$1 AND deleted_at IS NULL", []any{id, body}
	if rev := r.URL.Query().Get("rev"); rev != "" && res.HasUpdated {
		at, err := time.Parse(time.RFC3339Nano, rev)
		if err != nil {
			return httpx.BadRequest("invalid rev")
		}
		cond += " AND updated_at = $3"
		args = append(args, at)
	}
	stamp := "now()"
	if res.HasUpdated {
		stamp = "updated_at"
	}
	var at time.Time
	var fields []string
	err = res.DB.QueryRow(r.Context(), fmt.Sprintf(`WITH old AS (SELECT to_jsonb(o) AS j FROM %[1]s o WHERE o.id=$1)
		UPDATE %[1]s SET %[2]s WHERE %[3]s RETURNING %[4]s, ARRAY(SELECT e.key FROM old, jsonb_each(old.j) e
			WHERE e.value IS DISTINCT FROM to_jsonb(%[1]s) -> e.key AND e.key <> 'updated_at' ORDER BY e.key)`, res.Table, set, cond, stamp), args...).Scan(&at, &fields)
	if errors.Is(err, pgx.ErrNoRows) {
		return res.whyNot(r, id)
	}
	if err != nil {
		return mapPgError(err)
	}
	res.changed(r, "update", id, fields...)
	return httpx.JSON(w, http.StatusOK, map[string]any{"ok": true, "updated_at": at})
}

// whyNot explains an update that matched no row.
func (res *Resource[T]) whyNot(r *http.Request, id int64) error {
	var trashed bool
	err := res.DB.QueryRow(r.Context(), fmt.Sprintf(`SELECT deleted_at IS NOT NULL FROM %s WHERE id=$1`, res.Table), id).Scan(&trashed)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return httpx.NotFound()
	case err != nil:
		return err
	case trashed:
		return httpx.Conflict("in_trash", "item is in the trash")
	}
	return httpx.Conflict("changed", "item was changed by someone else")
}

// publish shows or hides an item. It changes only the visibility, so a list that has been open
// for a while cannot put old text back.
func (res *Resource[T]) publish(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathID(r)
	if err != nil {
		return err
	}
	var in struct {
		Published bool `json:"published"`
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	set := res.SetPublished
	if res.HasUpdated {
		set += ", updated_at = now()"
	}
	tag, err := res.DB.Exec(r.Context(), fmt.Sprintf(`UPDATE %s SET %s WHERE id=$1 AND deleted_at IS NULL`, res.Table, set), id, in.Published)
	if err != nil {
		return mapPgError(err)
	}
	if tag.RowsAffected() == 0 {
		return res.whyNot(r, id)
	}
	action := "hide"
	if in.Published {
		action = "publish"
	}
	res.changed(r, action, id)
	return httpx.JSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (res *Resource[T]) delete(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathID(r)
	if err != nil {
		return err
	}
	permanent := r.URL.Query().Get("permanent") == "true" || r.URL.Query().Get("permanent") == "1"
	var q, action string
	if permanent {
		q = fmt.Sprintf(`DELETE FROM %s WHERE id=$1 AND deleted_at IS NOT NULL`, res.Table)
		action = "delete"
	} else {
		q = fmt.Sprintf(`UPDATE %s SET deleted_at = now() WHERE id=$1 AND deleted_at IS NULL`, res.Table)
		action = "trash"
	}
	name := res.nameOf(r, id) // before a permanent delete takes it away
	tag, err := res.DB.Exec(r.Context(), q, id)
	if err != nil {
		return mapPgError(err)
	}
	if tag.RowsAffected() == 0 {
		return httpx.NotFound()
	}
	res.changedNamed(r, action, id, name)
	return httpx.JSON(w, http.StatusOK, map[string]any{"ok": true, "permanent": permanent})
}

func (res *Resource[T]) restore(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathID(r)
	if err != nil {
		return err
	}
	tag, err := res.DB.Exec(r.Context(), fmt.Sprintf(`UPDATE %s SET deleted_at = NULL WHERE id=$1 AND deleted_at IS NOT NULL`, res.Table), id)
	if err != nil {
		return mapPgError(err)
	}
	if tag.RowsAffected() == 0 {
		return httpx.NotFound()
	}
	res.changed(r, "restore", id)
	return httpx.JSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// nameOf is the item's Thai title, for the edit history.
func (res *Resource[T]) nameOf(r *http.Request, id int64) (name string) {
	res.DB.QueryRow(r.Context(), fmt.Sprintf(`SELECT left(coalesce(j->'title'->>'th', j->'name'->>'th', j->'question'->>'th', ''), 120)
		FROM (SELECT to_jsonb(t) AS j FROM %s t WHERE t.id=$1) x`, res.Table), id).Scan(&name)
	return name
}

func (res *Resource[T]) changed(r *http.Request, action string, id int64, fields ...string) {
	res.changedNamed(r, action, id, res.nameOf(r, id), fields...)
}

func (res *Resource[T]) changedNamed(r *http.Request, action string, id int64, name string, fields ...string) {
	if u := auth.FromContext(r.Context()); u != nil {
		detail := map[string]any{"name": name}
		if len(fields) > 0 {
			detail["fields"] = fields
		}
		auth.Audit(r.Context(), res.DB, u.ID, action, res.Name, id, detail)
	}
	if res.OnChange != nil {
		res.OnChange(r.Context(), id)
	}
}

func mapPgError(err error) error {
	s := err.Error()
	switch {
	case strings.Contains(s, "SQLSTATE 23505"):
		return &httpx.Error{Status: http.StatusConflict, Code: "conflict", Message: "duplicate code"}
	case strings.Contains(s, "SQLSTATE 23514"), strings.Contains(s, "SQLSTATE 23503"):
		return httpx.BadRequest("value violates a constraint")
	case strings.Contains(s, "SQLSTATE 23502"):
		return httpx.BadRequest("a required field is missing")
	}
	return err
}

// Mount registers public read routes under /api/v1/<path> and admin CRUD under /api/v1/admin/<path>.
func (res *Resource[T]) Mount(mux *http.ServeMux, path string, admin func(http.Handler) http.Handler) {
	mux.Handle("GET /api/v1/"+path, httpx.Wrap(func(w http.ResponseWriter, r *http.Request) error { return res.list(w, r, true) }))
	mux.Handle("GET /api/v1/"+path+"/{id}", httpx.Wrap(func(w http.ResponseWriter, r *http.Request) error { return res.get(w, r, true) }))
	mux.Handle("GET /api/v1/admin/"+path, admin(httpx.Wrap(func(w http.ResponseWriter, r *http.Request) error { return res.list(w, r, false) })))
	mux.Handle("GET /api/v1/admin/"+path+"/{id}", admin(httpx.Wrap(func(w http.ResponseWriter, r *http.Request) error { return res.get(w, r, false) })))
	mux.Handle("POST /api/v1/admin/"+path, admin(httpx.Wrap(res.create)))
	mux.Handle("PUT /api/v1/admin/"+path+"/{id}", admin(httpx.Wrap(res.update)))
	mux.Handle("PUT /api/v1/admin/"+path+"/{id}/published", admin(httpx.Wrap(res.publish)))
	mux.Handle("DELETE /api/v1/admin/"+path+"/{id}", admin(httpx.Wrap(res.delete)))
	mux.Handle("POST /api/v1/admin/"+path+"/{id}/restore", admin(httpx.Wrap(res.restore)))
}
