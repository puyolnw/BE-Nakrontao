// Package usage counts what the paid AI services are asked to do and estimates its cost.
package usage

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/reclover/sinakhontao/internal/auth"
	"github.com/reclover/sinakhontao/internal/httpx"
	"github.com/reclover/sinakhontao/internal/rag"
)

const (
	Chat      = "chat"
	Translate = "translate"
	Search    = "search" // embeddings: every question, and every article when it changes
)

// price is in US dollars per million tokens, from the day given on.
type price struct {
	from    string
	in, out float64
}

// prices are Google's published paid-tier rates (aistudio.google.com/docs/pricing, read 2026-12-28).
var prices = map[string][]price{
	"gemini-3.1-flash-lite": {{"", 0.25, 1.50}},
	"gemini-3.5-flash-lite": {{"", 0.30, 2.50}},
	"gemini-3.8-flash":      {{"", 0.75, 3.75}, {"2027-01-01", 1.50, 7.50}},
	"gemini-helium":         {{"", 1.50, 7.50}},
	"gemini-4-hydrogen":     {{"", 1.50, 7.50}},
	"gemini-4-neon":         {{"", 3, 15}},
	"gemini-4-carbon":       {{"", 4, 20}},
	"gemini-embedding-001":  {{"", 0.15, 0}},
}

// option is a model the back office may choose. Google offers only some of them on the free tier.
type option struct {
	ID   string  `json:"id"`
	Name string  `json:"name"`
	Note string  `json:"note"`
	Free bool    `json:"free"`
	In   float64 `json:"in"` // today's dollars per million tokens
	Out  float64 `json:"out"`
}

var options = []option{
	{ID: "gemini-3.1-flash-lite", Name: "Gemini 3.1 Flash-Lite", Note: "ถูกที่สุด Google อาจเลิกให้บริการตั้งแต่ 7 พ.ค. 2570", Free: true},
	{ID: "gemini-3.5-flash-lite", Name: "Gemini 3.5 Flash-Lite", Note: "ถูกและเร็ว", Free: true},
	{ID: "gemini-3.8-flash", Name: "Gemini 3.8 Flash", Note: "สมดุลระหว่างคุณภาพกับราคา", Free: true},
	{ID: "gemini-helium", Name: "Gemini Helium", Note: "รุ่นใหม่ ธ.ค. 2569", Free: true},
	{ID: "gemini-4-hydrogen", Name: "Gemini 4 Hydrogen", Note: "รุ่นที่ 4 ตัวเล็ก", Free: true},
	{ID: "gemini-4-neon", Name: "Gemini 4 Neon", Note: "คุณภาพสูง ราคาสูง"},
	{ID: "gemini-4-carbon", Name: "Gemini 4 Carbon", Note: "เก่งที่สุด แพงที่สุด"},
}

func find(id string) (option, bool) {
	for _, o := range options {
		if o.ID == id {
			return o, true
		}
	}
	return option{}, false
}

// freeSuffix marks the free account's rows: the same model may also be used by the paid one.
const freeSuffix = " (free)"

// cost returns the estimated dollars for one day's tokens; ok is false for a model without a known price.
func cost(model, day string, in, out int64) (usd float64, ok bool) {
	if strings.HasSuffix(model, freeSuffix) {
		return 0, true
	}
	for _, p := range prices[model] {
		if day >= p.from {
			usd, ok = (float64(in)*p.in+float64(out)*p.out)/1e6, true
		}
	}
	return usd, ok
}

type Handler struct {
	DB *pgxpool.Pool
	// Model answers visitors; DailyCap is the most answers per day for the whole site.
	Model    string
	DailyCap int
	// FreeModel is the free account's configured model; HasFree tells whether that account exists.
	FreeModel string
	HasFree   bool
	Choice    *rag.Choice
}

