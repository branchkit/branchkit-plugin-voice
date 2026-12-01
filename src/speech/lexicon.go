package speech

import (
	"bufio"
	"bytes"
	"compress/gzip"
	_ "embed"
	"sync"
)

// lexicon.txt.gz is every plain English word in the CMU Pronouncing
// Dictionary that is said as a word rather than spelled out (genlexicon.go
// builds it; regenerate it there, never by hand).
//
//go:embed lexicon.txt.gz
var lexiconGz []byte

var (
	englishOnce sync.Once
	english     map[string]struct{}
)

// EnglishWord reports whether a lowercase word is a word of English.
func EnglishWord(w string) bool { return englishWord(w) }

// englishWord reports whether a lowercase word is a word of English. The
// embedded list is decoded once, on first use (~120k words, a few MB).
func englishWord(w string) bool {
	englishOnce.Do(func() {
		english = map[string]struct{}{}
		zr, err := gzip.NewReader(bytes.NewReader(lexiconGz))
		if err != nil {
			panic("voice: embedded lexicon is corrupt: " + err.Error())
		}
		sc := bufio.NewScanner(zr)
		for sc.Scan() {
			english[sc.Text()] = struct{}{}
		}
		if err := sc.Err(); err != nil {
			panic("voice: embedded lexicon is corrupt: " + err.Error())
		}
	})
	_, ok := english[w]
	return ok
}
