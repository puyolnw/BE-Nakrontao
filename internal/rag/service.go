package rag

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/reclover/sinakhontao/internal/auth"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/reclover/sinakhontao/internal/httpx"
)

// Evidence gate (scope 5.10): answer only when a chunk is semantically close enough OR shares a
// strong keyword match. The vector threshold depends on the embedder, so it is configurable.
//
// Measured on the demo corpus (th/zh/en): trigram word similarity is <= 0.13 for off-topic
// questions and >= 0.40 for on-topic ones in every language, so it is the primary signal.
// The offline hash embedder cannot separate Thai topics reliably, so with it a keyword match is
// mandatory; a real embedding model may also pass the gate on semantic similarity alone.
const MinKeywordSim = 0.30

type Service struct {
	DB          *pgxpool.Pool
	Retriever   *Retriever
	LLM         LLM
	Salt        string
	MinVecSim   float64 // 0 disables the semantic-only path (offline hash embedder)
	PerClient   *httpx.Limiter
	Daily       *httpx.DailyCap      // whole site, per UTC day
	ClientDaily *httpx.KeyedDailyCap // one visitor, per UTC day
	// TurnedAway, when set, counts questions refused for lack of capacity.
	TurnedAway func(ctx context.Context, reason string)

	indexMu   sync.Mutex
	indexedAt time.Time            // database clock at the start of the last successful index
	vecCache  map[string][]float32 // vectors of the last index, so an edit embeds only new text
	stale     atomic.Bool          // the last index attempt failed and must be retried
	slots     chan struct{}
	slotsOnce sync.Once
}

// MaxConcurrentLLM bounds simultaneous LLM calls so a burst cannot run up cost or exhaust memory (threat A4).
const MaxConcurrentLLM = 3

var ErrBusy = &httpx.Error{Status: http.StatusServiceUnavailable, Code: "busy", Message: "assistant is busy, please retry shortly"}

func (s *Service) acquire() (func(), bool) {
	s.slotsOnce.Do(func() { s.slots = make(chan struct{}, MaxConcurrentLLM) })
	select {
	case s.slots <- struct{}{}:
		return func() { <-s.slots }, true
	default:
		return nil, false
	}
}

func (s *Service) turnAway(ctx context.Context, reason string) {
	if s.TurnedAway != nil {
		s.TurnedAway(ctx, reason)
	}
}

type Answer struct {
	ID        int64  `json:"id,omitempty"`
	Lang      string `json:"lang,omitempty"` // the visitor's language, which may differ from the page's
	Answer    string `json:"answer"`
	Citations []Hit  `json:"citations"`
	Related   []Hit  `json:"related,omitempty"` // an article to read next when none was cited
	Retrieved []Hit  `json:"-"`                 // full ranked retrieval, used for research metrics
	Refused   bool   `json:"refused"`
	LatencyMS int    `json:"latency_ms"`
	// Screened marks a fixed reply to a forbidden or sensitive question; RetrieveMS is the search's share of LatencyMS.
	Screened   bool `json:"-"`
	Partial    bool `json:"-"` // the articles lack the particular detail asked for
	OffTopic   bool `json:"-"` // has nothing to do with the shrine or a visit
	RetrieveMS int  `json:"-"`
	// General marks an answer written without any source document, so the chat can label it.
	General bool `json:"general,omitempty"`
	// Suggestions are follow-up questions for the visitor chat; the research Ask path leaves them empty.
	Suggestions []string `json:"suggestions,omitempty"`
	// Topic is the Classify category of the question; the web app maps it to fixed in-site links.
	Topic string `json:"topic,omitempty"`
}

var refusals = map[string]string{
	"th": "ขออภัย ยังไม่มีข้อมูลที่ได้รับการตรวจสอบเพียงพอสำหรับคำถามนี้ กรุณาสอบถามเจ้าหน้าที่ศาลเจ้าหรือผู้นำชุมชน",
	"zh": "抱歉，目前没有足够的经过核实的资料回答这个问题。请咨询神祠工作人员或社区负责人。",
	"en": "Sorry, there is not enough verified information to answer this. Please ask the shrine staff or community leaders.",
}

// Ask retrieves evidence and generates an answer. It is shared by the chatbot and the eval runner.
func (s *Service) Ask(ctx context.Context, mode Mode, lang, question string, k int) (Answer, error) {
	return s.ask(ctx, systemPrompt, mode, lang, question, k)
}

