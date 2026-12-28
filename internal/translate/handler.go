package translate

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/reclover/sinakhontao/internal/httpx"
	"github.com/reclover/sinakhontao/internal/rag"
)

type Handler struct {
	LLM     rag.LLM
	Limiter *httpx.Limiter
}

type Request struct {
	SourceLang  string            `json:"source_lang"`
	TargetLangs []string          `json:"target_langs"`
	Fields      map[string]string `json:"fields"`
	// Current is the translation being replaced; its spelling of names is kept.
	Current map[string]map[string]string `json:"current"`
}

type Response struct {
	Translations map[string]map[string]string `json:"translations"`
	Provider     string                       `json:"provider"`
	Doubts       []string                     `json:"doubts"` // fields a person should read before publishing
}

var validLangs = map[string]string{
	"th": "Thai",
	"zh": "Simplified Chinese",
	"en": "English",
}

const systemPrompt = `You are a bilingual cultural translator for Ban Mueang Tao (บ้านเมืองเตา) and Chao Pho Si Nakhon Tao Shrine (ศาลเจ้าพ่อศรีนครเตา), Maha Sarakham, Thailand.
Translate the given JSON map of fields accurately, naturally, and respectfully into the requested target languages.

Standard terminology (MUST follow consistently):
- เจ้าพ่อศรีนครเตา -> zh: "西那空涛神", en: "Chao Pho Si Nakhon Tao"
- ศาลเจ้าพ่อศรีนครเตา -> zh: "西那空涛神祠", en: "Chao Pho Si Nakhon Tao Shrine"
- บ้านเมืองเตา -> zh: "孟涛村", en: "Ban Mueang Tao"
- อำเภอพยัคฆภูมิพิสัย จังหวัดมหาสารคาม -> zh: "玛哈沙拉堪府帕亚卡普米披赛县", en: "Phayakkhaphum Phisai, Maha Sarakham"
- ดาบแสนตอ -> zh: "十万桩宝剑", en: "Daab Saen To"
- หนองเตาเหล็ก -> zh: "铁炉塘", en: "Nong Tao Lek"
- หนองส้มโฮง -> zh: "颂洪圣塘", en: "Nong Som Hong"
- นางเทียม -> zh: "纳添（女灵媒）", en: "Nang Thiam (ritual medium)"
- จ้ำ / จ้ำโน่ -> zh: "占（世袭仪式主持人）", en: "Cham (hereditary ritual master)"
- งานประเพณีบุญเดือนสี่ -> zh: "泰历四月祭祀大典", en: "Bun Duean Si Annual Festival"
- พานบายศรี -> zh: "拜师盘", en: "Baisi offering tray"
- ข้าวเขิบ -> zh: "考克脆米片", en: "Khao Khoep Crispy Rice Crackers"
- เดือนสาม, เดือนสี่ (Thai lunar months) -> zh: "泰历三月", "泰历四月", never "农历"
- มรดกภูมิปัญญาทางวัฒนธรรมของชาติ -> zh: "泰国国家级非物质文化遗产", en: "National Intangible Cultural Heritage"

Rules:
1. Preserve paragraph breaks (\n\n), headings (## / ###), quotes (> ), tip lines (!tip ), and numbered/bulleted lists (- / 1.).
   Keep formatting tags exactly as written and around the matching translated words: {{...}}text{{/}}, {{br}}, {:center} and {:right} at the start of a line, and --- lines. Never translate or remove what is inside {{ }}, and never put {{ }} around anything that does not have it in the source. Keep the same number of headings and paragraphs.
2. If you see an inline image tag such as ![caption](/uploads/abc.jpg "left 50"), translate ONLY the caption inside [...] and keep everything inside (...) 100% identical.
3. Never translate into another script or leave untranslated source words unless they are proper names transliterated naturally.
4. Translate only what is written. Never add facts, qualities, prices or conditions (for example "free") that the source does not state, and never leave any out.
5. If "current_translation" is given, keep its personal, place and product names in full, exactly as they are; translate everything else afresh from the source.
6. Never add notes, explanations or alternatives of your own.
7. Return ONLY valid JSON with no commentary or markdown outside JSON, shaped strictly as:
{ "<fieldKey>": { "<langCode>": "<translated text>" } }`

