package usage

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/reclover/sinakhontao/internal/auth"
	"github.com/reclover/sinakhontao/internal/httpx"
	"github.com/reclover/sinakhontao/internal/insights"
)

// group is one line of the report: the questions that share a model, a language, and so on.
type group struct {
	Key       string  `json:"key"`
	Questions int     `json:"questions"`
	Answered  int     `json:"answered"`
	General   int     `json:"general"`
	Partial   int     `json:"partial"`
	OffTopic  int     `json:"off_topic"`
	NoSource  int     `json:"no_source"`
	Screened  int     `json:"screened"`
	Helpful   int     `json:"helpful"`
	Unhelpful int     `json:"unhelpful"`
	Median    float64 `json:"median_ms"`
	P95       float64 `json:"p95_ms"`
	TokensIn  float64 `json:"avg_tokens_in"`
	TokensOut float64 `json:"avg_tokens_out"`
}

// Only rows recorded since the study's columns exist (outcome not empty) are compared.
const groupSQL = `SELECT %s AS key, count(*), count(*) FILTER (WHERE outcome='answered'), count(*) FILTER (WHERE outcome='general'),
	count(*) FILTER (WHERE outcome='partial'), count(*) FILTER (WHERE outcome='off_topic'),
	count(*) FILTER (WHERE outcome='no_source'), count(*) FILTER (WHERE outcome='screened'),
	count(*) FILTER (WHERE helpful), count(*) FILTER (WHERE NOT helpful),
	coalesce(percentile_cont(0.5) WITHIN GROUP (ORDER BY latency_ms) FILTER (WHERE model<>''),0),
	coalesce(percentile_cont(0.95) WITHIN GROUP (ORDER BY latency_ms) FILTER (WHERE model<>''),0),
	coalesce(avg(tokens_in) FILTER (WHERE model<>''),0)::float8, coalesce(avg(tokens_out) FILTER (WHERE model<>''),0)::float8
	FROM chat_logs WHERE outcome<>'' AND created_at >= $1 AND created_at < $2 GROUP BY 1 ORDER BY %s`

const modelKey = `CASE WHEN model='' THEN '' WHEN free THEN model || '` + freeSuffix + `' ELSE model END`

func (h *Handler) groups(ctx context.Context, key, order string, from, to time.Time) ([]group, error) {
	rows, err := h.DB.Query(ctx, fmt.Sprintf(groupSQL, key, order), from, to)
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[group])
	if list == nil {
		list = []group{}
	}
	return list, err
}

type callGroup struct {
	Kind   string  `json:"kind"`
	Model  string  `json:"model"`
	Error  string  `json:"error"`
	Calls  int     `json:"calls"`
	Median float64 `json:"median_ms"`
	P95    float64 `json:"p95_ms"`
}

type cited struct {
	Doc   string `json:"doc"`
	Title string `json:"title"`
	Count int    `json:"count"`
}

type unanswered struct {
	At       string `json:"at"`
	Lang     string `json:"lang"`
	Question string `json:"question"`
	Partial  bool   `json:"partial"`
}

func collect[T any](ctx context.Context, h *Handler, q string, args ...any) ([]T, error) {
	rows, err := h.DB.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[T])
	if list == nil {
		list = []T{}
	}
	return list, err
}

