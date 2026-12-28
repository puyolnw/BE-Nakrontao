package insights

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/reclover/sinakhontao/internal/auth"
	"github.com/reclover/sinakhontao/internal/httpx"
	"github.com/reclover/sinakhontao/internal/rag"
)

type Handler struct {
	DB    *pgxpool.Pool
	Salt  string
	Track *httpx.Limiter
	Votes *httpx.Limiter
	// IsPage tells real pages from mistyped addresses, which are not counted as views.
	IsPage func(string) bool
	// Survey turns the questionnaire's exports on; its routes are registered in main.
	Survey bool
	// SurveyDaily caps submissions per visitor per day, so one person cannot stuff the research data.
	SurveyDaily *httpx.KeyedDailyCap
}

// ---- public ----

func (h *Handler) SurveyQuestions(w http.ResponseWriter, r *http.Request) error {
	var out json.RawMessage
	err := h.DB.QueryRow(r.Context(), `SELECT coalesce(jsonb_agg(jsonb_build_object('id',id,'section',section,'text',text) ORDER BY section, sort, id), '[]')
		FROM survey_questions WHERE active`).Scan(&out)
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, err = w.Write(out)
	return err
}

type surveyInput struct {
	Lang       string            `json:"lang"`
	Consent    bool              `json:"consent"`
	Respondent map[string]string `json:"respondent"` // coarse demographics only: age_range, nationality, visitor_type
	Answers    map[string]int    `json:"answers"`    // question id -> 1..5
	Comment    string            `json:"comment"`
}

// respondentValues lists what the form offers; anything else is a forged row.
var respondentValues = map[string][]string{
	"age_range":    {"<20", "20-29", "30-39", "40-49", "50-59", "60+"},
	"visitor_type": {"tourist_th", "tourist_cn", "local", "other"},
}

// respondentFields fixes the CSV column order for the same keys.
var respondentFields = []struct{ key, label string }{
	{"age_range", "ช่วงอายุ"}, {"gender", "เพศ"}, {"nationality", "สัญชาติ"}, {"visitor_type", "ประเภทผู้เยี่ยมชม"},
}

func (h *Handler) SubmitSurvey(w http.ResponseWriter, r *http.Request) error {
	var in surveyInput
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	if !in.Consent {
		return httpx.BadRequest("consent is required before collecting research data")
	}
	visitor := httpx.HashIP(h.Salt, httpx.ClientIP(r))
	if in.Lang != "zh" && in.Lang != "en" {
		in.Lang = "th"
	}
	if len(in.Answers) == 0 || len(in.Answers) > 100 {
		return httpx.BadRequest("answers are required")
	}
	ids := make([]int64, 0, len(in.Answers))
	for k, v := range in.Answers {
		id, err := strconv.ParseInt(k, 10, 64)
		if err != nil || v < 1 || v > 5 {
			return httpx.BadRequest("answers must map question ids to 1-5")
		}
		ids = append(ids, id)
	}
	// Only active questions from the database count, so forged ids cannot pollute the research data.
	var known, total int
	if err := h.DB.QueryRow(r.Context(), `SELECT count(*) FILTER (WHERE id = ANY($1)), count(*) FROM survey_questions WHERE active`, ids).Scan(&known, &total); err != nil {
		return err
	}
	if known != len(ids) {
		return httpx.BadRequest("unknown survey question")
	}
	if known != total {
		return httpx.BadRequest("every question must be answered")
	}
	for k, v := range in.Respondent {
		if !slices.Contains(respondentValues[k], v) {
			return httpx.BadRequest("unsupported respondent field " + k)
		}
	}
	if utf8.RuneCountInString(in.Comment) > 4000 {
		return httpx.BadRequest("comment too long")
	}
	// Counted last, so an incomplete form costs nothing.
	if !h.Votes.Allow(visitor) || !h.SurveyDaily.Allow(visitor) {
		return httpx.TooMany()
	}
	resp, _ := json.Marshal(in.Respondent)
	ans, _ := json.Marshal(in.Answers)
	if _, err := h.DB.Exec(r.Context(), `INSERT INTO survey_responses(lang, consent, respondent, answers, comment) VALUES ($1,true,$2,$3,$4)`,
		in.Lang, resp, ans, strings.TrimSpace(rag.RedactPII(in.Comment))); err != nil {
		return err
	}
	return httpx.JSON(w, http.StatusCreated, map[string]bool{"ok": true})
}

