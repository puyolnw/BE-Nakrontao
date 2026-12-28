package rag

import "testing"

func TestStandardNames(t *testing.T) {
	for in, want := range map[string]string{
		"What is the history of Ban Muang Tao?":  "What is the history of Ban Mueang Tao?",
		"Tell me about Jao Por Sri Nakorn Tao":   "Tell me about Chao Pho Si Nakhon Tao",
		"who is chao-pho srinakhontao":           "who is Chao Pho Si Nakhon Tao",
		"Sri Nakon Tao是谁？":                       "Si Nakhon Tao是谁？",
		"Muangtao 有什么历史？":                        "Mueang Tao 有什么历史？",
		"Chao Pho Si Nakhon Tao, Ban Mueang Tao": "Chao Pho Si Nakhon Tao, Ban Mueang Tao",
		"Jao Por Khao Yai and Mueang Taopoon":    "Jao Por Khao Yai and Mueang Taopoon",
		"ไหว้เจ้าพ่อต้องเตรียมอะไร":              "ไหว้เจ้าพ่อต้องเตรียมอะไร",
	} {
		if got := standardNames(in); got != want {
			t.Errorf("standardNames(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestTidyNames(t *testing.T) {
	for in, want := range map[string]string{
		"你好！西那空涛神（เจ้าพ่อศรีนครเตา）是孟涛村（บ้านเมืองเตา）的守护神":      "你好！西那空涛神是孟涛村的守护神",
		"สักการะเจ้าพ่อศรีนครเตา  (เจ้าพ่อศรีนครเตา) ได้ทุกวัน": "สักการะเจ้าพ่อศรีนครเตา ได้ทุกวัน",
		"บ้านเมืองเตา (อำเภอพยัคฆภูมิพิสัย)":                    "บ้านเมืองเตา (อำเภอพยัคฆภูมิพิสัย)",
	} {
		if got := tidyNames("th", in); got != want {
			t.Errorf("%q -> %q, want %q", in, got, want)
		}
	}
}

func TestChineseNames(t *testing.T) {
	for in, want := range map[string]string{
		"根据传说，Chao Pho Si Nakhon Tao 的历史":                 "根据传说，西那空涛神的历史",
		"Chao Pho Si Nakhon Tao Shrine 位于这里":              "西那空涛神祠位于这里",
		"在 Ban Mueang Tao 社区的信仰中":                         "在孟涛村的信仰中",
		"Chao Pho Si Nakhon Tao is the deity.":            "Chao Pho Si Nakhon Tao is the deity.",
		"เจ้าพ่อศรีนครเตา (Chao Pho Si Nakhon Tao) 西那空涛神": "เจ้าพ่อศรีนครเตา (Chao Pho Si Nakhon Tao) 西那空涛神",
	} {
		if got := chineseNames(in); got != want {
			t.Errorf("%q -> %q, want %q", in, got, want)
		}
	}
}

func TestMixedChinese(t *testing.T) {
	for in, want := range map[string]string{
		"从曼谷前往班เมืองเตา，到玛哈沙盘府":  "从曼谷前往孟涛村，到玛哈沙拉堪府",
		"抱歉， passages中没有记录":      "抱歉，资料中没有记录",
		"在班孟涛村附近，玛哈沙拉堪府":         "在孟涛村附近，玛哈沙拉堪府",
		"เจ้าพ่อศรีนครเตา祠位于孟涛村": "西那空涛神祠位于孟涛村",
	} {
		if got := tidyNames("zh", in); got != want {
			t.Errorf("%q -> %q, want %q", in, got, want)
		}
	}
}

func TestGarbled(t *testing.T) {
	for _, c := range []struct {
		lang, text string
		want       bool
	}{
		{"th", "เจ้าพ่ออาวุโ่อีก 7 ศาล", true}, {"th", "เจ้าพ่ออาวุโสอีก 7 ศาล ใกล้โรงเรียน เปิดทุกวัน ไม่เก็บค่าเข้า ก๋วยเตี๋ยว", false},
		{"th", "ศาลอยู่ที่孟涛村", true}, {"th", "ชื่อจีน (西那空涛神)", false},
		{"zh", "前往ดอนหอ参拜", true}, {"zh", "翁甘神祠（ศาลเจ้าพ่อองค์การ）位于村口", false}, {"zh", "前往班เมืองเตา", false},
		{"en", "Visit ดอนหอ first", true}, {"en", "Don Ho (ดอนหอ) is near", false},
	} {
		if got := garbled(c.lang, c.text); got != c.want {
			t.Errorf("garbled(%s, %q) = %v", c.lang, c.text, got)
		}
	}
}