func (s *Service) ask(ctx context.Context, system string, mode Mode, lang, question string, k int) (Answer, error) {
	start := time.Now()
	hits, err := s.Retriever.Retrieve(ctx, mode, lang, question, k)
	if err != nil {
		return Answer{}, err
	}
	a := Answer{Citations: hits, Retrieved: hits, RetrieveMS: int(time.Since(start).Milliseconds())}
	if a.Citations == nil {
		a.Citations = []Hit{}
	}
	if mode != ModeNone && !strongEnough(mode, hits, s.MinVecSim) {
		a.Answer, a.Refused = refusals[lang], true
		a.LatencyMS = int(time.Since(start).Milliseconds())
		return a, nil
	}
	var text string
	release, ok := s.acquire()
	if !ok {
		s.turnAway(ctx, "busy")
		return Answer{}, ErrBusy
	}
	defer release()
	if mode == ModeNone {
		text, err = s.LLM.Complete(ctx, system+"\n- No passages are given in this condition: answer from general knowledge, and say NO_ANSWER if unsure.",
			"<lang>"+langName(lang)+"</lang>\n<question>"+escapeForPrompt(question)+"</question>")
	} else {
		text, err = s.complete(ctx, lang, system, buildPrompt(lang, question, hits))
	}
	if err != nil {
		return Answer{}, err
	}
	text = upperMarks(text)
	if text == "" || strings.Contains(text, "NO_ANSWER") {
		a.Answer, a.Refused = refusals[lang], true
	} else {
		a.Answer = normalizeCitations(text)
		a.Citations = citedHits(a.Answer, hits, s.LLM.Name() == "extractive")
		s.Retriever.titlesIn(ctx, lang, a.Citations)
	}
	a.LatencyMS = int(time.Since(start).Milliseconds())
	return a, nil
}

var citationMark = regexp.MustCompile(`[\[【]\s*([A-Za-z][A-Za-z0-9-]*)\s*[\]】]`)

// normalizeCitations rewrites the variants models emit, such as 【K-001】 or [ K-001 ], to [K-001].
func normalizeCitations(s string) string {
	s = citationGroup.ReplaceAllStringFunc(s, func(m string) string {
		var b strings.Builder
		for _, id := range citationID.FindAllString(m, -1) {
			b.WriteString("[" + id + "]")
		}
		return b.String()
	})
	return citationMark.ReplaceAllString(s, "[$1]")
}

// citationGroup matches several ids in one bracket, such as [K-008, K-011], which some models emit.
var (
	citationGroup = regexp.MustCompile(`[\[【]\s*[A-Za-z][A-Za-z0-9-]*(?:\s*[,，;、]\s*[A-Za-z][A-Za-z0-9-]*)+\s*[\]】]`)
	citationID    = regexp.MustCompile(`[A-Za-z][A-Za-z0-9-]*`)
)

// citedHits keeps only the passages the answer actually relies on: those whose id appears as
// [DOC-CODE] in the generated text, or the quoted first passage for the extractive fallback.
func citedHits(answer string, hits []Hit, extractive bool) []Hit {
	if extractive && len(hits) > 0 {
		return hits[:1]
	}
	var out []Hit
	seen := map[string]bool{}
	for _, h := range hits {
		if !seen[h.DocCode] && strings.Contains(answer, "["+h.DocCode+"]") {
			seen[h.DocCode] = true
			out = append(out, h)
		}
	}
	if out == nil {
		return []Hit{}
	}
	return out
}

func strongEnough(mode Mode, hits []Hit, minVec float64) bool {
	for _, h := range hits {
		if h.KwSim >= MinKeywordSim {
			return true
		}
		// Vector-only research modes have no keyword signal; fall back to the vector threshold.
		vecFloor := minVec
		if vecFloor == 0 && mode != ModeHybrid {
			vecFloor = 0.25
		}
		if vecFloor > 0 && h.VecSim >= vecFloor {
			return true
		}
	}
	return false
}

