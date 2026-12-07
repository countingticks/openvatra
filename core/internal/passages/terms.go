package passages

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// fold maps lowercase Latin diacritics to ASCII without golang.org/x/text.
var fold = map[rune]string{
	'ă': "a", 'â': "a", 'à': "a", 'á': "a", 'ä': "a",
	'î': "i", 'í': "i", 'ï': "i",
	'ș': "s", 'ş': "s",
	'ț': "t", 'ţ': "t",
	'é': "e", 'è': "e", 'ê': "e", 'ë': "e",
	'ô': "o", 'ó': "o", 'ö': "o",
	'û': "u", 'ù': "u", 'ú': "u", 'ü': "u",
	'ç': "c", 'ñ': "n", 'ÿ': "y",
	'ß': "ss", 'œ': "oe", 'æ': "ae",
}

// stop holds English and Romanian function words, written folded. Content words stay out.
var stop = toSet(`
the and of to in is are was were for on with as at by it its this that these those be been being or from an
what which who whom whose how when where why do does did has have had not but if can could will would should
may might about into than then so such no nor too very just also he she they we you your our their his her
them me my us there here out up over under again more most other some any each both few own same only
si de la cu pe din care este sunt un una unei unui sa se nu mai ce cum cand unde pentru fost fi ca dar sau
al ale lui ei el ea au am ai cel cea cei cele acest aceasta acesta acel aceea aceste acestea fie erau
vor
`)

func toSet(words string) map[string]bool {
	set := map[string]bool{}
	for _, w := range strings.Fields(words) {
		set[w] = true
	}
	return set
}

// Terms lowercases s, folds diacritics, splits it on anything that is not a letter or digit and drops
// single-rune terms and stop words. Order and repeats are kept: BM25 counts them.
func Terms(s string) []string {
	var b strings.Builder
	for _, r := range s {
		r = unicode.ToLower(r)
		if f, ok := fold[r]; ok {
			b.WriteString(f)
		} else {
			b.WriteRune(r)
		}
	}
	var out []string
	for _, t := range strings.FieldsFunc(b.String(), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		if utf8.RuneCountInString(t) > 1 && !stop[t] {
			out = append(out, t)
		}
	}
	return out
}