func (h *Handler) TrackView(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Path string `json:"path"`
		Lang string `json:"lang"`
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	visitor := httpx.HashIP(h.Salt, httpx.ClientIP(r))
	if !h.Track.Allow(visitor) || len(in.Path) == 0 || len(in.Path) > 200 || !strings.HasPrefix(in.Path, "/") || (h.IsPage != nil && !h.IsPage(in.Path)) {
		w.WriteHeader(http.StatusNoContent)
		return nil
	}
	if in.Lang != "zh" && in.Lang != "en" {
		in.Lang = "th"
	}
	if _, err := h.DB.Exec(r.Context(), `INSERT INTO page_views(path, lang, visitor) VALUES ($1,$2,$3)`, in.Path, in.Lang, visitor); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

var allowedEventKinds = map[string]bool{
	"map_click":  true,
	"route_open": true,
}

func (h *Handler) TrackEvent(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Kind   string `json:"kind"`
		Target string `json:"target"`
		Lang   string `json:"lang"`
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	if !allowedEventKinds[in.Kind] {
		return httpx.BadRequest("unsupported event kind")
	}
	visitor := httpx.HashIP(h.Salt, httpx.ClientIP(r))
	if !h.Track.Allow(visitor) {
		w.WriteHeader(http.StatusNoContent)
		return nil
	}
	if in.Lang != "zh" && in.Lang != "en" {
		in.Lang = "th"
	}
	target := strings.TrimSpace(in.Target)
	if len(target) > 200 {
		target = strings.ToValidUTF8(target[:200], "")
	}
	if _, err := h.DB.Exec(r.Context(), `INSERT INTO app_events(kind, target, lang, visitor) VALUES ($1,$2,$3,$4)`, in.Kind, target, in.Lang, visitor); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// ---- admin ----

// DateRange reads ?from and ?to (Thai dates, both included); the default is the last 30 days.
func DateRange(r *http.Request) (time.Time, time.Time) {
	y, m, d := time.Now().In(httpx.Bangkok).Date()
	to := time.Date(y, m, d+1, 0, 0, 0, 0, httpx.Bangkok) // exclusive: the end of today
	from := to.AddDate(0, 0, -30)
	if t, err := time.ParseInLocation("2006-01-02", r.URL.Query().Get("from"), httpx.Bangkok); err == nil {
		from = t
	}
	if t, err := time.ParseInLocation("2006-01-02", r.URL.Query().Get("to"), httpx.Bangkok); err == nil {
		to = t.AddDate(0, 0, 1)
	}
	// Nothing was recorded before the project began, so a half-typed year cannot ask for thousands of empty days.
	first := time.Date(2025, 1, 1, 0, 0, 0, 0, httpx.Bangkok)
	last := time.Date(y, m, d+1, 0, 0, 0, 0, httpx.Bangkok)
	if from.Before(first) {
		from = first
	}
	if to.After(last) {
		to = last
	}
	if !from.Before(to) {
		from = to.AddDate(0, 0, -1)
	}
	return from, to
}

type kv struct {
	Key   string `json:"key"`
	Count int    `json:"count"`
}

func (h *Handler) groupCount(r *http.Request, q string, args ...any) ([]kv, error) {
	rows, err := h.DB.Query(r.Context(), q, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (kv, error) {
		var x kv
		return x, row.Scan(&x.Key, &x.Count)
	})
}

// placeViews joins visits of a place page to the place, so the report can name it.
const placeViews = `FROM page_views v JOIN places p ON v.path = '/places/' || p.id
	WHERE p.deleted_at IS NULL AND v.created_at >= $1 AND v.created_at < $2`

func (h *Handler) Dashboard(w http.ResponseWriter, r *http.Request) error {
	from, to := DateRange(r)
	out := map[string]any{"from": from.Format("2006-01-02"), "to": to.AddDate(0, 0, -1).Format("2006-01-02")}

	var totals struct {
		Places, Knowledge, Events, News, Shops, Chunks int
	}
	err := h.DB.QueryRow(r.Context(), `SELECT
		(SELECT count(*) FROM places WHERE deleted_at IS NULL),
		(SELECT count(*) FROM knowledge WHERE deleted_at IS NULL),
		(SELECT count(*) FROM events WHERE deleted_at IS NULL),
		(SELECT count(*) FROM news WHERE deleted_at IS NULL),
		(SELECT count(*) FROM shops WHERE deleted_at IS NULL),
		(SELECT count(*) FROM kb_chunks)`).
		Scan(&totals.Places, &totals.Knowledge, &totals.Events, &totals.News, &totals.Shops, &totals.Chunks)
	if err != nil {
		return err
	}
	out["totals"] = totals

	var views, visitors, chats, refused, helpful, unhelpful int
	var avgLatency float64
	err = h.DB.QueryRow(r.Context(), `SELECT
		(SELECT count(*) FROM page_views WHERE created_at >= $1 AND created_at < $2),
		(SELECT count(DISTINCT visitor) FROM page_views WHERE created_at >= $1 AND created_at < $2),
		(SELECT count(*) FROM chat_logs WHERE created_at >= $1 AND created_at < $2),
		(SELECT count(*) FILTER (WHERE refused) FROM chat_logs WHERE created_at >= $1 AND created_at < $2),
		(SELECT count(*) FILTER (WHERE helpful) FROM chat_logs WHERE created_at >= $1 AND created_at < $2),
		(SELECT count(*) FILTER (WHERE helpful = false) FROM chat_logs WHERE created_at >= $1 AND created_at < $2),
		(SELECT coalesce(avg(latency_ms),0) FROM chat_logs WHERE created_at >= $1 AND created_at < $2)`, from, to).
		Scan(&views, &visitors, &chats, &refused, &helpful, &unhelpful, &avgLatency)
	if err != nil {
		return err
	}
	out["traffic"] = map[string]int{"views": views, "visitors": visitors}
	out["chat"] = map[string]any{"questions": chats, "refused": refused, "helpful": helpful, "unhelpful": unhelpful, "avg_latency_ms": int(avgLatency)}

	daily, err := h.groupCount(r, `SELECT to_char(d, 'YYYY-MM-DD'), coalesce(c, 0)::int FROM generate_series($1::date, ($2::date - 1), '1 day') d
		LEFT JOIN (SELECT created_at::date AS dd, count(*) c FROM page_views WHERE created_at >= $1 AND created_at < $2 GROUP BY 1) v ON v.dd = d ORDER BY d`, from, to)
	if err != nil {
		return err
	}
	out["daily_views"] = daily
	if out["top_pages"], err = h.groupCount(r, `SELECT path, count(*)::int FROM page_views WHERE created_at >= $1 AND created_at < $2 AND path !~ '^/survey' GROUP BY 1 ORDER BY 2 DESC LIMIT 10`, from, to); err != nil {
		return err
	}
	if out["top_places"], err = h.groupCount(r, `SELECT p.name->>'th', count(*)::int `+placeViews+` GROUP BY p.id ORDER BY 2 DESC, p.id LIMIT 10`, from, to); err != nil {
		return err
	}
	if out["views_by_lang"], err = h.groupCount(r, `SELECT lang, count(*)::int FROM page_views WHERE created_at >= $1 AND created_at < $2 GROUP BY 1 ORDER BY 2 DESC`, from, to); err != nil {
		return err
	}
	if out["chat_by_lang"], err = h.groupCount(r, `SELECT lang, count(*)::int FROM chat_logs WHERE created_at >= $1 AND created_at < $2 GROUP BY 1 ORDER BY 2 DESC`, from, to); err != nil {
		return err
	}
	if out["chat_categories"], err = h.groupCount(r, `SELECT category, count(*)::int FROM chat_logs WHERE created_at >= $1 AND created_at < $2 GROUP BY 1 ORDER BY 2 DESC`, from, to); err != nil {
		return err
	}
	var mapClicks, routeOpens int
	if err := h.DB.QueryRow(r.Context(), `SELECT
		coalesce(count(*) FILTER (WHERE kind = 'map_click'), 0)::int,
		coalesce(count(*) FILTER (WHERE kind = 'route_open'), 0)::int
		FROM app_events WHERE created_at >= $1 AND created_at < $2`, from, to).
		Scan(&mapClicks, &routeOpens); err != nil {
		return err
	}
	out["events"] = map[string]int{
		"map_click":  mapClicks,
		"route_open": routeOpens,
	}
	return httpx.JSON(w, http.StatusOK, out)
}

type questionStat struct {
	ID      int64             `json:"id"`
	Section string            `json:"section"`
	Text    map[string]string `json:"text"`
	N       int               `json:"n"`
	Mean    float64           `json:"mean"`
	SD      float64           `json:"sd"`
	Level   string            `json:"level"`
	Dist    [5]int            `json:"distribution"`
}

func (h *Handler) surveyStats(r *http.Request) ([]questionStat, error) {
	from, to := DateRange(r)
	rows, err := h.DB.Query(r.Context(), `
		SELECT q.id, q.section, q.text, coalesce(array_agg((a.value)::int) FILTER (WHERE a.value IS NOT NULL), '{}')
		FROM survey_questions q
		LEFT JOIN survey_responses s ON s.created_at >= $1 AND s.created_at < $2
		LEFT JOIN LATERAL jsonb_each_text(s.answers) a ON a.key = q.id::text
		GROUP BY q.id ORDER BY q.section, q.sort, q.id`, from, to)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (questionStat, error) {
		var s questionStat
		var vals []int32
		if err := row.Scan(&s.ID, &s.Section, &s.Text, &vals); err != nil {
			return s, err
		}
		xs := make([]float64, len(vals))
		for i, v := range vals {
			xs[i] = float64(v)
			if v >= 1 && v <= 5 {
				s.Dist[v-1]++
			}
		}
		s.N = len(xs)
		s.Mean, s.SD = MeanSD(xs)
		if s.N > 0 {
			s.Level = Level(s.Mean)
		}
		return s, nil
	})
}

func (h *Handler) SurveyReport(w http.ResponseWriter, r *http.Request) error {
	stats, err := h.surveyStats(r)
	if err != nil {
		return err
	}
	return httpx.JSON(w, http.StatusOK, stats)
}

// SurveyComments lists the newest free-text suggestions in the date range (admins only, like the raw export).
func (h *Handler) SurveyComments(w http.ResponseWriter, r *http.Request) error {
	from, to := DateRange(r)
	rows, err := h.DB.Query(r.Context(), `SELECT id, created_at, lang, comment FROM survey_responses
		WHERE created_at >= $1 AND created_at < $2 AND btrim(comment) <> '' ORDER BY id DESC LIMIT 200`, from, to)
	if err != nil {
		return err
	}
	type item struct {
		ID        int64     `json:"id"`
		CreatedAt time.Time `json:"created_at"`
		Lang      string    `json:"lang"`
		Comment   string    `json:"comment"`
	}
	out, err := pgx.CollectRows(rows, pgx.RowToStructByPos[item])
	if err != nil {
		return err
	}
	if out == nil {
		out = []item{}
	}
	return httpx.JSON(w, http.StatusOK, out)
}

var exportKinds = map[string]bool{"survey": true, "survey-summary": true, "chat": true, "views": true, "events": true, "places": true}

// Export streams CSV (UTF-8 with BOM so Excel opens Thai/Chinese correctly) — scope 8.7 / 9.10.
func (h *Handler) Export(w http.ResponseWriter, r *http.Request) error {
	from, to := DateRange(r)
	kind := r.PathValue("kind")
	u := auth.FromContext(r.Context())
	// Raw survey comments and chat questions are personal research data: admins only.
	if (kind == "survey" || kind == "chat") && (u == nil || u.Role != "admin") {
		return httpx.Forbidden()
	}
	if !exportKinds[kind] || !h.Survey && strings.HasPrefix(kind, "survey") {
		return httpx.NotFound()
	}
	if u != nil {
		auth.Audit(r.Context(), h.DB, u.ID, "export", kind, 0, map[string]string{"from": from.Format("2006-01-02"), "to": to.AddDate(0, 0, -1).Format("2006-01-02")})
	}
	var header []string
	var q string
	switch kind {
	case "survey":
		return h.exportSurvey(w, r, from, to)
	case "survey-summary":
		stats, err := h.surveyStats(r)
		if err != nil {
			return err
		}
		cw := StartCSV(w, kind, []string{"รหัสข้อ", "ด้าน", "คำถาม", "จำนวนผู้ตอบ", "ค่าเฉลี่ย", "S.D.", "ระดับ", "ตอบ 1", "ตอบ 2", "ตอบ 3", "ตอบ 4", "ตอบ 5"})
		for _, s := range stats {
			cw.Write([]string{strconv.FormatInt(s.ID, 10), s.Section, httpx.CSVSafe(s.Text["th"]), strconv.Itoa(s.N),
				fmt.Sprintf("%.2f", s.Mean), fmt.Sprintf("%.2f", s.SD), s.Level,
				strconv.Itoa(s.Dist[0]), strconv.Itoa(s.Dist[1]), strconv.Itoa(s.Dist[2]), strconv.Itoa(s.Dist[3]), strconv.Itoa(s.Dist[4])})
		}
		cw.Flush()
		return cw.Error()
	case "chat":
		header = []string{"ลำดับ", "วันเวลา (เวลาไทย)", "ภาษา", "หมวด", "คำถาม", "คำตอบ", "ปฏิเสธตอบ", "มีประโยชน์", "เวลาตอบ (ms)", "แหล่งอ้างอิง"}
		q = `SELECT id::text, to_char(created_at,'YYYY-MM-DD HH24:MI'), lang, category, question, answer, refused::text, coalesce(helpful::text,''), latency_ms::text, citations::text
			FROM chat_logs WHERE created_at >= $1 AND created_at < $2 ORDER BY chat_logs.id`
	case "views":
		header = []string{"วันที่", "หน้า", "ภาษา", "จำนวนครั้ง", "ผู้เข้าชมไม่ซ้ำ"}
		q = `SELECT created_at::date::text, path, lang, count(*)::text, count(DISTINCT visitor)::text FROM page_views
			WHERE created_at >= $1 AND created_at < $2 AND path !~ '^/survey' GROUP BY 1,2,3 ORDER BY 1, count(*) DESC`
	case "events":
		header = []string{"วันที่", "ประเภท", "รายการ", "ภาษา", "จำนวนครั้ง", "ผู้เข้าชมไม่ซ้ำ"}
		q = `SELECT created_at::date::text, kind, target, lang, count(*)::text, count(DISTINCT visitor)::text FROM app_events
			WHERE created_at >= $1 AND created_at < $2 AND kind IN ('map_click','route_open') GROUP BY 1,2,3,4 ORDER BY 1, count(*) DESC`
	case "places":
		header = []string{"อันดับ", "สถานที่", "จำนวนครั้งที่เปิดดู", "ผู้เข้าชมไม่ซ้ำ"}
		q = `SELECT (row_number() OVER (ORDER BY count(*) DESC, p.id))::text, p.name->>'th', count(*)::text, count(DISTINCT v.visitor)::text ` + placeViews + ` GROUP BY p.id ORDER BY count(*) DESC, p.id`
	default:
		return httpx.NotFound()
	}
	rows, err := h.DB.Query(r.Context(), q, from, to)
	if err != nil {
		return err
	}
	defer rows.Close()
	cw := StartCSV(w, kind, header)
	for rows.Next() {
		vals := make([]string, len(header))
		ptrs := make([]any, len(header))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return err
		}
		for i, v := range vals {
			vals[i] = httpx.CSVSafe(v)
		}
		cw.Write(vals)
	}
	cw.Flush()
	return rows.Err()
}

