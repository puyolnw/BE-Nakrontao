package rag

import (
	"regexp"
	"strings"
)

// Thai names have no single spelling in Latin letters. Visitors copy whichever one they saw, and a
// one-letter difference ("Muang" for "Mueang") is enough for the search to find nothing.
var (
	deityTitle = regexp.MustCompile(`(?i)\b(?:chao|jao|chow|jow)[ -]?(?:phor|pho|por|poh|po)\b`)
	deityName  = regexp.MustCompile(`(?i)\b(?:sri|sii|si|see)[ -]?na(?:kh|k)[ao]r?n[ -]?t(?:ao|aow|au)\b`)
	placeName  = regexp.MustCompile(`(?i)\bm(?:ueang|uang|ueng|eang|euang|uaeng|ung)[ -]?t(?:ao|aow|au)\b`)
)

// standardNames rewrites those spellings to the ones the site's articles use.
func standardNames(question string) string {
	if deityName.MatchString(question) {
		question = deityTitle.ReplaceAllString(question, "Chao Pho")
		question = deityName.ReplaceAllString(question, "Si Nakhon Tao")
	}
	return placeName.ReplaceAllString(question, "Mueang Tao")
}

var (
	hanText   = regexp.MustCompile(`\p{Han}`)
	thaiText  = regexp.MustCompile(`\p{Thai}`)
	shrineEN  = regexp.MustCompile(`(?i) ?\b(?:the )?(?:Chao Pho )?Si Nakhon Tao(?: Shrine|(?: ?的)? ?(?:神祠|神社|神庙|祠))[ ]?`)
	deityEN   = regexp.MustCompile(`(?i) ?\b(?:Chao Pho|Phra) Si Nakhon Tao\b ?`)
	villageEN = regexp.MustCompile(`(?i) ?\bBan Mueang Tao\b(?: ?(?:村|社区))? ?`)
)

// nameAgain is a name repeated in brackets in another language, such as 西那空涛神（เจ้าพ่อศรีนครเตา）.
var nameAgain = regexp.MustCompile(`\s*[（(]\s*(?:เจ้าพ่อศรีนครเตา|บ้านเมืองเตา|西那空涛神祠?|孟涛村|Chao Pho Si Nakhon Tao|Ban Mueang Tao)\s*[）)]`)

// tidyNames removes those repeats and puts the official Chinese names into a Chinese answer.
func tidyNames(lang, answer string) string {
	answer = passageEN.ReplaceAllString(passageZH.ReplaceAllString(answer, "${1}资料"), "${1}he articles on this site")
	if lang == "zh" {
		answer = villageMix.ReplaceAllString(deityMix.ReplaceAllString(answer, "西那空涛神$1"), "孟涛村")
		answer = provinceZH.ReplaceAllString(answer, "玛哈沙拉堪府")
	}
	return chineseNames(nameAgain.ReplaceAllString(answer, ""))
}

// The visitor cannot see the "passages" the model was given.
var (
	passageZH = regexp.MustCompile(`(\p{Han}|[，。、]) ?\bpassages?\b ?`)
	passageEN = regexp.MustCompile(`\b([Tt])he (?:provided |given )?passages\b(?: provided)?`)
)

// Half-translated names seen in Chinese answers, such as 班เมืองเตา, 班孟涛村 and 玛哈沙盘府.
var (
	villageMix = regexp.MustCompile(`(?:班|บ้าน) ?(?:เมืองเตา|孟涛)村?|เมืองเตา村?`)
	deityMix   = regexp.MustCompile(`(?:ศาล)?เจ้าพ่อศรีนครเตา(祠?)`)
	provinceZH = regexp.MustCompile(`[玛马]哈[沙萨]\p{Han}{1,3}?府`)
)

var (
	// A Thai vowel written before its consonant can never carry a tone or vowel mark itself, and no
	// letter carries two tone marks.
	brokenThai = regexp.MustCompile(`[เแโใไ][\x{0E31}\x{0E34}-\x{0E3A}\x{0E47}-\x{0E4E}]|[\x{0E48}-\x{0E4B}]{2}`)
	aside      = regexp.MustCompile(`[（(「“"『《][^（()）]*?[）)」”"』》]`)
)

// garbled tells whether the reply holds impossible Thai or slips into another script outside brackets and quotes.
func garbled(lang, text string) bool {
	if brokenThai.MatchString(text) {
		return true
	}
	plain := aside.ReplaceAllString(text, "")
	if lang == "th" {
		return hanText.MatchString(plain)
	}
	plain = strings.ReplaceAll(tidyNames(lang, plain), "฿", "")
	return thaiText.MatchString(plain) || lang == "en" && hanText.MatchString(plain)
}

// chineseNames puts the official Chinese names into a Chinese answer. Smaller models leave the
// English ones in, whatever the prompt says.
func chineseNames(answer string) string {
	if !hanText.MatchString(answer) || thaiText.MatchString(answer) {
		return answer
	}
	answer = shrineEN.ReplaceAllString(answer, "西那空涛神祠")
	answer = deityEN.ReplaceAllString(answer, "西那空涛神")
	return villageEN.ReplaceAllString(answer, "孟涛村")
}
