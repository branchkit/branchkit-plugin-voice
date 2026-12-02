package speech

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// The sound-alike check: a word the user taught dictation is written the way
// they spelled it, whichever way Whisper spelled what it heard.
//
// Why it exists. A coined word ("oodanote") has no spelling Whisper knows, so
// it guesses one, and a different one most times: on one person's 952
// dictations (2026-11-22..12-01) two coined words came out in 18 spellings,
// right once in 55. The vocabulary boost cannot fix that. Whisper writes the
// first piece of a word, "U" in 44 of those 55, and never goes back, and a
// boost only raises the odds of the spelling it was given. A fix-a-word rule
// fixes one spelling at a time, so the list of rules grows with every new way
// the word is misheard.
//
// What it does. Every spelling of the same sound folds to the same key:
// "UdaNote", "Uda note", "OODA notes" and "oodanote" all reduce to "utanot".
// A stretch of one to three words whose key is a taught word's key is
// rewritten to that word. Three guards keep it from touching ordinary text:
//
//   - The taught word has six letters or more. Short keys collide with real
//     words, so a five-letter name is left to the boost.
//   - At least one word in the stretch is not an English word (the CMU
//     dictionary list in lexicon.txt.gz). Whisper's guesses at a coined word
//     are not words ("Uda", "OODA"); a stretch of real words ("Utah bass")
//     was most likely said as those words.
//   - The keys must be equal, not close. Over those 952 dictations, the
//     check made every one of the 55 fixes and one other change, "GitBug" to
//     "Git-Bug", a word on that person's list.
//
// What it gives up: a stretch of words that are not English and fold to the
// same key is rewritten even if it was said that way, and the folds are
// English spelling habits. So it only works in plain Latin letters: a taught
// word or a transcript word with any other letter (é, Cyrillic, CJK) takes
// no part, since the key keeps a-z alone and would fold every such word to
// the same nothing. Every rewrite is shown in Recent dictations.

// minSoundAlikeLetters is the shortest taught word the check rewrites toward.
const minSoundAlikeLetters = 6

// maxSoundAlikeSpan is the most transcript words one rewrite replaces:
// "OODA note" is two, a three-part guess at a longer word is three.
const maxSoundAlikeSpan = 3

// SoundAlike is one rewrite: what was heard, and what was written instead.
type SoundAlike struct {
	Heard string
	Wrote string
}

// soundKey folds a spelling to a rough sound: letters only, lower case, a
// plural s off, a few spellings of one sound made one, voiced consonants
// made unvoiced (Whisper writes "Uta" for "ooda" as readily as "Uda"), a
// silent final e off, and doubled letters collapsed.
func soundKey(s string) string { return foldSound(s, true) }

// foldSound is soundKey, with the plural s dropped or kept.
func foldSound(s string, dropPlural bool) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if r >= 'a' && r <= 'z' {
			b.WriteRune(r)
		}
	}
	k := b.String()
	if dropPlural && len(k) > 4 && strings.HasSuffix(k, "s") {
		k = k[:len(k)-1]
	}
	k = strings.NewReplacer("oo", "u", "ou", "u", "ph", "f", "ck", "k", "th", "t").Replace(k)
	k = strings.Map(func(r rune) rune {
		switch r {
		case 'd':
			return 't'
		case 'b':
			return 'p'
		case 'g':
			return 'k'
		case 'v':
			return 'f'
		case 'z':
			return 's'
		}
		return r
	}, k)
	if len(k) > 3 && strings.HasSuffix(k, "e") {
		k = k[:len(k)-1]
	}
	var out []byte
	for i := 0; i < len(k); i++ {
		if i > 0 && k[i] == k[i-1] {
			continue
		}
		out = append(out, k[i])
	}
	return string(out)
}

// letters is the lower-case letters of s, in order.
func letters(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, s)
}

// soundToken is one whitespace-separated word of a transcript: the
// punctuation before and after it, and the word between.
type soundToken struct {
	start, end int    // byte offsets of the whole token in the text
	lead, core string // punctuation before the word, and the word
	poss, tail string // a possessive 's after the word, and the punctuation after that
}

func tokenize(text string) []soundToken {
	var toks []soundToken
	isWord := func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }
	i := 0
	for i < len(text) {
		r, n := utf8.DecodeRuneInString(text[i:])
		if unicode.IsSpace(r) {
			i += n
			continue
		}
		start := i
		for i < len(text) {
			r, n := utf8.DecodeRuneInString(text[i:])
			if unicode.IsSpace(r) {
				break
			}
			i += n
		}
		tok := text[start:i]
		a := strings.IndexFunc(tok, isWord)
		if a < 0 {
			toks = append(toks, soundToken{start: start, end: i, lead: tok})
			continue
		}
		z := strings.LastIndexFunc(tok, isWord)
		_, zn := utf8.DecodeRuneInString(tok[z:])
		core, tail := tok[a:z+zn], tok[z+zn:]
		poss := ""
		for _, p := range []string{"'s", "’s", "'S", "’S"} {
			if strings.HasSuffix(core, p) && len(core) > len(p) {
				core, poss = core[:len(core)-len(p)], p
				break
			}
		}
		toks = append(toks, soundToken{start: start, end: i, lead: tok[:a], core: core, poss: poss, tail: tail})
	}
	return toks
}

// usable reports whether a token can be part of a rewrite: a word, no
// digits, and every letter a plain Latin one (see plainLatin).
func (t soundToken) usable() bool {
	return t.core != "" && !strings.ContainsFunc(t.core, unicode.IsDigit) && plainLatin(t.core)
}