func (h *Handler) Translate(w http.ResponseWriter, r *http.Request) error {
	if h.Limiter != nil && !h.Limiter.Allow(httpx.ClientIP(r)) {
		return httpx.TooMany()
	}
	if h.LLM == nil || h.LLM.Name() == "extractive" {
		return &httpx.Error{Status: http.StatusServiceUnavailable, Code: "not_configured", Message: "ระบบแปลอัตโนมัติยังไม่เปิดใช้งาน แจ้งผู้ดูแลระบบ หรือกรอกคำแปลเองได้"}
	}
	var req Request
	if err := httpx.Decode(w, r, &req); err != nil {
		return err
	}
	src := strings.TrimSpace(strings.ToLower(req.SourceLang))
	if src == "" {
		src = "th"
	}
	if _, ok := validLangs[src]; !ok {
		return httpx.BadRequest("unsupported source_lang")
	}
	targets := req.TargetLangs
	if len(targets) == 0 {
		for _, l := range []string{"zh", "en"} {
			if l != src {
				targets = append(targets, l)
			}
		}
	}
	cleanTargets := make([]string, 0, len(targets))
	seen := map[string]bool{}
	for _, t := range targets {
		t = strings.TrimSpace(strings.ToLower(t))
		if _, ok := validLangs[t]; !ok {
			return httpx.BadRequest("unsupported target language: " + t)
		}
		if t != src && !seen[t] {
			seen[t] = true
			cleanTargets = append(cleanTargets, t)
		}
	}
	if len(cleanTargets) == 0 {
		return httpx.BadRequest("at least one target language different from source_lang is required")
	}
	if len(req.Fields) == 0 || len(req.Fields) > 60 {
		return httpx.BadRequest("fields must contain 1-60 items")
	}
	nonEmpty := map[string]string{}
	totalRunes := 0
	for k, v := range req.Fields {
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if k == "" || len(k) > 80 {
			return httpx.BadRequest("invalid field key")
		}
		if v == "" {
			continue
		}
		totalRunes += utf8.RuneCountInString(v)
		nonEmpty[k] = v
	}
	if totalRunes > 25000 {
		return httpx.BadRequest("total text exceeds 25,000 characters")
	}
	if len(nonEmpty) == 0 {
		return httpx.BadRequest("no non-empty fields to translate")
	}

	// Within the server's own 90 s limit; a second attempt is only made while there is time for it.
	ctx, cancel := context.WithTimeout(r.Context(), 80*time.Second)
	defer cancel()
	start := time.Now()
	done, err := h.ask(ctx, src, cleanTargets, nonEmpty, req.Current)
	if err != nil {
		return err
	}
	doubts := []string{}
	for _, k := range slices.Sorted(maps.Keys(nonEmpty)) {
		if h.good(nonEmpty[k], cleanTargets, done[k]) {
			continue
		}
		if time.Since(start) < 40*time.Second {
			// Alone, a field is far more likely to come back whole.
			again, err := h.ask(ctx, src, cleanTargets, map[string]string{k: nonEmpty[k]}, req.Current)
			if err != nil {
				return err
			}
			if h.good(nonEmpty[k], cleanTargets, again[k]) || len(done[k]) == 0 {
				done[k] = again[k]
			}
		}
		if !h.good(nonEmpty[k], cleanTargets, done[k]) {
			doubts = append(doubts, k)
		}
	}
	empty := true
	for _, langs := range done {
		empty = empty && len(langs) == 0
	}
	if empty {
		return &httpx.Error{Status: http.StatusBadGateway, Code: "translate_parse_failed", Message: "AI ส่งคำแปลกลับมาไม่ครบ ลองกดแปลอีกครั้ง"}
	}
	return httpx.JSON(w, http.StatusOK, Response{Translations: done, Provider: h.LLM.Name(), Doubts: doubts})
}

