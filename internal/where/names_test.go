package where

import "testing"

// Real values, straight from the tiles.
const kuthuparamba = `{"primary":"Koothuparamba","common":{"kn":"ಕೂತುಪರಂಬ","en":"Koothuparamba","ta":"கூத்துப்பறம்பு","te":"కూతుపరంబ","ml":"കൂത്തുപറമ്പ്"}}`

const california = `{"primary":"California","common":{"ml":"കാലിഫോർണിയ","zh-Hans":"加利福尼亚州","zh-Hant":"加利福尼亞州","zh-Hant-HK":"加利福尼亞州","zh-Hant-TW":"加利福尼亞州","pt-BR":"Califórnia","pt-PT":"Califórnia","sr-Cyrl":"Калифорнија","sr-Latn":"Kalifornija","en":"California","es":"California"},"rules":[{"variant":"alternate","language":"vi","value":"Ca Li"}]}`

func TestLocalize(t *testing.T) {
	cases := []struct {
		raw, want, expName, expLang string
	}{
		{kuthuparamba, "ml", "കൂത്തുപറമ്പ്", "ml"},
		{kuthuparamba, "en", "Koothuparamba", "en"},
		{kuthuparamba, "ml-IN", "കൂത്തുപറമ്പ്", "ml"}, // region falls back to the language
		{kuthuparamba, "ma-IN", "Koothuparamba", ""},  // Malayalam is ml, not ma
		{kuthuparamba, "en-US,ml", "Koothuparamba", "en"},
		{kuthuparamba, "fr,ml", "കൂത്തുപറമ്പ്", "ml"},
		{kuthuparamba, "", "Koothuparamba", ""},
		{california, "zh-Hant-HK", "加利福尼亞州", "zh-hant-hk"},
		{california, "zh-Hant-CN", "加利福尼亞州", "zh-hant"}, // no cn variant: parent script
		{california, "zh", "加利福尼亚州", "zh-hans"},         // first script variant wins
		{california, "pt-BR", "Califórnia", "pt-br"},
		{california, "sr-Latn", "Kalifornija", "sr-latn"},
		{california, "vi", "Ca Li", "vi"}, // only in rules, not common
		{`{"primary":"San Leandro"}`, "ml", "San Leandro", ""},
	}
	for _, c := range cases {
		name, lang := localize(c.raw, parseLanguages(c.want))
		if name != c.expName || lang != c.expLang {
			t.Errorf("localize(%q) = %q/%q, want %q/%q", c.want, name, lang, c.expName, c.expLang)
		}
	}
}

func TestParseLanguages(t *testing.T) {
	got := parseLanguages(" ml_IN , en-US,,")
	if len(got) != 2 || got[0] != "ml-in" || got[1] != "en-us" {
		t.Fatalf("parseLanguages = %v", got)
	}
	if got := parseLanguages(""); got != nil {
		t.Fatalf("empty = %v", got)
	}
}

func TestAvailableLanguages(t *testing.T) {
	langs := availableLanguages(kuthuparamba)
	if len(langs) != 5 {
		t.Fatalf("languages = %v", langs)
	}
	if got := availableLanguages("not json"); got != nil {
		t.Fatalf("junk = %v", got)
	}
}
