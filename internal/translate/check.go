package translate

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
)

var (
	tag      = regexp.MustCompile(`\{\{([^{}]*)\}\}`)
	styleTag = regexp.MustCompile(`^(?:/|br|(?:b|i|u|hl|s\d+|c-[\w-]+|f-[\w-]+|link=\S+)(?:,(?:b|i|u|hl|s\d+|c-[\w-]+|f-[\w-]+|link=\S+))*)$`)
	imageRef = regexp.MustCompile(`\]\([^)]*\)`)
	aside    = regexp.MustCompile(`\s*[（(]\s*(?:注|译注|译者注|Note|Translator['’]s note)\s*[:：][^（）()]*[）)]`)
	heading  = regexp.MustCompile(`(?m)^#{2,3} `)
)

// tidy repairs what can be repaired without asking again: names the model wrapped in formatting
// braces, its own notes to the reader, and the Chinese calendar put in place of the Thai one.
func tidy(src, lang, out string) string {
	out = tag.ReplaceAllStringFunc(out, func(m string) string {
		inner := m[2 : len(m)-2]
		switch {
		case strings.Contains(src, m):
			return m
		case styleTag.MatchString(inner):
			return ""
		}
		return inner
	})
	if !strings.Contains(src, "หมายเหตุ") {
		out = aside.ReplaceAllString(out, "")
	}
	if lang == "zh" {
		out = strings.ReplaceAll(out, "农历", "泰历")
	}
	return strings.TrimSpace(out)
}

// doubtful tells whether a translation is missing, lost formatting, or holds letters of a script
// that belongs to neither language.
func doubtful(src, lang, out string) bool {
	if strings.TrimSpace(out) == "" {
		return true
	}
	a, b := tag.FindAllString(src, -1), tag.FindAllString(out, -1)
	slices.Sort(a)
	slices.Sort(b)
	if !slices.Equal(a, b) || len(heading.FindAllString(src, -1)) != len(heading.FindAllString(out, -1)) {
		return true
	}
	plain := imageRef.ReplaceAllString(tag.ReplaceAllString(out, ""), "]")
	for _, r := range plain {
		if !unicode.IsLetter(r) || unicode.Is(unicode.Latin, r) || lang == "zh" && unicode.Is(unicode.Han, r) || lang == "th" && unicode.Is(unicode.Thai, r) {
			continue
		}
		if !strings.ContainsRune(src, r) || unicode.Is(unicode.Thai, r) {
			return true
		}
	}
	return false
}