func (s *Service) Chat(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		SessionID string `json:"session_id"`
		Lang      string `json:"lang"`
		Question  string `json:"question"`
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	in.Question = strings.TrimSpace(in.Question)
	if n := utf8.RuneCountInString(in.Question); n < 2 || n > 500 {
		return httpx.BadRequest("question must be 2-500 characters")
	}
	if in.Lang != "zh" && in.Lang != "en" {
		in.Lang = "th"
	}
	if len(in.SessionID) < 8 || len(in.SessionID) > 64 {
		return httpx.BadRequest("invalid session_id")
	}
	visitor := httpx.HashIP(s.Salt, httpx.ClientIP(r))
	if !s.PerClient.Allow(visitor) {
		return httpx.TooMany()
	}
	// PII never leaves for the LLM provider, and only the redacted text is logged.
	question := RedactPII(in.Question)
	in.Lang = detectLang(question, in.Lang)
	tctx, tr := withTrace(r.Context())
	var a Answer
	if reply, ok := screen(in.Lang, question); ok {
		a = Answer{Answer: reply, Refused: true, Screened: true}
	} else {
		if !s.ClientDaily.Allow(visitor) {
			s.turnAway(tctx, "visitor_limit")
			return &httpx.Error{Status: http.StatusTooManyRequests, Code: "daily_limit", Message: "daily question limit reached, please try tomorrow"}
		}
		if !s.Daily.Take() {
			s.turnAway(tctx, "site_limit")
			return &httpx.Error{Status: http.StatusServiceUnavailable, Code: "quota", Message: "daily AI quota reached, please try tomorrow"}
		}
		ctx, cancel := context.WithTimeout(tctx, 60*time.Second)
		defer cancel()
		var err error
		if a, err = s.chatAnswer(ctx, in.Lang, question); err != nil {
			return err
		}
	}
	if a.Citations == nil {
		a.Citations = []Hit{} // a refusal has none; the column is NOT NULL
	}
	if err := s.linkSources(r.Context(), in.Lang, &a); err != nil {
		slog.Warn("chat source links", "err", err) // the answer is still good without links
	}
	cites, _ := json.Marshal(a.Citations)
	category := Classify(question)
	used := tr.total()
	a.Lang = in.Lang
	if !a.Refused {
		a.Topic = category
	}
	err := s.DB.QueryRow(r.Context(), `INSERT INTO chat_logs(session_id, lang, question, answer, citations, refused, category, latency_ms,
			trace, outcome, model, free, prompt_version, retrieve_ms, tokens_in, tokens_out, tokens_thinking, retrieval)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18) RETURNING id`,
		in.SessionID, in.Lang, question, RedactPII(a.Answer), cites, a.Refused, category, a.LatencyMS,
		tr.id, a.outcome(), used.Model, used.Free, promptVersion, a.RetrieveMS, used.In, used.Out, used.Thinking, retrievalJSON(a.Retrieved)).Scan(&a.ID)
	if err != nil {
		return err
	}
	return httpx.JSON(w, http.StatusOK, a)
}