// Report compares the assistant's answers by model, language, topic and hour.
func (h *Handler) Report(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	from, to := insights.DateRange(r)
	out := map[string]any{"from": from.Format(time.DateOnly), "to": to.AddDate(0, 0, -1).Format(time.DateOnly)}
	for name, g := range map[string][2]string{
		"by_model":    {modelKey, "2 DESC"},
		"by_lang":     {"lang", "2 DESC"},
		"by_category": {"category", "2 DESC"},
		"by_hour":     {"to_char(created_at AT TIME ZONE 'Asia/Bangkok','HH24')", "1"},
		"by_day":      {"to_char(created_at AT TIME ZONE 'Asia/Bangkok','YYYY-MM-DD')", "1"},
		"by_prompt":   {"prompt_version", "max(created_at) DESC"},
	} {
		list, err := h.groups(ctx, g[0], g[1], from, to)
		if err != nil {
			return err
		}
		out[name] = list
	}
	var err error
	if out["calls"], err = collect[callGroup](ctx, h, `SELECT kind, `+modelKey+`, error, count(*),
		percentile_cont(0.5) WITHIN GROUP (ORDER BY latency_ms), percentile_cont(0.95) WITHIN GROUP (ORDER BY latency_ms)
		FROM ai_calls WHERE created_at >= $1 AND created_at < $2 GROUP BY 1,2,3 ORDER BY 1,2,3`, from, to); err != nil {
		return err
	}
	if out["cited"], err = collect[cited](ctx, h, `SELECT doc, coalesce((SELECT min(title) FROM kb_chunks k WHERE k.doc_code=doc AND k.lang='th'), title, ''), n FROM (
		SELECT c->>'doc_code' AS doc, max(c->>'title') AS title, count(*) AS n FROM chat_logs, jsonb_array_elements(citations) c
		WHERE created_at >= $1 AND created_at < $2 GROUP BY 1) x ORDER BY n DESC, doc LIMIT 15`, from, to); err != nil {
		return err
	}
	if out["unanswered"], err = collect[unanswered](ctx, h, `SELECT to_char(created_at AT TIME ZONE 'Asia/Bangkok','YYYY-MM-DD HH24:MI'), lang, question, outcome='partial' FROM chat_logs
		WHERE outcome IN ('no_source','partial') AND created_at >= $1 AND created_at < $2 ORDER BY id DESC LIMIT 30`, from, to); err != nil {
		return err
	}
	var sessions, returning, older int
	if err := h.DB.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE n > 1) FROM
		(SELECT count(*) n FROM chat_logs WHERE outcome<>'' AND created_at >= $1 AND created_at < $2 GROUP BY session_id) s`, from, to).Scan(&sessions, &returning); err != nil {
		return err
	}
	if err := h.DB.QueryRow(ctx, `SELECT count(*) FROM chat_logs WHERE outcome='' AND created_at >= $1 AND created_at < $2`, from, to).Scan(&older); err != nil {
		return err
	}
	// The daily totals began before every single call was recorded, so the call file may add up to less.
	var since *string
	if err := h.DB.QueryRow(ctx, `SELECT to_char(min(created_at) AT TIME ZONE 'Asia/Bangkok','YYYY-MM-DD HH24:MI') FROM ai_calls`).Scan(&since); err != nil {
		return err
	}
	out["calls_since"] = since
	out["sessions"], out["multi_question_sessions"], out["older_questions"] = sessions, returning, older
	return httpx.JSON(w, http.StatusOK, out)
}

// column describes one exported variable; the dictionary file is written from the same list.
type column struct{ name, meaning string }

var chatColumns = []column{
	{"id", "เลขลำดับคำถาม"},
	{"trace", "รหัสเชื่อมกับไฟล์ ai-calls (คำถามเดียวกันใช้รหัสเดียวกัน)"},
	{"created_at", "วันเวลาที่ถาม เวลาไทย"},
	{"session", "รหัสแทนการสนทนา 1 ครั้ง ระบุตัวบุคคลไม่ได้"},
	{"turn", "คำถามที่เท่าไรของการสนทนานั้น นับจากข้อมูลที่ยังเก็บอยู่"},
	{"lang", "ภาษาของคำถาม: th ไทย, zh จีน, en อังกฤษ"},
	{"category", "หมวดคำถามที่ระบบจัดให้จากคำสำคัญ"},
	{"question", "คำถาม หลังลบข้อมูลส่วนตัวเท่าที่ระบบตรวจพบ"},
	{"answer", "คำตอบ หลังลบข้อมูลส่วนตัวเท่าที่ระบบตรวจพบ"},
	{"outcome", "ผล: answered ตอบจากบทความ, general ตอบจากความรู้ทั่วไป, partial ตอบจากบทความแต่ไม่มีรายละเอียดที่ถาม, off_topic คำถามนอกเรื่อง, no_source ไม่มีข้อมูล, screened คำถามต้องห้ามหรืออ่อนไหว, ว่าง = ก่อนเริ่มเก็บ"},
	{"model", "model ที่เขียนคำตอบ ว่าง = ไม่ได้เรียก AI หรือก่อนเริ่มเก็บ"},
	{"account", "free ตัวฟรี, paid ตัวจ่ายเงิน"},
	{"prompt_version", "รุ่นของคำสั่งที่ให้ AI เปลี่ยนเมื่อแก้คำสั่ง ใช้แยกกลุ่มก่อนและหลังแก้"},
	{"latency_ms", "เวลาทั้งหมดที่ใช้ตอบ มิลลิวินาที"},
	{"retrieve_ms", "เวลาค้นบทความ มิลลิวินาที"},
	{"tokens_in", "จำนวน token ที่ส่งให้ AI"},
	{"tokens_out", "จำนวน token ที่ AI สร้าง รวมส่วนที่ใช้คิด"},
	{"tokens_thinking", "จำนวน token ที่ใช้คิดก่อนตอบ"},
	{"cost_usd", "ค่าใช้จ่ายโดยประมาณ ดอลลาร์ ไม่รวมค่าค้นหา ตัวฟรี = 0 ว่าง = ไม่ทราบราคา"},
	{"cited_docs", "รหัสบทความที่คำตอบอ้างอิง"},
	{"retrieved_docs", "รหัสบทความที่ค้นพบ เรียงจากตรงที่สุด"},
	{"top_keyword_score", "ความตรงของคำสูงสุด 0–1"},
	{"top_vector_score", "ความใกล้เคียงของความหมายสูงสุด 0–1"},
	{"helpful", "ผู้ถามกดว่ามีประโยชน์: true, false, ว่าง = ไม่ได้กด"},
}

var callColumns = []column{
	{"id", "เลขลำดับการเรียก"},
	{"trace", "รหัสเชื่อมกับไฟล์ ai-chat ว่าง = งานอื่น เช่น แปลภาษา"},
	{"created_at", "วันเวลาที่เรียก เวลาไทย"},
	{"kind", "งาน: chat ตอบคำถาม, translate แปลภาษา, search ค้นบทความ"},
	{"model", "model ที่เรียก ว่าง = ไม่ได้เรียกเพราะติดข้อจำกัดของเว็บ"},
	{"account", "free ตัวฟรี, paid ตัวจ่ายเงิน"},
	{"error", "ว่าง = สำเร็จ, quota โควตาหมด, timeout ช้าเกิน, cancelled ผู้ถามออกไปก่อน, http_xxx บริการผิดพลาด, network ต่อไม่ได้, bad_reply คำตอบอ่านไม่ได้, busy คนถามพร้อมกันมาก, visitor_limit ครบจำนวนต่อคน, site_limit ครบจำนวนทั้งเว็บ"},
	{"latency_ms", "เวลาที่บริการใช้ตอบ มิลลิวินาที"},
	{"tokens_in", "จำนวน token ที่ส่ง (งานค้นบทความเป็นค่าประมาณ)"},
	{"tokens_out", "จำนวน token ที่ได้ รวมส่วนที่ใช้คิด"},
	{"tokens_thinking", "จำนวน token ที่ใช้คิด"},
	{"cost_usd", "ค่าใช้จ่ายโดยประมาณ ดอลลาร์ ว่าง = ไม่ทราบราคา"},
}

func names(cols []column) []string {
	out := make([]string, len(cols))
	for i, c := range cols {
		out[i] = c.name
	}
	return out
}

func account(model string, free bool) string {
	switch {
	case model == "":
		return ""
	case free:
		return "free"
	}
	return "paid"
}

func costText(model string, free bool, at time.Time, in, out int64) string {
	if model == "" {
		return "0"
	}
	if free {
		model += freeSuffix
	}
	usd, ok := cost(model, at.In(httpx.Bangkok).Format(time.DateOnly), in, out)
	if !ok {
		return ""
	}
	return strconv.FormatFloat(usd, 'f', 6, 64)
}

const stamp = "2006-01-02 15:04:05"

// Export writes the study's raw data. Variable names are English for statistics programs; "dictionary" explains them.
func (h *Handler) Export(w http.ResponseWriter, r *http.Request) error {
	kind := r.PathValue("kind")
	from, to := insights.DateRange(r)
	if kind != "chat" && kind != "calls" && kind != "dictionary" {
		return httpx.NotFound()
	}
	if kind == "dictionary" {
		cw := insights.StartCSV(w, "ai-dictionary", []string{"file", "variable", "meaning"})
		for _, c := range chatColumns {
			cw.Write([]string{"ai-chat", c.name, c.meaning})
		}
		for _, c := range callColumns {
			cw.Write([]string{"ai-calls", c.name, c.meaning})
		}
		cw.Flush()
		return cw.Error()
	}
	if u := auth.FromContext(r.Context()); u != nil {
		auth.Audit(r.Context(), h.DB, u.ID, "export", "ai-"+kind, 0, map[string]string{"from": from.Format(time.DateOnly), "to": to.AddDate(0, 0, -1).Format(time.DateOnly)})
	}
	if kind == "calls" {
		return h.exportCalls(w, r, from, to)
	}
	return h.exportChat(w, r, from, to)
}

// fileName carries the chosen dates; StartCSV adds the day of the download.
func fileName(kind string, from, to time.Time) string {
	return kind + "-" + from.Format("20060102") + "-to-" + to.AddDate(0, 0, -1).Format("20060102") + "-saved"
}

func (h *Handler) exportChat(w http.ResponseWriter, r *http.Request, from, to time.Time) error {
	rows, err := h.DB.Query(r.Context(), `SELECT id, trace, created_at, session, turn, lang, category, question, answer, outcome, model, free, prompt_version,
			latency_ms, retrieve_ms, tokens_in, tokens_out, tokens_thinking, citations, retrieval, coalesce(helpful::text,'')
		FROM (SELECT *, left(md5(session_id),12) AS session, row_number() OVER (PARTITION BY session_id ORDER BY id) AS turn FROM chat_logs) c
		WHERE created_at >= $1 AND created_at < $2 ORDER BY id`, from, to)
	if err != nil {
		return err
	}
	defer rows.Close()
	cw := insights.StartCSV(w, fileName("ai-chat", from, to), names(chatColumns))
	for rows.Next() {
		var id, turn, latency, retrieve, in, out, thinking int64
		var trace, session, lang, category, question, answer, outcome, model, prompt, helpful string
		var at time.Time
		var free bool
		var citesRaw, foundRaw []byte
		if err := rows.Scan(&id, &trace, &at, &session, &turn, &lang, &category, &question, &answer, &outcome, &model, &free, &prompt,
			&latency, &retrieve, &in, &out, &thinking, &citesRaw, &foundRaw, &helpful); err != nil {
			return err
		}
		var cites []struct {
			Doc string `json:"doc_code"`
		}
		var found []struct {
			Doc string  `json:"doc"`
			Kw  float64 `json:"kw"`
			Vec float64 `json:"vec"`
		}
		json.Unmarshal(citesRaw, &cites)
		json.Unmarshal(foundRaw, &found)
		var citeCodes, foundCodes []string
		for _, c := range cites {
			citeCodes = append(citeCodes, c.Doc)
		}
		kw, vec := 0.0, 0.0
		for _, f := range found {
			foundCodes = append(foundCodes, f.Doc)
			kw, vec = max(kw, f.Kw), max(vec, f.Vec)
		}
		kwText, vecText := "", ""
		if len(found) > 0 {
			kwText, vecText = strconv.FormatFloat(kw, 'f', 3, 64), strconv.FormatFloat(vec, 'f', 3, 64)
		}
		usd := costText(model, free, at, in, out)
		if outcome == "" {
			usd = ""
		}
		n := func(v int64) string { return strconv.FormatInt(v, 10) }
		cw.Write([]string{n(id), trace, at.In(httpx.Bangkok).Format(stamp), session, n(turn), lang, category, httpx.CSVSafe(question), httpx.CSVSafe(answer),
			outcome, model, account(model, free), prompt, n(latency), n(retrieve), n(in), n(out), n(thinking), usd,
			strings.Join(citeCodes, " "), strings.Join(foundCodes, " "), kwText, vecText, helpful})
	}
	cw.Flush()
	return rows.Err()
}

func (h *Handler) exportCalls(w http.ResponseWriter, r *http.Request, from, to time.Time) error {
	rows, err := h.DB.Query(r.Context(), `SELECT id, trace, created_at, kind, model, free, error, latency_ms, tokens_in, tokens_out, tokens_thinking
		FROM ai_calls WHERE created_at >= $1 AND created_at < $2 ORDER BY id`, from, to)
	if err != nil {
		return err
	}
	defer rows.Close()
	cw := insights.StartCSV(w, fileName("ai-calls", from, to), names(callColumns))
	for rows.Next() {
		var id, latency, in, out, thinking int64
		var trace, kind, model, code string
		var at time.Time
		var free bool
		if err := rows.Scan(&id, &trace, &at, &kind, &model, &free, &code, &latency, &in, &out, &thinking); err != nil {
			return err
		}
		n := func(v int64) string { return strconv.FormatInt(v, 10) }
		cw.Write([]string{n(id), trace, at.In(httpx.Bangkok).Format(stamp), kind, model, account(model, free), code, n(latency), n(in), n(out), n(thinking), costText(model, free, at, in, out)})
	}
	cw.Flush()
	return rows.Err()
}
