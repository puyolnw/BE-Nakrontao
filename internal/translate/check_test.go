package translate

import "testing"

func TestTidy(t *testing.T) {
	for _, c := range []struct{ src, lang, in, want string }{
		{"พานบายศรี", "en", "{{Baisi Offering Trays}}, Khan Mak Beng", "Baisi Offering Trays, Khan Mak Beng"},
		{"{{b}}ก{{/}}", "en", "{{b}}A{{/}}", "{{b}}A{{/}}"},
		{"จิราพร", "zh", "吉拉蓬女士（注：吉拉蓬为常见名）", "吉拉蓬女士"},
		{"เดือนสาม", "zh", "农历三月第一个星期三", "泰历三月第一个星期三"},
	} {
		if got := tidy(c.src, c.lang, c.in); got != c.want {
			t.Errorf("tidy(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestDoubtful(t *testing.T) {
	for _, c := range []struct {
		src, lang, out string
		want           bool
	}{
		{"งานบุญ", "en", "The celebration is held in the 4th month.", false},
		{"งานบุญ", "en", "শিয়া Shrine celebration", true},
		{"งานบุญ", "en", "蒙古 The shrine", true},
		{"งานบุญ", "zh", "泰历四月 Bun Duean Si", false},
		{"บ้าน", "zh", "班เมืองเตา", true},
		{"## ก\nข", "en", "A\nB", true},
		{"{{b}}ก{{/}}", "en", "A", true},
		{"![ก](/uploads/ก.jpg)", "en", "![A](/uploads/ก.jpg)", false},
		{"ก", "en", "", true},
	} {
		if got := doubtful(c.src, c.lang, c.out); got != c.want {
			t.Errorf("doubtful(%q) = %v", c.out, got)
		}
	}
}