// exportSurvey writes one row per response and one column per question, ready for a statistics program.
func (h *Handler) exportSurvey(w http.ResponseWriter, r *http.Request, from, to time.Time) error {
	rows, err := h.DB.Query(r.Context(), `SELECT id::text, coalesce(text->>'th','') FROM survey_questions ORDER BY section, sort, id`)
	if err != nil {
		return err
	}
	type question struct{ ID, Text string }
	qs, err := pgx.CollectRows(rows, pgx.RowToStructByPos[question])
	if err != nil {
		return err
	}
	if rows, err = h.DB.Query(r.Context(), `SELECT id::text, to_char(created_at,'YYYY-MM-DD HH24:MI'), lang, respondent, answers, comment
		FROM survey_responses WHERE created_at >= $1 AND created_at < $2 ORDER BY survey_responses.id`, from, to); err != nil {
		return err
	}
	defer rows.Close()
	ids := make([]string, len(qs))
	header := []string{"ลำดับ", "วันเวลา (เวลาไทย)", "ภาษา"}
	for _, f := range respondentFields {
		header = append(header, f.label)
	}
	for i, q := range qs {
		ids[i] = q.ID
		header = append(header, fmt.Sprintf("ข้อ %d %s", i+1, httpx.CSVSafe(q.Text)))
	}
	cw := StartCSV(w, "survey", append(header, "ความคิดเห็น"))
	for rows.Next() {
		var id, at, lang, comment string
		var who, ans map[string]any
		if err := rows.Scan(&id, &at, &lang, &who, &ans, &comment); err != nil {
			return err
		}
		cw.Write(surveyRow([]string{id, at, lang}, who, ans, ids, comment))
	}
	cw.Flush()
	return rows.Err()
}