func (h *Handler) good(src string, targets []string, out map[string]string) bool {
	for _, lang := range targets {
		if doubtful(src, lang, out[lang]) {
			return false
		}
	}
	return true
}

// ask translates the fields in one request. A reply that cannot be read gives an empty result, not an error.
func (h *Handler) ask(ctx context.Context, src string, targets []string, fields map[string]string, current map[string]map[string]string) (map[string]map[string]string, error) {
	payload := map[string]any{"source_lang": src, "target_langs": targets, "fields": fields}
	old := map[string]map[string]string{}
	for k := range fields {
		if len(current[k]) > 0 {
			old[k] = current[k]
		}
	}
	if len(old) > 0 {
		payload["current_translation"] = old
	}
	b, _ := json.Marshal(payload)
	raw, err := h.LLM.Complete(ctx, systemPrompt, "Translate this JSON:\n"+string(b))
	if errors.Is(err, rag.ErrBusy) {
		return nil, httpx.TooMany()
	}
	if err != nil {
		slog.Warn("translation failed", "err", err)
		return nil, &httpx.Error{Status: http.StatusBadGateway, Code: "translate_failed", Message: "เรียกบริการแปลภาษาไม่สำเร็จ ลองใหม่อีกครั้ง"}
	}
	out, err := parseJSONResponse(raw, fields, targets)
	if err != nil {
		slog.Warn("translation reply not understood", "err", err)
		return map[string]map[string]string{}, nil
	}
	for k, langs := range out {
		for lang, text := range langs {
			langs[lang] = tidy(fields[k], lang, text)
		}
	}
	return out, nil
}

func parseJSONResponse(raw string, srcFields map[string]string, targets []string) (map[string]map[string]string, error) {
	s := strings.TrimSpace(raw)
	if idx := strings.Index(s, "{"); idx >= 0 {
		if end := strings.LastIndex(s, "}"); end > idx {
			s = s[idx : end+1]
		}
	}
	// Unwrap {"translations": {...}} or {"fields": {...}} if the model added an envelope.
	var generic map[string]json.RawMessage
	if err := json.Unmarshal([]byte(s), &generic); err != nil {
		return nil, err
	}
	for _, envelope := range []string{"translations", "fields"} {
		inner, ok := generic[envelope]
		if _, asked := srcFields[envelope]; !ok || asked {
			continue
		}
		generic = nil
		if err := json.Unmarshal(inner, &generic); err != nil {
			return nil, err
		}
	}

	out := make(map[string]map[string]string, len(srcFields))
	for k := range srcFields {
		out[k] = map[string]string{}
	}

	// Format A (preferred): { "<field>": { "<lang>": "<text>" } }
	matchedAny := false
	for k := range srcFields {
		rawField, ok := generic[k]
		if !ok {
			continue
		}
		// Asked for one language, some models leave the language level out: { "<field>": "<text>" }
		var flat string
		if len(targets) == 1 && json.Unmarshal(rawField, &flat) == nil {
			if flat = strings.TrimSpace(flat); flat != "" {
				out[k][targets[0]] = flat
				matchedAny = true
			}
			continue
		}
		var langMap map[string]string
		if err := json.Unmarshal(rawField, &langMap); err != nil {
			continue
		}
		for _, lang := range targets {
			if val := strings.TrimSpace(langMap[lang]); val != "" {
				out[k][lang] = val
				matchedAny = true
			}
		}
	}
	if matchedAny {
		return out, nil
	}

	// Format B (flipped): { "<lang>": { "<field>": "<text>" } }
	for _, lang := range targets {
		rawLang, ok := generic[lang]
		if !ok {
			continue
		}
		var fieldMap map[string]string
		if err := json.Unmarshal(rawLang, &fieldMap); err != nil {
			continue
		}
		for k := range srcFields {
			if val := strings.TrimSpace(fieldMap[k]); val != "" {
				out[k][lang] = val
				matchedAny = true
			}
		}
	}
	if !matchedAny {
		return nil, errors.New("no matching field translations in JSON response")
	}
	return out, nil
}
