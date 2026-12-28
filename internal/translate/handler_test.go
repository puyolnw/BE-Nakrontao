package translate

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

type mockLLM struct {
	name string
	resp string
	err  error
}

func (m *mockLLM) Complete(_ context.Context, _, _ string) (string, error) {
	return m.resp, m.err
}
func (m *mockLLM) Name() string { return m.name }

func TestTranslateSuccessAndFencedJSON(t *testing.T) {
	h := &Handler{
		LLM: &mockLLM{
			name: "mock-gemini",
			resp: "Here is the translation:\n```json\n{\"title\": {\"zh\": \"西那空涛神祠\", \"en\": \"Chao Pho Si Nakhon Tao Shrine\"}, \"body\": {\"zh\": \"孟涛村\", \"en\": \"Ban Mueang Tao\"}}\n```",
		},
	}
	body := `{"source_lang":"th","target_langs":["zh","en"],"fields":{"title":"ศาลเจ้าพ่อศรีนครเตา","body":"บ้านเมืองเตา"}}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/translate", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	if err := h.Translate(rec, req); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var out Response
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if out.Provider != "mock-gemini" {
		t.Fatalf("provider=%q", out.Provider)
	}
	if out.Translations["title"]["zh"] != "西那空涛神祠" || out.Translations["title"]["en"] != "Chao Pho Si Nakhon Tao Shrine" {
		t.Fatalf("unexpected translations: %+v", out.Translations)
	}
}

func TestTranslateValidation(t *testing.T) {
	h := &Handler{LLM: &mockLLM{name: "extractive"}}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/translate", bytes.NewBufferString(`{"fields":{"title":"ทดสอบ"}}`))
	rec := httptest.NewRecorder()
	if err := h.Translate(rec, req); err == nil {
		t.Fatal("expected error when LLM is extractive")
	}

	h2 := &Handler{LLM: &mockLLM{name: "gemini"}}
	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/admin/translate", bytes.NewBufferString(`{"source_lang":"fr","fields":{"title":"x"}}`))
	rec2 := httptest.NewRecorder()
	if err := h2.Translate(rec2, req2); err == nil {
		t.Fatal("expected error for unsupported source_lang")
	}
}

// Shapes that models have really sent back.
func TestParseShapes(t *testing.T) {
	src := map[string]string{"question": "x"}
	for _, raw := range []string{
		`{"question":{"en":"Where?"}}`,
		`{"fields":{"question":{"en":"Where?"}}}`,
		`{"translations":{"question":{"en":"Where?"}}}`,
		`{"fields":{"question":{"en":"Where?"}},"source_lang":"th"}`,
		`{"en":{"question":"Where?"}}`,
		`{"question":"Where?"}`,
	} {
		out, err := parseJSONResponse(raw, src, []string{"en"})
		if err != nil || out["question"]["en"] != "Where?" {
			t.Errorf("%s: %v %v", raw, out, err)
		}
	}
}
