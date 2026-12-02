package main

import (
	"sort"
	"strings"
	"unicode"
)

// Settings search (MIT-603): every query word must match somewhere in a
// setting; a label hit outranks a key hit, a key hit a help hit, and an exact
// word beats a prefix, which beats a one-edit typo.
const (
	searchLabel, searchKey, searchHelp, searchOther = 300, 200, 100, 50
	searchExact, searchPrefix, searchTypo           = 30, 20, 10
)

// settingSynonyms maps a word people use to the words the settings use.
var settingSynonyms = map[string][]string{
	"dark": {"theme", "appearance", "palette"}, "light": {"theme", "appearance", "palette"},
	"color": {"theme", "palette"}, "col" + "our": {"color", "theme", "palette"}, "theme": {"appearance", "palette"},
	"appearance": {"theme", "palette"}, "palette": {"theme", "color"},
	"money": {"cost", "budget"}, "spend": {"cost", "budget"}, "budget": {"cost"}, "price": {"cost", "budget"},
	"permission": {"agents", "may"}, "allow": {"agents", "may"}, "approve": {"agents", "may"},
	"notify": {"notifications", "push", "ntfy"}, "notification": {"notifications", "push", "ntfy"},
	"alert": {"notifications", "push", "ntfy"},
	"model": {"cheaper", "sonnet"}, "opus": {"cheaper", "model"}, "sonnet": {"cheaper", "model"}, "haiku": {"cheaper", "model"},
}

func searchWords(s string) []string {
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
}

// oneEdit reports whether a and b differ by one insert, delete, substitute or swap of neighbors.
func oneEdit(a, b string) bool {
	x, y := []rune(a), []rune(b)
	if len(x) < len(y) {
		x, y = y, x
	}
	if len(x)-len(y) > 1 {
		return false
	}
	i := 0
	for i < len(y) && x[i] == y[i] {
		i++
	}
	if i == len(y) {
		return len(x) != len(y) // y is a prefix of x
	}
	if len(x) == len(y) {
		return string(x[i+1:]) == string(y[i+1:]) ||
			(i+1 < len(y) && x[i] == y[i+1] && x[i+1] == y[i] && string(x[i+2:]) == string(y[i+2:]))
	}
	return string(x[i+1:]) == string(y[i:])
}

// wordLevel scores one query word against one token: 0 for no match.
func wordLevel(w, tok string) int {
	switch {
	case w == tok:
		return searchExact
	case len(w) >= 2 && strings.HasPrefix(tok, w):
		return searchPrefix
	case len(w) >= 4 && oneEdit(w, tok):
		return searchTypo
	}
	return 0
}

type searchDoc struct{ label, key, help, other []string }

func settingDoc(key string) searchDoc {
	lb := webSettingLabels[key]
	other := searchWords(webSettingGroupName(key))
	for _, c := range servewebChoices[key] {
		other = append(other, searchWords(c)...)
	}
	return searchDoc{searchWords(lb.Label), searchWords(key), searchWords(lb.Help), other}
}

// score is the best hit of w in the document, 0 for none.
func (d searchDoc) score(w string) int {
	best := 0
	for _, f := range []struct {
		toks []string
		base int
	}{{d.label, searchLabel}, {d.key, searchKey}, {d.help, searchHelp}, {d.other, searchOther}} {
		for _, t := range f.toks {
			if l := wordLevel(w, t); l > 0 && f.base+l > best {
				best = f.base + l
			}
		}
	}
	return best
}

// wordScore also tries the synonyms of w; a synonym hit counts half.
func (d searchDoc) wordScore(w string) int {
	best := d.score(w)
	if len(w) < 3 {
		return best
	}
	for syn, alts := range settingSynonyms {
		if wordLevel(w, syn) == 0 {
			continue
		}
		for _, a := range alts {
			if s := d.score(a) / 2; s > best {
				best = s
			}
		}
	}
	return best
}

// rankSettingKeys returns the keys matching every word of q, best first (ties
// keep the order given). With all false a key matching only some words is
// kept too, for suggestions.
func rankSettingKeys(q string, keys []string, all bool) []string {
	words := searchWords(q)
	type hit struct {
		key   string
		score int
	}
	var hits []hit
	for _, k := range keys {
		d, total, missed := settingDoc(k), 0, false
		for _, w := range words {
			s := d.wordScore(w)
			missed = missed || s == 0
			total += s
		}
		if total > 0 && (!missed || !all) {
			hits = append(hits, hit{k, total})
		}
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].score > hits[j].score })
	out := make([]string, len(hits))
	for i, h := range hits {
		out[i] = h.key
	}
	return out
}