// plainLatin reports whether every letter of s is a-z or A-Z: the only
// letters the sound key reads.
func plainLatin(s string) bool {
	return !strings.ContainsFunc(s, func(r rune) bool {
		return unicode.IsLetter(r) && !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z')
	})
}

// english reports whether a token is a word of English: every part of it
// between hyphens is in the lexicon, or it is a contraction ("don't"), which
// the lexicon leaves out and which is English by construction.
func (t soundToken) english() bool {
	if strings.ContainsAny(t.core, "'’") {
		return true
	}
	for _, part := range strings.FieldsFunc(t.core, func(r rune) bool { return !unicode.IsLetter(r) }) {
		if !englishWord(strings.ToLower(part)) {
			return false
		}
	}
	return true
}

type soundTarget struct {
	word, key string
	plural    bool // the word itself ends in s, so a heard plural adds none
}

// soundTargets keeps the taught words long enough to rewrite toward, keyed.
// When two words share a key the first one listed wins, so the result does
// not depend on map order.
func soundTargets(words []string) map[string]soundTarget {
	out := map[string]soundTarget{}
	for _, w := range words {
		w = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(w), "@/#"))
		l := letters(w)
		if len(l) < minSoundAlikeLetters || !plainLatin(w) {
			continue
		}
		k := soundKey(w)
		if _, taken := out[k]; taken {
			continue
		}
		out[k] = soundTarget{word: w, key: k, plural: strings.HasSuffix(l, "s")}
	}
	return out
}

// RewriteSoundAlikes rewrites every stretch of text that sounds like one of
// words to that word, as spelled there. It returns the text and what it
// rewrote, in order. Punctuation around the stretch stays; so does a plural
// s or a possessive 's on its last word, and a capital at a sentence start.
func RewriteSoundAlikes(text string, words []string) (string, []SoundAlike) {
	targets := soundTargets(words)
	if len(targets) == 0 || strings.TrimSpace(text) == "" {
		return text, nil
	}
	// A stretch spelled exactly as any taught word is that word: a rule's
	// output ("GitBug") or a second spelling that shares a key with another
	// ("Git-Bug") is never rewritten into its neighbour. Exactly, capitals
	// included: Whisper's "OODANote" is still a guess at "oodanote".
	taught := map[string]bool{}
	for _, w := range words {
		taught[strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(w), "@/#"))] = true
	}
	toks := tokenize(text)
	var b strings.Builder
	var done []SoundAlike
	copied := 0
	for i := 0; i < len(toks); {
		n, tgt := matchAt(toks, i, targets, taught)
		if n == 0 {
			i++
			continue
		}
		if tgt.word == "" { // already a taught spelling
			i += n
			continue
		}
		first, last := toks[i], toks[i+n-1]
		from := first.start + len(first.lead)
		to := last.end - len(last.tail) - len(last.poss)
		heard := text[from:to]
		wrote := tgt.word
		// A plural: the key matched only with the heard s dropped. "Ooda
		// bass" keys the same with its s kept, so it gains none.
		if !tgt.plural && foldSound(heard, false) != tgt.key {
			wrote += "s"
		}
		// A sentence start keeps the capital Whisper gave it; Whisper's own
		// capital is the evidence, so "e.g. oodanote" stays as taught. A word
		// with capitals of its own ("iRobot") is written exactly as taught.
		if h, _ := utf8.DecodeRuneInString(heard); unicode.IsUpper(h) && sentenceStart(toks, i) &&
			!strings.ContainsFunc(tgt.word, unicode.IsUpper) {
			r, size := utf8.DecodeRuneInString(wrote)
			wrote = string(unicode.ToUpper(r)) + wrote[size:]
		}
		if wrote != heard {
			b.WriteString(text[copied:from])
			b.WriteString(wrote)
			copied = to
			done = append(done, SoundAlike{Heard: heard, Wrote: wrote})
		}
		i += n
	}
	if copied == 0 {
		return text, nil
	}
	b.WriteString(text[copied:])
	return b.String(), done
}

// matchAt finds the longest stretch starting at token i that is a rewrite:
// its length and target, or 0.
func matchAt(toks []soundToken, i int, targets map[string]soundTarget, taught map[string]bool) (int, soundTarget) {
	for n := maxSoundAlikeSpan; n >= 1; n-- {
		if i+n > len(toks) {
			continue
		}
		span := toks[i : i+n]
		ok, foreign := true, false
		var joined strings.Builder
		for k, t := range span {
			// Punctuation inside the stretch ("Uda, note") separates
			// words that were said apart; a possessive belongs only on
			// the last one.
			if !t.usable() || (k > 0 && t.lead != "") || (k < n-1 && (t.tail != "" || t.poss != "")) {
				ok = false
				break
			}
			joined.WriteString(t.core)
			if !t.english() {
				foreign = true
			}
		}
		if !ok || !foreign {
			continue
		}
		spelled := make([]string, len(span))
		for k, t := range span {
			spelled[k] = t.core
		}
		as := strings.Join(spelled, " ")
		if taught[as] || taught[strings.TrimSuffix(as, "s")] {
			return n, soundTarget{} // a taught spelling, or its plural
		}
		if tgt, hit := targets[soundKey(joined.String())]; hit {
			return n, tgt
		}
	}
	return 0, soundTarget{}
}

// sentenceStart reports whether token i begins a sentence: the first word,
// or one after a word ending in . ! or ?, unless that word is an
// abbreviation with a full stop inside it ("e.g.", "i.e.").
func sentenceStart(toks []soundToken, i int) bool {
	if i == 0 {
		return true
	}
	prev := toks[i-1]
	end := prev.tail
	if end == "" && prev.core == "" {
		end = prev.lead
	}
	return strings.ContainsAny(end, ".!?") && !strings.Contains(prev.core, ".")
}
