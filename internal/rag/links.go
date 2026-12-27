package rag

import "context"

// pageOf finds the public page behind a document code. FAQ entries share the code of the article they
// were written from, so they lead there too. Only what visitors can open right now is returned.
const pageOf = `
	SELECT code, url, title, article FROM (
		SELECT doc_code AS code, '/articles/' || id AS url, coalesce(nullif(title->>$2,''), title->>'th') AS title, true AS article
		FROM knowledge WHERE deleted_at IS NULL AND status = 'published' AND (publish_at IS NULL OR publish_at <= now())
		UNION ALL
		SELECT coalesce(nullif(code,''), 'PLACE-' || id), '/places/' || id, coalesce(nullif(name->>$2,''), name->>'th'), false
		FROM places WHERE deleted_at IS NULL AND published AND (publish_at IS NULL OR publish_at <= now())
		UNION ALL
		SELECT 'EVENT-' || id, '/calendar#e' || id, coalesce(nullif(title->>$2,''), title->>'th'), false
		FROM events WHERE deleted_at IS NULL AND published AND (publish_at IS NULL OR publish_at <= now())
		UNION ALL
		SELECT 'SHOP-' || id, '/community/' || id, coalesce(nullif(name->>$2,''), name->>'th'), false
		FROM shops WHERE deleted_at IS NULL AND published AND (publish_at IS NULL OR publish_at <= now())
	) p WHERE code = ANY($1)`

type sitePage struct {
	url, title string
	article    bool
}

// linkSources points every source of a visitor answer at its page on this site. When no article is
// among the sources, the best matching article that was retrieved is offered as further reading; it is
// kept apart from the citations because the answer was not taken from it.
func (s *Service) linkSources(ctx context.Context, lang string, a *Answer) error {
	if a.Refused || a.General || len(a.Citations) == 0 {
		return nil
	}
	var codes []string
	for _, h := range append(append([]Hit{}, a.Citations...), a.Retrieved...) {
		codes = append(codes, h.DocCode)
	}
	rows, err := s.DB.Query(ctx, pageOf, codes, lang)
	if err != nil {
		return err
	}
	defer rows.Close()
	pages := map[string]sitePage{}
	for rows.Next() {
		var code string
		var p sitePage
		if err := rows.Scan(&code, &p.url, &p.title, &p.article); err != nil {
			return err
		}
		pages[code] = p
	}
	if err := rows.Err(); err != nil {
		return err
	}
	a.Citations, a.Related = withPages(a.Citations, a.Retrieved, pages)
	return nil
}

func withPages(cited, retrieved []Hit, pages map[string]sitePage) (out, related []Hit) {
	out = make([]Hit, len(cited))
	article := false
	for i, h := range cited {
		if p, ok := pages[h.DocCode]; ok {
			h.URL, h.Title = p.url, p.title
			article = article || p.article
		}
		out[i] = h
	}
	if article {
		return out, nil
	}
	for _, h := range retrieved {
		if p := pages[h.DocCode]; p.article {
			h.URL, h.Title = p.url, p.title
			return out, []Hit{h}
		}
	}
	return out, nil
}