// Meter returns the function an AI client calls after each request. Counting never fails the request.
func (h *Handler) Meter(kind string) rag.Meter {
	return func(ctx context.Context, c rag.Call) {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		failed, model := 0, c.Model
		if c.Err != "" {
			failed = 1
		}
		if c.Free {
			model += freeSuffix
		}
		day := time.Now().In(httpx.Bangkok).Format(time.DateOnly)
		if _, err := h.DB.Exec(ctx, `INSERT INTO ai_usage(day, kind, model, calls, failed, tokens_in, tokens_out) VALUES ($1::text::date,$2,$3,1,$4,$5,$6)
			ON CONFLICT (day, kind, model) DO UPDATE SET calls = ai_usage.calls + 1, failed = ai_usage.failed + EXCLUDED.failed,
			tokens_in = ai_usage.tokens_in + EXCLUDED.tokens_in, tokens_out = ai_usage.tokens_out + EXCLUDED.tokens_out`,
			day, kind, model, failed, c.In, c.Out); err != nil {
			slog.Warn("ai usage not counted", "err", err)
		}
		if _, err := h.DB.Exec(ctx, `INSERT INTO ai_calls(trace, kind, model, free, error, latency_ms, tokens_in, tokens_out, tokens_thinking) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)`,
			rag.TraceID(ctx), kind, c.Model, c.Free, c.Err, c.Took.Milliseconds(), c.In, c.Out, c.Thinking); err != nil {
			slog.Warn("ai call not recorded", "err", err)
		}
	}
}

// TurnedAway records a question that never reached an AI service.
func (h *Handler) TurnedAway(ctx context.Context, reason string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	if _, err := h.DB.Exec(ctx, `INSERT INTO ai_calls(trace, kind, error) VALUES ($1,$2,$3)`, rag.TraceID(ctx), Chat, reason); err != nil {
		slog.Warn("turned away question not recorded", "err", err)
	}
}

const modeKey = "ai_mode"

// Mode is what the back office chose: which account answers, and with which models.
type Mode struct {
	Mode string `json:"mode"`
	Free string `json:"free_model"`
	Paid string `json:"paid_model"`
}

// choosable is false when the server is set up with a service other than Google's.
func (h *Handler) choosable() bool {
	_, ok := find(h.Model)
	return ok
}

func (h *Handler) check(m Mode) string {
	free, freeOK := find(m.Free)
	_, paidOK := find(m.Paid)
	switch {
	case m.Mode != rag.PaidOnly && m.Mode != rag.FreeFirst:
		return "ไม่รู้จักตัวเลือก AI นี้"
	case !h.choosable():
		return "เซิร์ฟเวอร์นี้ไม่ได้ใช้ Gemini จึงเลือก model จากหน้านี้ไม่ได้"
	case !paidOK:
		return "ไม่รู้จัก model ตัวจ่ายเงินนี้"
	case !freeOK || !free.Free:
		return "model นี้ไม่มีให้ใช้ฟรี"
	}
	return ""
}

func (h *Handler) apply(m Mode) {
	h.Choice.Set(m.Mode)
	h.Choice.SetModels(m.Free, m.Paid)
}

func (h *Handler) current() Mode {
	m := Mode{Mode: h.Choice.Mode(), Free: h.Choice.FreeModel(), Paid: h.Choice.PaidModel()}
	if m.Free == "" {
		m.Free = h.FreeModel
	}
	if m.Paid == "" {
		m.Paid = h.Model
	}
	return m
}

// LoadMode restores the saved choice; until one is saved the configured models are used, the free account first.
func (h *Handler) LoadMode(ctx context.Context) error {
	var raw []byte
	if err := h.DB.QueryRow(ctx, `SELECT coalesce((SELECT value FROM site_settings WHERE key=$1), '{}')`, modeKey).Scan(&raw); err != nil {
		return err
	}
	m := Mode{}
	if json.Unmarshal(raw, &m) == nil && h.check(m) == "" {
		h.apply(m)
	}
	return nil
}