func surveyRow(rec []string, who, ans map[string]any, questionIDs []string, comment string) []string {
	cell := func(m map[string]any, k string) string {
		if m[k] == nil {
			return ""
		}
		return httpx.CSVSafe(fmt.Sprint(m[k]))
	}
	for _, f := range respondentFields {
		rec = append(rec, cell(who, f.key))
	}
	for _, id := range questionIDs {
		rec = append(rec, cell(ans, id))
	}
	return append(rec, httpx.CSVSafe(comment))
}

// StartCSV begins a download that Excel opens with the right characters.
func StartCSV(w http.ResponseWriter, name string, header []string) *csv.Writer {
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s-%s.csv"`, name, time.Now().In(httpx.Bangkok).Format("20060102")))
	w.Write([]byte("\xEF\xBB\xBF"))
	cw := csv.NewWriter(w)
	cw.Write(header)
	return cw
}

func (h *Handler) AuditLog(w http.ResponseWriter, r *http.Request) error {
	var out json.RawMessage
	err := h.DB.QueryRow(r.Context(), `SELECT coalesce(jsonb_agg(x ORDER BY x.id DESC), '[]') FROM (
		SELECT a.id, a.action, a.entity, a.entity_id, a.detail, a.created_at, u.email
		FROM audit_log a LEFT JOIN users u ON u.id = a.user_id ORDER BY a.id DESC LIMIT 300) x`).Scan(&out)
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, err = w.Write(out)
	return err
}