func (s *Service) Feedback(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathID(r)
	if err != nil {
		return err
	}
	var in struct {
		SessionID string `json:"session_id"`
		Helpful   bool   `json:"helpful"`
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	tag, err := s.DB.Exec(r.Context(), `UPDATE chat_logs SET helpful=$3 WHERE id=$1 AND session_id=$2`, id, in.SessionID, in.Helpful)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return httpx.NotFound()
	}
	return httpx.JSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// indexSources selects everything the assistant may answer from, as published on the site:
// knowledge, FAQ, places, events and shops (scope 5.5, 5.11). Opening hours, fees and dates live in
// their own columns; they form a separate facts field that Reindex repeats in every chunk of the row,
// because retrieval keeps only one chunk per document.
const indexSources = `
	SELECT k.doc_code, l.key, k.kind, coalesce(k.title->>l.key, k.title->>'th'), '', l.value, k.source
	FROM knowledge k, jsonb_each_text(k.body) l
	WHERE k.deleted_at IS NULL AND k.status = 'published' AND (k.publish_at IS NULL OR k.publish_at <= now()) AND l.value <> ''
	UNION ALL
	SELECT coalesce(nullif(f.doc_code,''), 'FAQ-' || f.id), l.key, 'faq', f.question->>l.key, '', (f.question->>l.key) || E'\n' || l.value, 'FAQ'
	FROM faq f, jsonb_each_text(f.answer) l
	WHERE f.deleted_at IS NULL AND f.published AND (f.publish_at IS NULL OR f.publish_at <= now()) AND l.value <> '' AND coalesce(f.question->>l.key, '') <> ''
	UNION ALL
	SELECT coalesce(nullif(p.code,''), 'PLACE-' || p.id), l.key, 'place', coalesce(p.name->>l.key, p.name->>'th'),
		concat_ws(E'\n',
			CASE l.key WHEN 'zh' THEN '开放时间：' WHEN 'en' THEN 'Opening hours: ' ELSE 'เวลาเปิด: ' END || coalesce(nullif(p.open_hours->>l.key,''), nullif(p.open_hours->>'th','')),
			CASE l.key WHEN 'zh' THEN '门票：' WHEN 'en' THEN 'Admission: ' ELSE 'ค่าเข้าชม: ' END || coalesce(nullif(p.fee->>l.key,''), nullif(p.fee->>'th','')),
			CASE l.key WHEN 'zh' THEN '建议停留（分钟）：' WHEN 'en' THEN 'Suggested visit (minutes): ' ELSE 'เวลาเยี่ยมชมที่แนะนำ (นาที): ' END || nullif(p.visit_minutes,0)), l.value, p.source
	FROM places p, jsonb_each_text(p.description) l
	WHERE p.deleted_at IS NULL AND p.published AND (p.publish_at IS NULL OR p.publish_at <= now()) AND l.value <> ''
	UNION ALL
	SELECT 'EVENT-' || e.id, l.key, 'event', coalesce(e.title->>l.key, e.title->>'th'),
		concat_ws(E'\n',
			CASE l.key WHEN 'zh' THEN '日期（公历，泰国时间）：' WHEN 'en' THEN 'Date (CE, Thai time): ' ELSE 'วันที่ (ค.ศ. เวลาไทย): ' END
				|| to_char(e.starts_at AT TIME ZONE 'Asia/Bangkok', w.f) || ' – ' || to_char(e.ends_at AT TIME ZONE 'Asia/Bangkok', w.f),
			CASE l.key WHEN 'zh' THEN '泰历：' WHEN 'en' THEN 'Thai lunar date: ' ELSE 'วันทางจันทรคติ: ' END || coalesce(nullif(e.lunar->>l.key,''), nullif(e.lunar->>'th','')),
			CASE WHEN e.cancelled THEN CASE l.key WHEN 'zh' THEN '状态：该活动已取消，不会在上述日期举行。' WHEN 'en' THEN 'Status: CANCELLED. This event will not take place on the date above.' ELSE 'สถานะ: ยกเลิกแล้ว งานนี้ไม่จัดตามวันที่ระบุข้างต้น' END END,
			CASE WHEN NOT e.cancelled THEN CASE e.date_status
				WHEN 'pending' THEN CASE l.key WHEN 'zh' THEN '具体日期尚未公布，目前只知道大致月份。' WHEN 'en' THEN 'The exact day has not been announced; only the months are known.' ELSE 'ยังไม่ประกาศวันที่แน่นอน รู้เพียงช่วงเดือน' END
				WHEN 'estimated' THEN CASE l.key WHEN 'zh' THEN '此日期为按惯例推算，须以社区公告为准。' WHEN 'en' THEN 'This date is an estimate from local custom; the community has yet to confirm it.' ELSE 'วันที่นี้เป็นการคาดการณ์ตามธรรมเนียม ต้องรอชุมชนประกาศยืนยัน' END
			END END,
			CASE WHEN e.all_day AND NOT e.cancelled AND e.date_status <> 'pending' THEN CASE l.key WHEN 'zh' THEN '具体时间尚未公布。' WHEN 'en' THEN 'Clock times have not been announced.' ELSE 'ยังไม่ประกาศเวลา' END END),
		concat_ws(E'\n', l.value, nullif(e.preparation->>l.key,'')), e.source
	FROM events e, jsonb_each_text(e.description) l,
		LATERAL (SELECT CASE WHEN e.date_status = 'pending' THEN 'YYYY-MM' WHEN e.all_day THEN 'YYYY-MM-DD' ELSE 'YYYY-MM-DD HH24:MI' END AS f) w
	WHERE e.deleted_at IS NULL AND e.published AND (e.publish_at IS NULL OR e.publish_at <= now()) AND l.value <> ''
	UNION ALL
	SELECT 'SHOP-' || h.id, l.key, 'shop', coalesce(h.name->>l.key, h.name->>'th'), '',
		concat_ws(E'\n', nullif(h.products->>l.key,''),
			CASE l.key WHEN 'zh' THEN '价格（泰铢）：' WHEN 'en' THEN 'Price (THB): ' ELSE 'ราคา (บาท): ' END
				|| coalesce(h.price_from, h.price_to)
				|| CASE WHEN h.price_from <> h.price_to THEN '-' || h.price_to ELSE '' END
				|| coalesce(' / ' || nullif(coalesce(nullif(h.price_unit->>l.key,''), h.price_unit->>'th'),''), ''),
			CASE WHEN h.ships THEN CASE l.key WHEN 'zh' THEN '可邮寄' WHEN 'en' THEN 'Postal delivery available' ELSE 'ส่งทางไปรษณีย์ได้' END END,
			l.value, nullif(h.how_to_buy->>l.key,'')), ''
	FROM shops h, jsonb_each_text(h.description) l
	WHERE h.deleted_at IS NULL AND h.published AND (h.publish_at IS NULL OR h.publish_at <= now()) AND l.value <> ''`

// scheduledDue reports whether any indexed row reached its publish time since the last index.
const scheduledDue = `SELECT EXISTS (
	SELECT 1 FROM (
		SELECT publish_at FROM knowledge UNION ALL SELECT publish_at FROM faq UNION ALL SELECT publish_at FROM places
		UNION ALL SELECT publish_at FROM events UNION ALL SELECT publish_at FROM shops) x
	WHERE publish_at > $1 AND publish_at <= now())`

// KeepIndexFresh indexes scheduled content once it goes live and retries a failed index, until ctx ends.
func (s *Service) KeepIndexFresh(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		s.indexMu.Lock()
		last := s.indexedAt
		s.indexMu.Unlock()
		due := s.stale.Load()
		if !due {
			if err := s.DB.QueryRow(ctx, scheduledDue, last).Scan(&due); err != nil {
				slog.Error("schedule check failed", "err", err)
				continue
			}
		}
		if due {
			if err := s.Reindex(ctx); err != nil {
				slog.Error("scheduled reindex failed", "err", err)
			}
		}
	}
}

