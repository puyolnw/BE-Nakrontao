package rag

import "testing"

func TestPlainArticleKeepsOnlyWords(t *testing.T) {
	in := "## {:center} หัวข้อ\n\n{{b,s24,c-red}}ธูป{{/}} 3 ดอก{{br}}ต่อคน\n\n![ภาพศาล](/uploads/a.jpg \"left 50\")\n\n---\n\n!tip แต่งกายสุภาพ\n\n- **ดอกไม้**\n\n\\2569. ปีนี้"
	want := "หัวข้อ\n\nธูป 3 ดอก\nต่อคน\n\nภาพศาล\n\n\n\nแต่งกายสุภาพ\n\n- **ดอกไม้**\n\n2569. ปีนี้"
	if got := plainArticle(in); got != want {
		t.Fatalf("got %q\nwant %q", got, want)
	}
}
