package main

import (
	"hash/fnv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/neilotoole/sq/libsq/core/errz"
)

// disguises replace every word with one that no model knows, to stand for tables in other languages. The same
// word always gets the same replacement, and numbers, addresses and capitals stay as they are. So do the words
// in plainWords, which keeps most dates as they are, but not ones such as "March 1st" or "10:00 EST".
var disguises = map[string]func(word string) string{
	"latin": func(w string) string {
		return mapLetters(w, "aeiou", "oiuae", "bcdfghjklmnpqrstvwxyz", "rlgdtvksmpnbwzchfyxqj")
	},
	"arabic": func(w string) string {
		return mapLetters(w, latinLetters, "ابتثجحخدذرزسشصضطظعغفقكلمنه", "", "")
	},
	"han": toHan,
}

const latinLetters = "abcdefghijklmnopqrstuvwxyz"

// wordsOf says which words the copies in a language have, for a message.
func wordsOf(language string) string {
	switch language {
	case "":
		return "real words"
	case "latin":
		return "made-up Latin"
	case "arabic":
		return "made-up Arabic"
	case "han":
		return "made-up Chinese"
	default:
		return language
	}
}

func wordSet(words []string) map[string]bool {
	set := map[string]bool{}
	for _, w := range words {
		set[w] = true
	}
	return set
}

// plainWords stay as they are, because sq gives them a meaning.
var plainWords = wordSet(strings.Fields(`true false yes no y n t f null nil none nan na inf am pm utc gmt z e
	jan feb mar apr may jun jul aug sep sept oct nov dec january february march april june july august
	september october november december mon tue wed thu fri sat sun monday tuesday wednesday thursday
	friday saturday sunday`))

func disguised(rows [][]string, how string) ([][]string, error) {
	f := disguises[how]
	if f == nil {
		return nil, errz.Errorf("-disguise: no such language: %s", how)
	}
	out := make([][]string, len(rows))
	for i, row := range rows {
		out[i] = make([]string, len(row))
		for c, v := range row {
			out[i][c] = disguiseValue(v, f)
			if how == "han" {
				out[i][c] = joinHan(out[i][c])
			}
		}
	}
	return out, nil
}

func disguiseValue(v string, f func(string) string) string {
	if strings.Contains(v, "://") || strings.Contains(v, "@") || strings.EqualFold(strings.TrimSpace(v), "n/a") {
		return v
	}
	var b strings.Builder
	start := -1
	end := func(i int) {
		if start < 0 {
			return
		}
		if w := v[start:i]; plainWords[strings.ToLower(w)] || strings.ContainsFunc(w, notLatin) {
			b.WriteString(w)
		} else {
			b.WriteString(f(w))
		}
		start = -1
	}
	for i, r := range v {
		if unicode.IsLetter(r) {
			if start < 0 {
				start = i
			}
			continue
		}
		end(i)
		b.WriteRune(r)
	}
	end(len(v))
	return b.String()
}

func notLatin(r rune) bool { return r >= utf8.RuneSelf }

// mapLetters replaces the nth letter of from with the nth of to, and the same for the other two.
func mapLetters(w, from, to, from2, to2 string) string {
	runes, runes2 := []rune(to), []rune(to2)
	return strings.Map(func(r rune) rune {
		low := unicode.ToLower(r)
		out := r
		if i := strings.IndexRune(from, low); i >= 0 {
			out = runes[i]
		} else if i = strings.IndexRune(from2, low); i >= 0 {
			out = runes2[i]
		}
		if low != r {
			return unicode.ToUpper(out)
		}
		return out
	}, w)
}

// toHan replaces a word with about a third as many characters, as Chinese has.
func toHan(w string) string {
	h := fnv.New32a()
	_, _ = h.Write([]byte(strings.ToLower(w)))
	n := h.Sum32()
	var b strings.Builder
	for range max(1, (len(w)+1)/3) {
		b.WriteRune(rune(0x4E00 + n%6000))
		n = n*2654435761 + 12345
	}
	return b.String()
}

// joinHan removes the spaces and underscores between Chinese characters.
func joinHan(v string) string {
	runes := []rune(v)
	out := runes[:0:0]
	for i, r := range runes {
		if (r == ' ' || r == '_') && i > 0 && i < len(runes)-1 &&
			unicode.Is(unicode.Han, runes[i-1]) && unicode.Is(unicode.Han, runes[i+1]) {
			continue
		}
		out = append(out, r)
	}
	return string(out)
}
