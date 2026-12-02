package speech

import (
	"reflect"
	"testing"
)

var soundWords = []string{"oodabase", "oodanote", "BranchKit", "Git-Bug", "Kitty"}

// Every spelling below is one Whisper actually wrote for "oodabase" or
// "oodanote", from one person's dictations (2026-11-22..12-01).
func TestRewriteSoundAlikesLoggedSpellings(t *testing.T) {
	cases := map[string]string{
		"UdaNote":    "oodanote",
		"Udabase":    "oodabase",
		"UtaBase":    "oodabase",
		"Utabase":    "oodabase",
		"OODABASE":   "oodabase",
		"OODA note":  "oodanote",
		"UDABASE":    "oodabase",
		"UdaNotes":   "oodanotes",
		"OODANote":   "oodanote",
		"UdaBase":    "oodabase",
		"UDA note":   "oodanote",
		"OODA notes": "oodanotes",
		"Uta Note":   "oodanote",
		"UTABASE":    "oodabase",
		"Uda Note":   "oodanote",
		"Uda note":   "oodanote",
		"UDA base":   "oodabase",
	}
	for heard, want := range cases {
		got, did := RewriteSoundAlikes("we use "+heard+" daily", soundWords)
		if got != "we use "+want+" daily" {
			t.Errorf("%q: got %q, want %q", heard, got, "we use "+want+" daily")
		}
		if len(did) != 1 || did[0].Heard != heard || did[0].Wrote != want {
			t.Errorf("%q: recorded %+v", heard, did)
		}
	}
}

func TestRewriteSoundAlikesKeepsSurroundings(t *testing.T) {
	cases := []struct{ in, want string }{
		// Sentence starts take a capital; the word keeps its own otherwise.
		{"Udabase is down.", "Oodabase is down."},
		{"It's down. UdaNote too?", "It's down. Oodanote too?"},
		{"Is it in UdaNote?", "Is it in oodanote?"},
		// Punctuation around the stretch, a possessive, quotes.
		{"open (UdaNote), then", "open (oodanote), then"},
		{"UdaNote's sync", "Oodanote's sync"},
		{`call it "Uda note".`, `call it "oodanote".`},
		// A word that ends in s is not a plural.
		{"the Ooda bass", "the oodabase"},
		// Two in one sentence.
		{"UdaNote and Udabase", "Oodanote and oodabase"},
		// A spelling the user taught exactly, at a sentence start: unchanged.
		{"Oodabase works", "Oodabase works"},
		{"GitBug issues", "Git-Bug issues"},
		// An abbreviation's full stop is not a sentence end, and a word
		// already spelled as taught is left alone.
		{"tools, e.g. oodanote and Notion", "tools, e.g. oodanote and Notion"},
		{"tools, e.g. UdaNote and Notion", "tools, e.g. oodanote and Notion"},
	}
	for _, c := range cases {
		if got, _ := RewriteSoundAlikes(c.in, soundWords); got != c.want {
			t.Errorf("%q: got %q, want %q", c.in, got, c.want)
		}
	}
}

func TestRewriteSoundAlikesLeavesOrdinaryText(t *testing.T) {
	for _, in := range []string{
		// Every word English: said as those words.
		"we drove to Utah bass fishing",
		"the git bug tracker",
		"a branch kit",
		"you to base camp",
		// Punctuation between the words means they were said apart.
		"Uda, note this",
		// Digits are not a word.
		"Uda2 note",
		// Too short to rewrite toward: left to the boost.
		"ask Kity about it",
		"",
		"   ",
	} {
		got, did := RewriteSoundAlikes(in, soundWords)
		if got != in || did != nil {
			t.Errorf("%q: rewritten to %q (%+v)", in, got, did)
		}
	}
}

// Only plain Latin letters take part: the key reads a-z alone, so any other
// script would fold to nothing and match everything.
func TestRewriteSoundAlikesOtherScripts(t *testing.T) {
	words := []string{"Владимир", "Café-Résumé", "oodanote"}
	for _, in := range []string{"Привет, как дела?", "日本語のテキストです", "un café crème", "Ünïcödé wörds"} {
		if got, did := RewriteSoundAlikes(in, words); got != in || did != nil {
			t.Errorf("%q: rewritten to %q (%+v)", in, got, did)
		}
	}
	if got, _ := RewriteSoundAlikes("Привет UdaNote", words); got != "Привет oodanote" {
		t.Errorf("a Latin word beside another script: got %q", got)
	}
	if got := soundTargets(words); len(got) != 1 {
		t.Errorf("non-Latin targets kept: %+v", got)
	}
}

// A spelling that is itself taught is never rewritten into another taught
// spelling with the same key, whatever its case: a fix-a-word rule's output
// stands.
func TestRewriteSoundAlikesKeepsTaughtSpellings(t *testing.T) {
	// As SoundAlikeWords gives them: the list's "ghostty", then the
	// "Ghostty" a fix-a-word rule writes, which the list folds into it.
	words := []string{"Git-Bug", "GitBug", "ghostty", "Ghostty", "iRobot"}
	for in, want := range map[string]string{
		"file a GitBug issue":      "file a GitBug issue",
		"file two GitBugs":         "file two GitBugs",
		"file a Git-Bug issue":     "file a Git-Bug issue",
		"open Ghostty now":         "open Ghostty now",
		"open Ghosty now":          "open ghostty now",
		"Irobot vacuums are loud.": "iRobot vacuums are loud.",
	} {
		if got, _ := RewriteSoundAlikes(in, words); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}

func TestRewriteSoundAlikesNoWords(t *testing.T) {
	if got, did := RewriteSoundAlikes("UdaNote", nil); got != "UdaNote" || did != nil {
		t.Errorf("got %q %+v", got, did)
	}
}

func TestSoundKey(t *testing.T) {
	for in, want := range map[string]string{
		"oodanote":   "utanot",
		"UdaNote":    "utanot",
		"OODA notes": "utanot",
		"oodabase":   "utapas",
		"Utabase":    "utapas",
		"Ghostty":    "khosty",
		"Ghosty":     "khosty",
	} {
		if got := soundKey(in); got != want {
			t.Errorf("soundKey(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSoundTargetsFirstListedWins(t *testing.T) {
	got := soundTargets([]string{"oodanote", "OodaNote", "Kitty", "@oodabase"})
	want := map[string]soundTarget{
		"utanot": {word: "oodanote", key: "utanot"},
		"utapas": {word: "oodabase", key: "utapas"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v", got)
	}
}

// The list's spellings come first, then every spelling the user's rules
// write; shipped rules' targets are not the user's words.
func TestSoundAlikeWords(t *testing.T) {
	c := &Corrections{
		vocab: []string{"ghostty", "oodanote"},
		list: []Correction{
			{Enabled: true, MatchPattern: `(?i)\bghosty\b`, IsRegex: true, Replacement: "Ghostty", Source: SourceUser},
			{Enabled: true, MatchPattern: `(?i)\bUDABASE\b`, IsRegex: true, Replacement: "oodabase", Source: SourceUser},
			{Enabled: false, MatchPattern: "x", Replacement: "Disabled", Source: SourceUser},
		},
	}
	c.list = append(c.list, DefaultCorrections()...)
	got := c.SoundAlikeWords()
	want := []string{"ghostty", "oodanote", "oodabase", "Ghostty"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}
