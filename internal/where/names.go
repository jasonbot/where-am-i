package where

import (
	"encoding/json"
	"strings"
)

// Overture carries per-language names on every division and place:
//
//	{"primary":"Koothuparamba",
//	 "common":{"kn":"ಕೂತುಪರಂಬ","en":"Koothuparamba","ml":"കൂത്തുപറമ്പ്",...},
//	 "rules":[{"variant":"alternate","language":"vi","value":"..."}]}
//
// The keys are BCP-47-ish: a language, optionally with a script and a region
// ("ml", "en", "zh-Hans", "zh-Hant-HK", "pt-BR", "sr-Cyrl"). There are no
// "en_US"-style keys: a request for en-US has to fall back to "en".

// nameSet is the names object the tiles and parquet rows carry.
type nameSet struct {
	Primary string            `json:"primary"`
	Common  map[string]string `json:"common"`
	Rules   []struct {
		Variant  string `json:"variant"`
		Language string `json:"language"`
		Value    string `json:"value"`
	} `json:"rules"`
}

// parseLanguages turns "ml,en-US" into ["ml","en-us"] with underscores folded to
// dashes, which is the form Overture uses.
func parseLanguages(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		p = strings.ToLower(strings.TrimSpace(p))
		p = strings.ReplaceAll(p, "_", "-")
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

// parentTag strips the rightmost subtag: zh-hant-hk -> zh-hant -> zh.
func parentTag(tag string) string {
	if i := strings.LastIndexByte(tag, '-'); i > 0 {
		return tag[:i]
	}
	return ""
}

// localize picks the best name for one of the wanted languages. It returns the
// name and the tag that produced it ("" when only the primary name was
// available), so callers can report which locale they actually served.
func localize(raw string, want []string) (string, string) {
	if raw == "" {
		return "", ""
	}
	var ns nameSet
	if err := json.Unmarshal([]byte(raw), &ns); err != nil {
		return "", ""
	}

	// Case-insensitive lookup, since editors and exports vary the casing.
	common := make(map[string]string, len(ns.Common))
	for k, v := range ns.Common {
		common[strings.ToLower(k)] = v
	}

	// 1. The wanted tags in order, each with its parents (ml-in -> ml).
	for _, w := range want {
		for tag := w; tag != ""; tag = parentTag(tag) {
			if v, ok := common[tag]; ok && v != "" {
				return v, tag
			}
		}
	}
	// 2. Same language, any other subtag (en -> en-gb), preferring the closest.
	for _, w := range want {
		base := w
		if i := strings.IndexByte(base, '-'); i > 0 {
			base = base[:i]
		}
		best, bestTag := "", ""
		for tag, v := range common {
			if tag == base || strings.HasPrefix(tag, base+"-") {
				if v == "" {
					continue
				}
				// Deterministic: shortest tag wins, ties go to the
				// lexicographically smaller one, never to map order.
				if best == "" || len(tag) < len(bestTag) || (len(tag) == len(bestTag) && tag < bestTag) {
					best, bestTag = v, tag
				}
			}
		}
		if best != "" {
			return best, bestTag
		}
	}
	// 3. A rule that is tied to a language (alternate/variant names).
	for _, w := range want {
		for _, r := range ns.Rules {
			lang := strings.ToLower(strings.ReplaceAll(r.Language, "_", "-"))
			if lang == w && r.Value != "" {
				return r.Value, lang
			}
		}
	}
	// 4. Nothing matched: the primary name.
	return ns.Primary, ""
}

// availableLanguages lists the tags a names object carries, for diagnostics.
func availableLanguages(raw string) []string {
	var ns nameSet
	if err := json.Unmarshal([]byte(raw), &ns); err != nil {
		return nil
	}
	out := make([]string, 0, len(ns.Common))
	for k := range ns.Common {
		out = append(out, k)
	}
	return out
}