// Settings: small key/value store for project name, logo, contact, privacy text (scope 1.4).

var settingKeys = map[string]bool{"site": true, "privacy": true, "consent": true, "feedback": true}

func (h *Handler) GetSettings(w http.ResponseWriter, r *http.Request) error {
	var out json.RawMessage
	if err := h.DB.QueryRow(r.Context(), `SELECT coalesce(jsonb_object_agg(key, value), '{}') FROM site_settings WHERE key NOT IN ('ai_credit', 'ai_mode')`).Scan(&out); err != nil {
		return err
	}
	if !h.Survey { // the questionnaire is off: neither its link nor its consent text belongs on the public site
		var v map[string]map[string]any
		if err := json.Unmarshal(out, &v); err != nil {
			return err
		}
		delete(v, "consent")
		delete(v["site"], "survey_url")
		return httpx.JSON(w, http.StatusOK, v)
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, err := w.Write(out)
	return err
}

// PutSettings saves the whole settings page in one statement: all of it or none of it.
func (h *Handler) PutSettings(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Site struct {
			Name      map[string]string `json:"name"`
			Tagline   map[string]string `json:"tagline"`
			Contact   string            `json:"contact"`
			SurveyURL string            `json:"survey_url"`
			HeroURL   string            `json:"hero_url"`
			LogoURL   string            `json:"logo_url"`
		} `json:"site"`
		Privacy map[string]string `json:"privacy"`
		Consent map[string]string `json:"consent"`
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	if strings.TrimSpace(in.Site.Name["th"]) == "" {
		return httpx.BadRequest("name.th is required")
	}
	for key, u := range map[string]string{"survey_url": in.Site.SurveyURL, "hero_url": in.Site.HeroURL, "logo_url": in.Site.LogoURL} {
		if u != "" && !strings.HasPrefix(u, "https://") && !strings.HasPrefix(u, "http://") && (!strings.HasPrefix(u, "/") || strings.HasPrefix(u, "//")) {
			return httpx.BadRequest(key + " must be an http(s) URL")
		}
	}
	if len(in.Consent) == 0 || in.Consent["th"] == "" { // the page does not show it while the questionnaire is off
		in.Consent = nil
	}
	site, _ := json.Marshal(in.Site)
	privacy, _ := json.Marshal(in.Privacy)
	consent, _ := json.Marshal(in.Consent)
	if len(site)+len(privacy)+len(consent) > 300_000 {
		return httpx.BadRequest("setting too large")
	}
	// What changes is worked out first, for the edit history.
	var changed []string
	if err := h.DB.QueryRow(r.Context(), `WITH old AS (SELECT coalesce((SELECT value FROM site_settings WHERE key='site'), '{}') site,
			(SELECT value FROM site_settings WHERE key='privacy') privacy)
		SELECT ARRAY(SELECT e.key FROM old, jsonb_each($1::jsonb) e WHERE coalesce(old.site->e.key, 'null') IS DISTINCT FROM e.value AND NOT (old.site->e.key IS NULL AND e.value IN ('""','null','{}'))
			UNION ALL SELECT 'privacy' FROM old WHERE old.privacy IS DISTINCT FROM $2::jsonb)`, site, privacy).Scan(&changed); err != nil {
		return err
	}
	// Settings this page does not show are kept.
	if _, err := h.DB.Exec(r.Context(), `INSERT INTO site_settings(key, value) VALUES ('site',$1::jsonb),('privacy',$2::jsonb),('consent',$3::jsonb)
		ON CONFLICT (key) DO UPDATE SET value = CASE WHEN EXCLUDED.key = 'site' THEN site_settings.value || EXCLUDED.value WHEN EXCLUDED.value = 'null' THEN site_settings.value ELSE EXCLUDED.value END`,
		site, privacy, consent); err != nil {
		return err
	}
	if u := auth.FromContext(r.Context()); u != nil {
		auth.Audit(r.Context(), h.DB, u.ID, "update", "setting:site", 0, map[string]any{"fields": append([]string{}, changed...)})
	}
	return httpx.JSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func webURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && len(s) <= 1000 && (u.Scheme == "https" || u.Scheme == "http") && u.Hostname() != "" && u.User == nil
}

func (h *Handler) PutSetting(w http.ResponseWriter, r *http.Request) error {
	key := r.PathValue("key")
	if !settingKeys[key] {
		return httpx.NotFound()
	}
	var v map[string]any
	if err := httpx.Decode(w, r, &v); err != nil {
		return err
	}
	if key == "feedback" { // the evaluation form's address; empty takes it off the site
		link, _ := v["url"].(string)
		if link = strings.TrimSpace(link); link != "" && !webURL(link) {
			return httpx.BadRequest("ลิงก์แบบประเมินไม่ถูกต้อง ต้องขึ้นต้นด้วย https:// และยาวไม่เกิน 1,000 ตัวอักษร")
		}
		v = map[string]any{"url": link}
	}
	b, _ := json.Marshal(v)
	var same bool
	if err := h.DB.QueryRow(r.Context(), `SELECT EXISTS (SELECT 1 FROM site_settings WHERE key=$1 AND value=$2::jsonb)`, key, b).Scan(&same); err != nil {
		return err
	}
	if len(b) > 100_000 {
		return httpx.BadRequest("setting too large")
	}
	if _, err := h.DB.Exec(r.Context(), `INSERT INTO site_settings(key, value) VALUES ($1,$2) ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`, key, b); err != nil {
		return err
	}
	if u := auth.FromContext(r.Context()); u != nil && !same {
		var detail any
		if key == "feedback" {
			detail = map[string]any{"link": v["url"]}
		}
		auth.Audit(r.Context(), h.DB, u.ID, "update", "setting:"+key, 0, detail)
	}
	return httpx.JSON(w, http.StatusOK, map[string]bool{"ok": true})
}