func (h *Handler) PutMode(w http.ResponseWriter, r *http.Request) error {
	var m Mode
	if err := httpx.Decode(w, r, &m); err != nil {
		return err
	}
	if msg := h.check(m); msg != "" {
		return httpx.BadRequest(msg)
	}
	b, _ := json.Marshal(m)
	if _, err := h.DB.Exec(r.Context(), `INSERT INTO site_settings(key, value) VALUES ($1,$2) ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`, modeKey, b); err != nil {
		return err
	}
	h.apply(m)
	if u := auth.FromContext(r.Context()); u != nil {
		auth.Audit(r.Context(), h.DB, u.ID, "update", "setting:"+modeKey, 0, m)
	}
	return httpx.JSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// Credit is what the admin says was topped up; the rest of the page is computed from it.
type Credit struct {
	Baht  float64 `json:"baht"`
	Since string  `json:"since"`
	Rate  float64 `json:"rate"` // baht per US dollar
	// Before is what had already been spent that day, in dollars, when the balance was entered: the balance has it deducted.
	Before float64 `json:"before"`
}

// defaultRate is what Google charged this project in December 2026 ($10 of credit = 340.38 baht).
const defaultRate = 34.04

type row struct {
	Day       string  `json:"day"`
	Kind      string  `json:"kind"`
	Model     string  `json:"model"`
	Calls     int64   `json:"calls"`
	Failed    int64   `json:"failed"`
	TokensIn  int64   `json:"tokens_in"`
	TokensOut int64   `json:"tokens_out"`
	Baht      float64 `json:"baht"`
	Priced    bool    `json:"priced"`
	Free      bool    `json:"free"`
	Saved     float64 `json:"saved"` // what a free answer would have cost
}

const creditKey = "ai_credit"

// Get lists the last 400 days and, when a credit was entered, what has been spent from it.
func (h *Handler) Get(w http.ResponseWriter, r *http.Request) error {
	c := Credit{Rate: defaultRate}
	var raw []byte
	if err := h.DB.QueryRow(r.Context(), `SELECT coalesce((SELECT value FROM site_settings WHERE key=$1), '{}')`, creditKey).Scan(&raw); err != nil {
		return err
	}
	if err := json.Unmarshal(raw, &c); err != nil {
		return err
	}
	rows, err := h.DB.Query(r.Context(), `SELECT to_char(day,'YYYY-MM-DD'), kind, model, calls, failed, tokens_in, tokens_out FROM ai_usage ORDER BY day DESC, kind, model`)
	if err != nil {
		return err
	}
	defer rows.Close()
	now := time.Now().In(httpx.Bangkok)
	oldest := now.AddDate(0, 0, -399).Format(time.DateOnly)
	list, spent, first := []row{}, 0.0, ""
	for rows.Next() {
		var x row
		if err := rows.Scan(&x.Day, &x.Kind, &x.Model, &x.Calls, &x.Failed, &x.TokensIn, &x.TokensOut); err != nil {
			return err
		}
		var usd float64
		usd, x.Priced = cost(x.Model, x.Day, x.TokensIn, x.TokensOut)
		x.Baht = usd * c.Rate
		if base, free := strings.CutSuffix(x.Model, freeSuffix); free {
			full, _ := cost(base, x.Day, x.TokensIn, x.TokensOut)
			x.Free, x.Saved = true, full*c.Rate
		}
		first = x.Day
		if c.Since != "" && x.Day >= c.Since {
			spent += x.Baht
		}
		if x.Day >= oldest {
			list = append(list, x)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	choices := []option{}
	if h.choosable() {
		for _, o := range options {
			o.In, _ = cost(o.ID, now.Format(time.DateOnly), 1e6, 0)
			o.Out, _ = cost(o.ID, now.Format(time.DateOnly), 0, 1e6)
			choices = append(choices, o)
		}
	}
	m := h.current()
	if c.Since != "" {
		spent = max(0, spent-c.Before*c.Rate)
	}
	// Whole questions, unlike the calls above: one question may need two calls.
	var freeQ, paidQ int
	if err := h.DB.QueryRow(r.Context(), `SELECT count(*) FILTER (WHERE free), count(*) FILTER (WHERE NOT free) FROM chat_logs
		WHERE model<>'' AND created_at >= $1::text::date::timestamp AT TIME ZONE 'Asia/Bangkok'`, now.Format(time.DateOnly)).Scan(&freeQ, &paidQ); err != nil {
		return err
	}
	resting := ""
	if t := h.Choice.RestsUntil(); h.HasFree && !t.IsZero() {
		resting = t.In(httpx.Bangkok).Format("15:04")
	}
	return httpx.JSON(w, http.StatusOK, map[string]any{
		"free_down": h.HasFree && h.Choice.Down(), "free_rests_until": resting, "free_questions": freeQ, "paid_questions": paidQ,
		"today": now.Format(time.DateOnly), "first_day": first, "daily_cap": h.DailyCap,
		"mode": m.Mode, "free_model": m.Free, "paid_model": m.Paid, "has_free": h.HasFree, "options": choices,
		"credit": c, "spent": spent, "rows": list,
	})
}

// spentOn is what one day has cost so far, in dollars.
func (h *Handler) spentOn(ctx context.Context, day string) (usd float64, err error) {
	rows, err := h.DB.Query(ctx, `SELECT model, tokens_in, tokens_out FROM ai_usage WHERE day=$1::text::date`, day)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	for rows.Next() {
		var model string
		var in, out int64
		if err := rows.Scan(&model, &in, &out); err != nil {
			return 0, err
		}
		x, _ := cost(model, day, in, out)
		usd += x
	}
	return usd, rows.Err()
}

// PutCredit saves the credit.
func (h *Handler) PutCredit(w http.ResponseWriter, r *http.Request) error {
	var c Credit
	if err := httpx.Decode(w, r, &c); err != nil {
		return err
	}
	if c.Rate < 1 || c.Rate > 1000 {
		return httpx.BadRequest("อัตราแลกเปลี่ยนต้องอยู่ระหว่าง 1–1,000 บาทต่อดอลลาร์")
	}
	if c.Baht < 0 || c.Baht > 10_000_000 {
		return httpx.BadRequest("ยอดเครดิตต้องอยู่ระหว่าง 0–10,000,000 บาท")
	}
	today := time.Now().In(httpx.Bangkok).Format(time.DateOnly)
	if _, err := time.Parse(time.DateOnly, c.Since); err != nil || c.Since > today {
		return httpx.BadRequest("กรุณาเลือกวันที่ของยอดเครดิต ต้องไม่เป็นวันในอนาคต")
	}
	var raw []byte
	if err := h.DB.QueryRow(r.Context(), `SELECT coalesce((SELECT value FROM site_settings WHERE key=$1), '{}')`, creditKey).Scan(&raw); err != nil {
		return err
	}
	var old Credit
	json.Unmarshal(raw, &old)
	c.Before = 0
	if old.Baht == c.Baht && old.Since == c.Since { // only the rate was corrected
		c.Before = old.Before
	} else if c.Since == today {
		var err error
		if c.Before, err = h.spentOn(r.Context(), today); err != nil {
			return err
		}
	}
	b, _ := json.Marshal(c)
	if _, err := h.DB.Exec(r.Context(), `INSERT INTO site_settings(key, value) VALUES ($1,$2) ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`, creditKey, b); err != nil {
		return err
	}
	if u := auth.FromContext(r.Context()); u != nil {
		auth.Audit(r.Context(), h.DB, u.ID, "update", "setting:"+creditKey, 0, c)
	}
	return httpx.JSON(w, http.StatusOK, map[string]bool{"ok": true})
}