// Reindex rebuilds kb_chunks from published content.
// The knowledge base is small (hundreds of docs), so a full rebuild is simpler and safer than diffing.
func (s *Service) Reindex(ctx context.Context) error {
	s.indexMu.Lock()
	defer s.indexMu.Unlock()
	err := s.reindex(ctx)
	s.stale.Store(err != nil)
	return err
}

var (
	articleImage = regexp.MustCompile(`!\[([^\]]*)\]\([^)]+\)`)
	articleTag   = regexp.MustCompile(`\{\{[^{}]*\}\}`)
	articleBlock = regexp.MustCompile(`(?m)^[ \t]*(?:###? |> |!tip |---+[ \t]*$|\\)?(?:\{:(?:center|right)\} *)?`)
)

// plainArticle removes the article editor's formatting (web/src/lib/rich.ts) so the model reads only the words.
func plainArticle(s string) string {
	s = articleImage.ReplaceAllString(s, "$1")
	s = strings.ReplaceAll(s, "{{br}}", "\n")
	s = articleTag.ReplaceAllString(s, "")
	return articleBlock.ReplaceAllString(s, "")
}

func (s *Service) reindex(ctx context.Context) error {
	var startedAt time.Time
	if err := s.DB.QueryRow(ctx, `SELECT now()`).Scan(&startedAt); err != nil {
		return err
	}
	type doc struct{ code, lang, kind, title, facts, body, source string }
	var docs []doc
	rows, err := s.DB.Query(ctx, indexSources)
	if err != nil {
		return err
	}
	for rows.Next() {
		var d doc
		if err := rows.Scan(&d.code, &d.lang, &d.kind, &d.title, &d.facts, &d.body, &d.source); err != nil {
			rows.Close()
			return err
		}
		docs = append(docs, d)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	type chunk struct {
		doc
		content string
	}
	var chunks []chunk
	for _, d := range docs {
		for _, c := range Chunk(plainArticle(d.body)) {
			chunks = append(chunks, chunk{d, strings.TrimSpace(d.facts + "\n" + c)})
		}
	}
	texts := make([]string, len(chunks))
	for i, c := range chunks {
		texts[i] = c.title + "\n" + c.content
	}
	vectors, err := embedNew(ctx, s.Retriever.Embedder, texts, s.vecCache)
	if err != nil {
		return err
	}
	s.vecCache = vectors

	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `DELETE FROM kb_chunks`); err != nil {
		return err
	}
	for i, c := range chunks {
		if _, err := tx.Exec(ctx, `INSERT INTO kb_chunks(doc_code, lang, kind, title, content, source, embedding) VALUES ($1,$2,$3,$4,$5,$6,$7::vector)`,
			c.code, c.lang, c.kind, c.title, c.content, c.source, vectorLiteral(vectors[texts[i]])); err != nil {
			return err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	s.indexedAt = startedAt
	slog.Info("knowledge base reindexed", "docs", len(docs), "chunks", len(chunks), "embedder", s.Retriever.Embedder.Name())
	return nil
}

// embedNew returns a vector for every text, calling the embedder only for texts missing from cache.
func embedNew(ctx context.Context, e Embedder, texts []string, cache map[string][]float32) (map[string][]float32, error) {
	out := make(map[string][]float32, len(texts))
	var missing []string
	for _, t := range texts {
		if _, done := out[t]; done {
			continue
		}
		out[t] = cache[t]
		if out[t] == nil {
			missing = append(missing, t)
		}
	}
	for i := 0; i < len(missing); i += 64 {
		batch := missing[i:min(i+64, len(missing))]
		vecs, err := e.Embed(ctx, batch)
		if err != nil {
			return nil, err
		}
		for j, t := range batch {
			out[t] = vecs[j]
		}
	}
	return out, nil
}

// ReindexAsync is the hook used after CMS edits; it detaches from the request context.
func (s *Service) ReindexAsync(_ context.Context) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		if err := s.Reindex(ctx); err != nil && !errors.Is(err, context.Canceled) {
			slog.Error("reindex failed", "err", err)
		}
	}()
}

func (s *Service) ReindexHandler(w http.ResponseWriter, r *http.Request) error {
	if err := s.Reindex(r.Context()); err != nil {
		return err
	}
	var n int
	s.DB.QueryRow(r.Context(), `SELECT count(*) FROM kb_chunks`).Scan(&n)
	if u := auth.FromContext(r.Context()); u != nil {
		auth.Audit(r.Context(), s.DB, u.ID, "reindex", "ai", 0, map[string]int{"chunks": n})
	}
	return httpx.JSON(w, http.StatusOK, map[string]int{"chunks": n})
}

// Purge deletes chat logs and visit statistics older than the retention period (threat A5, PDPA).
func Purge(ctx context.Context, db *pgxpool.Pool, days int) {
	db.Exec(ctx, `DELETE FROM chat_logs WHERE created_at < now() - make_interval(days => $1)`, days)
	db.Exec(ctx, `DELETE FROM ai_calls WHERE created_at < now() - make_interval(days => $1)`, days)
	db.Exec(ctx, `DELETE FROM page_views WHERE created_at < now() - make_interval(days => $1)`, days)
	db.Exec(ctx, `DELETE FROM app_events WHERE created_at < now() - make_interval(days => $1)`, days)
	db.Exec(ctx, `DELETE FROM sessions WHERE expires_at < now()`)
}

// Classify assigns a coarse topic to a question for the popular-categories report (scope 9.6).
func Classify(q string) string {
	q = strings.ToLower(q)
	topics := []struct {
		name  string
		words []string
	}{
		{"ritual", []string{"ไหว้", "สักการะ", "บูชา", "ของไหว้", "ขอพร", "แก้บน", "พิธี", "祭拜", "拜", "供品", "祈福", "仪式", "worship", "offering", "pray", "ritual"}},
		{"history", []string{"คือใคร", "เป็นใคร", "是谁", "who is", "who was", "ประวัติ", "ตำนาน", "ความเป็นมา", "โบราณ", "历史", "传说", "来历", "history", "legend", "origin"}},
		{"event", []string{"งาน", "เทศกาล", "วันไหน", "ประเพณี", "节日", "活动", "庆典", "festival", "event", "when", "เมื่อไร", "เมื่อไหร่", "什么时候", "几月"}},
		{"travel", []string{"เดินทาง", "ไปยังไง", "ที่จอดรถ", "เปิด", "ปิด", "เส้นทาง", "交通", "怎么去", "开放", "路线", "how to get", "get there", "how do i get", "open", "route", "parking", "ที่ไหน", "อยู่ไหน", "จอดรถ", "在哪", "哪里", "where", "停车"}},
		{"community", []string{"ร้าน", "อาหาร", "ที่พัก", "สินค้า", "ของฝาก", "餐", "住宿", "特产", "商店", "food", "shop", "hotel", "souvenir", "ราคา", "ซื้อ", "价格", "price", "buy"}},
	}
	for _, t := range topics {
		for _, w := range t.words {
			if strings.Contains(q, w) {
				return t.name
			}
		}
	}
	return "other"
}
