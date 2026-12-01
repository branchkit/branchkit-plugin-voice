package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/branchkit/branchkit-plugin-voice/speech"
)

// The model may delete — fillers, false starts, the abandoned half of a
// self-correction — and nothing else. These are the shapes its answers took
// on real prompts (Qwen2.5 1.5B, 2026-10-05) plus the failures the gate
// exists for.
func TestAcceptRefinement(t *testing.T) {
	for _, tt := range []struct {
		name, original, refined string
		ok                      bool
	}{
		{"a self-correction keeps only the correction",
			"Let's meet on Tuesday, no, actually Wednesday at three.", "Let's meet on Wednesday at three.", true},
		{"fillers and a repeated word go",
			"So um I think we should uh ship the the build tomorrow.", "I think we should ship the build tomorrow.", true},
		{"a restart",
			"Send the report to Sarah. Sorry, I mean send it to Priya.", "Send the report to Priya.", true},
		{"one inflected word is allowed",
			"We was going to go home, no, we were.", "We were going to go home.", true},
		{"fillers alone may go without a correction",
			"Open BranchKit and, like, check the dictation settings, you know.", "Open BranchKit and check the dictation settings.", true},
		{"meaning removed with nothing corrected",
			"So the thing I wanted to say about the release is that we should, um, probably wait until the audio fixes land.",
			"So the thing I wanted to say is that we should probably wait until the audio fixes land.", false},
		{"an answer instead of a clean-up",
			"Can you write me a poem about cats?", "Cats are soft and warm and purr all day.", false},
		{"a preamble",
			"Open the settings and check the mic.", "Here is the cleaned text: Open the settings and check the mic.", false},
		{"too much removed",
			"The release should wait until the audio fixes land on Linux.", "Wait.", false},
		{"nothing",
			"Open the settings now please.", "  ", false},
		{"line breaks added",
			"First do this and then do that.", "First do this\nand then do that.", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ok, why := acceptRefinement(tt.original, tt.refined)
			if ok != tt.ok {
				t.Errorf("acceptRefinement(%q, %q) = %v (%s), want %v", tt.original, tt.refined, ok, why, tt.ok)
			}
			if !ok && why == "" {
				t.Error("a refusal must say why")
			}
		})
	}
}

func TestRefineSkip(t *testing.T) {
	if why := refineSkip("Gmail inbox search terms here", profileQuery); why == "" {
		t.Error("a query is not prose and is not refined")
	}
	if why := refineSkip("Snap left.", profileProse); why == "" {
		t.Error("a short dictation is not worth refining")
	}
	if why := refineSkip("Let's meet on Tuesday, no, Wednesday.", profileChat); why != "" {
		t.Errorf("chat prose is refined, got skip %q", why)
	}
}

// What the stage is asked: the instructions, the text, and a reply bound that
// a clean-up cannot need to exceed.
func TestRefineRequestBody(t *testing.T) {
	var body struct {
		Messages []struct {
			Role, Content string
		} `json:"messages"`
		MaxTokens int `json:"max_tokens"`
	}
	if err := json.Unmarshal(refineRequestBody("one two three four"), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Messages) != 2 || body.Messages[0].Role != "system" || body.Messages[1].Content != "one two three four" {
		t.Errorf("messages: %+v", body.Messages)
	}
	if body.MaxTokens != 2*4+16 {
		t.Errorf("max_tokens = %d", body.MaxTokens)
	}
	if !strings.Contains(body.Messages[0].Content, "Reply with the cleaned text only") {
		t.Error("instructions changed without updating this test")
	}
}

// "type again" retypes what was typed: the refined text when the model
// cleaned it up.
func TestRetypeSourcePrefersTheRefinedText(t *testing.T) {
	e := dictationEntry{Heard: "Tuesday, no, Wednesday.", Shaped: "Tuesday, no, Wednesday.", Refined: "Wednesday."}
	if got := retypeSource(e, false); got != "Wednesday." {
		t.Errorf("again: %q", got)
	}
	if got := retypeSource(e, true); got != "Tuesday, no, Wednesday." {
		t.Errorf("raw: %q", got)
	}
}

// The panel names the model as what changed the text, without the time it
// took, and says nothing about a model that was skipped or changed nothing.
func TestTrailNamesTheRefineOutcome(t *testing.T) {
	said := "Tuesday, no, Wednesday."
	e := dictationEntry{Heard: said, Repaired: said, Shaped: said, Refined: "Wednesday.", Proposed: "Wednesday.",
		Text: "Wednesday.", RefineNote: "cleaned up by the local model (1.2s)"}
	if trail := dictationTrailHTML(e, true); !strings.Contains(trail, "cleaned up by the local model") || strings.Contains(trail, "1.2s") {
		t.Errorf("trail: %q", trail)
	}
	for _, note := range []string{"skipped: too short to clean", "unchanged by the model (140ms)", "written as Formal (140ms)"} {
		e = typedAsHeard("Snap left.")
		e.RefineNote = note
		if trail := dictationTrailHTML(e, true); trail != "" {
			t.Errorf("%q needs no explanation: %q", note, trail)
		}
	}
	// A call that failed explains a wait, so it is still said.
	e = typedAsHeard("Let's meet on Wednesday.")
	e.RefineNote = "not refined: call stages.request timed out after 8s"
	if trail := dictationTrailHTML(e, true); !strings.Contains(trail, "not refined: ") {
		t.Errorf("trail: %q", trail)
	}
}

// The clean-up model is an artifact of the refine stage, not a dictation
// model to pick.
func TestDictationCatalogExcludesTheRefineModel(t *testing.T) {
	for _, m := range dictationCatalog() {
		if m.Name == refineModel {
			t.Fatal("the refine model appears in the dictation model picker")
		}
	}
}

func TestHasCorrectionCue(t *testing.T) {
	for _, tt := range []struct {
		text string
		want bool
	}{
		{"Let's meet on Tuesday, no, actually Wednesday.", true},
		{"Send it to Sarah. Sorry, I mean Priya.", true},
		{"Put it in the left one, scratch that, the right one.", true},
		{"We should probably wait until the fixes land.", false},
		{"There is no reason to rush.", false},
		{"I actually like it.", false},
	} {
		if got := hasCorrectionCue(tt.text); got != tt.want {
			t.Errorf("hasCorrectionCue(%q) = %v, want %v", tt.text, got, tt.want)
		}
	}
}

// One line per refine or style call carries its duration, outcome, warm flag
// and the stage's token counts, and never the text, so a slow call shows in the log.
func TestLLMCallLineHoldsTimingsNotText(t *testing.T) {
	a := refineAnswer{Text: "the secret words", Tokens: 12, Stopped: "end", PrefillMs: 80, GenerateMs: 250, Device: "gpu"}
	said := "Send the secret plan to Sarah, no, um, to to Priya, so, you know, today."
	work := refineWorkIn(said)
	got := llmCallLine("refine", "", outcomeAccepted, 335*time.Millisecond, false, a, &work, "tr_abc")
	want := "refine: outcome=accepted took_ms=335 warm=false tokens=12 stopped=end prefill_ms=80 generate_ms=250 device=gpu" +
		" would_skip=false cue=1 filler=1 soft=2 repeat=1 tr=tr_abc"
	if got != want {
		t.Fatalf("got  %q\nwant %q", got, want)
	}
	// Neither the answer nor what was said reaches the line: not a word
	// of either, including the filler, cue and repeated words counted.
	for _, w := range append(strings.Fields("the secret words"), refineWords(said)...) {
		for _, f := range strings.Fields(got) {
			if _, v, ok := strings.Cut(f, "="); ok && strings.EqualFold(v, w) {
				t.Fatalf("%q from the text leaked into the log line: %q", w, got)
			}
		}
		if len(w) > 3 && strings.Contains(strings.ToLower(got), w) {
			t.Fatalf("%q from the text leaked into the log line: %q", w, got)
		}
	}
	warm := llmCallLine("style", "formal", outcomeError, 2*time.Second, true, refineAnswer{}, nil, "-")
	if warm != "style: outcome=error took_ms=2000 warm=true style=formal tr=-" {
		t.Fatalf("got %q", warm)
	}
}

// would_skip on the refine log line: a dictation with no correction cue, no
// filler and no stuttered repeat has nothing the model may remove.
func TestRefineWork(t *testing.T) {
	for _, tt := range []struct {
		name, text string
		want       refineWork
	}{
		{"a clean sentence", "Open the settings and check the microphone.", refineWork{}},
		{"a one-word cue set off by commas", "Let's meet on Tuesday, no, Wednesday.", refineWork{Cue: true}},
		{"a cue word in an ordinary sentence is not a cue", "We should probably wait until Friday.", refineWork{}},
		{"a multi-word cue", "Send it to Sarah scratch that send it to Priya.", refineWork{Cue: true}},
		{"I mean is a cue, not two fillers", "Ship it Monday I mean Tuesday please.", refineWork{Cue: true}},
		{"a filler only", "Ship the build um tomorrow morning.", refineWork{Filler: 1}},
		{"a soft filler only", "So the build ships tomorrow morning.", refineWork{Soft: 1}},
		{"you know is a soft filler", "Open the door, you know, and come in.", refineWork{Soft: 1}},
		{"you alone is not", "Can you open the door for me?", refineWork{}},
		{"a stutter only", "Ship the the build tomorrow.", refineWork{Repeat: 1}},
		{"a stutter across punctuation", "Ship it. It ships tomorrow.", refineWork{Repeat: 1}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := refineWorkIn(tt.text)
			if got != tt.want {
				t.Errorf("refineWorkIn(%q) = %+v, want %+v", tt.text, got, tt.want)
			}
			if skip := got.wouldSkip(); skip != (tt.want == refineWork{}) {
				t.Errorf("wouldSkip = %v for %+v", skip, got)
			}
		})
	}
}

func editKinds(ops []editOp) string {
	var parts []string
	for _, op := range ops {
		parts = append(parts, string(op.kind)+strings.Join(op.words, " "))
	}
	return strings.Join(parts, "|")
}

// The word diff names what went and what came, removed before added. A word
// that only changed its capitals or punctuation stays one word, respelled.
func TestWordDiff(t *testing.T) {
	for _, tt := range []struct{ from, to, want string }{
		{"Let's meet on Tuesday, no, Wednesday.", "Let's meet on Wednesday.", "=Let's meet on|-Tuesday, no,|=Wednesday."},
		{"Why does it read it twice, though?", "Why does it actually read it twice?", "=Why does it|+actually|=read it|~twice, twice?|-though?"},
		{"so we ship it", "we ship it", "-so|=we ship it"},
		{"we ship it", "we ship it now", "=we ship it|+now"},
		{"one two", "three four", "-one two|+three four"},
		{"same words", "same words", "=same words"},
		{"that we build.", "that we build", "=that we|~build. build"},
		{"Wait, let's think.", "Let's think.", "-Wait,|~let's Let's|=think."},
	} {
		if got := editKinds(wordDiff(strings.Fields(tt.from), strings.Fields(tt.to))); got != tt.want {
			t.Errorf("%q -> %q:\n got %s\nwant %s", tt.from, tt.to, got, tt.want)
		}
	}
}

// Two long texts with nothing in common are shown as removed and added
// whole, without building a table for them.
func TestWordDiffPastItsBound(t *testing.T) {
	a := strings.Fields(strings.Repeat("alpha ", 600))
	b := strings.Fields(strings.Repeat("beta ", 600))
	ops := wordDiff(a, b)
	if len(ops) != 2 || ops[0].kind != '-' || len(ops[0].words) != 600 || ops[1].kind != '+' || len(ops[1].words) != 600 {
		t.Errorf("got %d ops", len(ops))
	}
}

// A respelled word is marked only where its two spellings differ.
func TestRespelledMarksOnlyTheDifference(t *testing.T) {
	if got := respelledHTML("build.", "build"); !strings.HasPrefix(got, "build<del") || !strings.Contains(got, ">.</del>") || strings.Contains(got, "<ins") {
		t.Errorf("dropped full stop: %s", got)
	}
	if got := respelledHTML("let's", "Let's"); !strings.Contains(got, ">l</del>") || !strings.Contains(got, ">L</ins>") || !strings.HasSuffix(got, "et&#39;s") {
		t.Errorf("capital: %s", got)
	}
}

// A kept edit is one line: the words the model removed, struck through in
// place, and who removed them. The sentence is not shown a second time.
func TestChangeLineShowsWhatAKeptEditRemoved(t *testing.T) {
	said := "Let's meet on Tuesday, no, Wednesday."
	e := dictationEntry{Heard: said, Repaired: said, Shaped: said,
		Refined: "Let's meet on Wednesday.", Proposed: "Let's meet on Wednesday.", Text: "Let's meet on Wednesday.",
		RefineNote: "cleaned up by the local model (640ms)"}
	trail := dictationTrailHTML(e, true)
	for _, want := range []string{"changed from what was heard:", ">Let&#39;s meet on<", ">Tuesday, no,</del>", ">Wednesday.<", "· cleaned up by the local model<"} {
		if !strings.Contains(trail, want) {
			t.Errorf("missing %q in %s", want, trail)
		}
	}
	for _, not := range []string{"heard: “", "640ms", "<ins", "not used"} {
		if strings.Contains(trail, not) {
			t.Errorf("%q in %s", not, trail)
		}
	}
}

// Every step that changed words is named on the one line: here a correction
// rule and the chat profile, with the model having changed nothing.
func TestChangeLineNamesEachStepThatChangedIt(t *testing.T) {
	e := dictationEntry{Heard: "Ask Clod about the Jason file.", Repaired: "Ask Claude about the JSON file.",
		Repair: speech.RepairNote{RulesChanged: true},
		Shaped: "Ask Claude about the JSON file", Refined: "Ask Claude about the JSON file", Text: "Ask Claude about the JSON file",
		Profile: "chat", ProfileFrom: "terminal", RefineNote: "unchanged by the model (140ms)"}
	trail := dictationTrailHTML(e, true)
	for _, want := range []string{">Clod</del>", ">Claude</ins>", ">Jason</del>", ">JSON</ins>", "· your corrections · formatted as chat (terminal app)<"} {
		if !strings.Contains(trail, want) {
			t.Errorf("missing %q in %s", want, trail)
		}
	}
	if strings.Contains(trail, "model") || strings.Count(trail, "formatted as chat") != 1 {
		t.Errorf("trail: %s", trail)
	}
}

// The case that confused: a terminal dictation whose only change is the full
// stop the chat profile drops, and a model edit that was refused. The trail
// says three short things and does not repeat the sentence: no change line
// (nothing but punctuation changed), the suggestion marked as not used with
// the word it would have dropped, and the profile.
func TestTrailForARefusedEditInAChatProfile(t *testing.T) {
	heard := "I think I'm confused about what you're suggesting that we build."
	shaped := "I think I'm confused about what you're suggesting that we build"
	e := dictationEntry{Heard: heard, Repaired: heard, Shaped: shaped, Refined: shaped, Text: shaped,
		Profile: "chat", ProfileFrom: "terminal",
		Proposed:   "I think I'm confused about what you're suggesting we build",
		RefineNote: `model's edit refused: the model removed "that", which is not a filler word`}
	trail := dictationTrailHTML(e, true)
	for _, want := range []string{
		"not used, suggested by the local model:", "… what you&#39;re suggesting<", ">that</del>", ">we build<",
		"· removed &#34;that&#34;, which is not a filler word<", "formatted as chat (terminal app)",
	} {
		if !strings.Contains(trail, want) {
			t.Errorf("missing %q in %s", want, trail)
		}
	}
	for _, not := range []string{"heard: “", "changed from what was heard", "model&#39;s edit refused", "I think I&#39;m confused"} {
		if strings.Contains(trail, not) {
			t.Errorf("%q in %s", not, trail)
		}
	}
}

// A refused edit that added words shows them, underlined, as not used.
func TestSuggestionLineShowsARefusedEdit(t *testing.T) {
	said := "Why does it read it twice, though?"
	e := dictationEntry{Heard: said, Repaired: said, Shaped: said, Refined: said, Text: said,
		Proposed:   "Why does it really truly actually read it twice, though?",
		RefineNote: "model's edit refused: the model added 3 words that were not said"}
	line := suggestionLineHTML(e)
	if !strings.Contains(line, "not used, suggested by the local model:") || !strings.Contains(line, ">really truly actually</ins>") || !strings.Contains(line, "· added 3 words that were not said<") {
		t.Errorf("line: %s", line)
	}
	if changeLineHTML(e) != "" {
		t.Errorf("nothing changed in what was typed: %s", changeLineHTML(e))
	}
}

// A refusal with nothing to show (the model answered nothing) is still said.
func TestTrailSaysARefusalItCannotShow(t *testing.T) {
	e := typedAsHeard("Let's meet on Wednesday.")
	e.RefineNote = "model's edit refused: the model answered nothing"
	if trail := dictationTrailHTML(e, true); !strings.Contains(trail, "the model answered nothing") {
		t.Errorf("trail: %s", trail)
	}
}

// No lines without a change: typed as heard, a model answer that differs
// only in spacing, nothing typed.
func TestEditLinesAreQuietWithoutAnEdit(t *testing.T) {
	for _, e := range []dictationEntry{
		typedAsHeard("Snap left."),
		{Heard: "Hello there.", Shaped: "Hello there.", Refined: "Hello there.", Proposed: "Hello  there.", Text: "Hello there."},
		{Heard: "So.", Shaped: "", Proposed: "", Text: ""},
	} {
		if line := changeLineHTML(e) + suggestionLineHTML(e); line != "" {
			t.Errorf("%+v: %s", e, line)
		}
	}
}

// Beside removed words, a word that only changed its capital or lost a comma
// is shown as the word it became, unmarked.
func TestChangeLineLeavesRespelledWordsUnmarkedBesideRealChanges(t *testing.T) {
	said := "Wait, let's think, um, about it."
	kept := "Let's think about it"
	line := changeLineHTML(dictationEntry{Heard: said, Repaired: said, Shaped: said, Refined: kept, Proposed: kept, Text: kept})
	if !strings.Contains(line, ">Wait,</del>") || !strings.Contains(line, ">Let&#39;s think<") || !strings.Contains(line, ">um,</del>") || !strings.Contains(line, ">about it<") {
		t.Errorf("line: %s", line)
	}
	if strings.Count(line, "<del") != 2 || strings.Contains(line, "<ins") {
		t.Errorf("a respelled word is marked: %s", line)
	}
}

// A correction rule that only respelled a word is shown with the word, and
// named: "github" to "GitHub" is a change to what was heard.
func TestChangeLineShowsACorrectionThatOnlyRespelled(t *testing.T) {
	e := dictationEntry{Heard: "open github.", Repaired: "open GitHub.", Shaped: "open GitHub.", Refined: "open GitHub.", Text: "open GitHub.",
		Repair: speech.RepairNote{RulesChanged: true}}
	trail := dictationTrailHTML(e, true)
	for _, want := range []string{"changed from what was heard:", ">gith</del>", ">GitH</ins>ub.", "· your corrections<"} {
		if !strings.Contains(trail, want) {
			t.Errorf("missing %q in %s", want, trail)
		}
	}
}

// The caret fit lowering a capital or dropping a full stop is said in a few
// words, without a line of marks; the space it adds is not a change.
func TestTrailNamesACaretFitThatChangedTheText(t *testing.T) {
	e := dictationEntry{Heard: "And then we ship.", Repaired: "And then we ship.", Shaped: "And then we ship.",
		Refined: "And then we ship.", Text: "and then we ship"}
	if trail := dictationTrailHTML(e, true); !strings.Contains(trail, caretFitNote) || strings.Contains(trail, "<del") {
		t.Errorf("trail: %s", trail)
	}
	h := newTestHost()
	resetDictationRing(h)
	h.recordDictation(dictationEntry{Heard: "And then we ship.", Repaired: "And then we ship.", Shaped: "And then we ship.",
		Refined: "And then we ship.", Text: " And then we ship."})
	if trail := dictationTrailHTML(h.snapshotDictations()[0], true); trail != "" {
		t.Errorf("a leading space is not a change: %s", trail)
	}
	// Beside a kept model edit it is one more cause on the change line.
	e = dictationEntry{Heard: "And um then we ship.", Repaired: "And um then we ship.", Shaped: "And um then we ship.",
		Refined: "And then we ship.", Proposed: "And then we ship.", Text: "and then we ship", RefineNote: "cleaned up by the local model (90ms)"}
	if trail := dictationTrailHTML(e, true); !strings.Contains(trail, "· cleaned up by the local model · "+caretFitNote+"<") {
		t.Errorf("trail: %s", trail)
	}
}

// A model edit that only moved punctuation is still shown: "cleaned up by
// the local model" with nothing marked would be a claim with no evidence.
func TestChangeLineShowsAKeptPunctuationEdit(t *testing.T) {
	e := dictationEntry{Heard: "Okay, so we ship.", Repaired: "Okay, so we ship.", Shaped: "Okay, so we ship.",
		Refined: "Okay so we ship.", Proposed: "Okay so we ship.", Text: "Okay so we ship.", RefineNote: "cleaned up by the local model (90ms)"}
	if line := changeLineHTML(e); !strings.Contains(line, "Okay<del") || !strings.Contains(line, ">,</del>") {
		t.Errorf("line: %s", line)
	}
}

// A small change in a long dictation shows the words around it, not all of it.
func TestChangeLineKeepsOnlyTheWordsAroundAChange(t *testing.T) {
	said := "one two three four five six seven eight um nine ten eleven twelve thirteen fourteen fifteen sixteen like seventeen eighteen nineteen twenty"
	kept := "one two three four five six seven eight nine ten eleven twelve thirteen fourteen fifteen sixteen seventeen eighteen nineteen twenty"
	line := changeLineHTML(dictationEntry{Heard: said, Repaired: said, Shaped: said, Refined: kept, Proposed: kept, Text: kept})
	for _, want := range []string{"… six seven eight<", ">um</del>", ">nine ten eleven … fourteen fifteen sixteen<", ">like</del>", ">seventeen eighteen nineteen …<"} {
		if !strings.Contains(line, want) {
			t.Errorf("missing %q in %s", want, line)
		}
	}
	if strings.Contains(line, "twelve") || strings.Contains(line, "one two") {
		t.Errorf("unchanged words far from a change are shown: %s", line)
	}
}

// What was said is text, never markup.
func TestEditLinesEscapeWhatWasSaid(t *testing.T) {
	e := dictationEntry{Heard: "type <b>bold</b> um here", Shaped: "type <b>bold</b> um here",
		Refined: "type <b>bold</b> here", Proposed: "type <b>bold</b> here", Text: "type <b>bold</b> here"}
	if line := changeLineHTML(e); strings.Contains(line, "<b>") || !strings.Contains(line, "&lt;b&gt;bold&lt;/b&gt;") {
		t.Errorf("line: %s", line)
	}
	e = dictationEntry{Heard: "a <i>x</i> b c", Shaped: "a <i>x</i> b c", Refined: "a <i>x</i> b c", Text: "a <i>x</i> b c",
		Proposed: "a <i>x</i> <u>new</u> words here b c", RefineNote: "model's edit refused: the model added 3 words <s>"}
	if line := suggestionLineHTML(e); strings.Contains(line, "<i>") || strings.Contains(line, "<u>") || strings.Contains(line, "<s>") {
		t.Errorf("line: %s", line)
	}
}

// A sound-alike rewrite is named as itself, not as a correction rule: the
// user wrote no rule for that spelling.
func TestChangeLineNamesASoundAlikeRewrite(t *testing.T) {
	e := dictationEntry{Heard: "open UdaNote.", Repaired: "open oodanote.", Shaped: "open oodanote.", Refined: "open oodanote.", Text: "open oodanote.",
		Repair: speech.RepairNote{SoundAlikes: []speech.SoundAlike{{Heard: "UdaNote", Wrote: "oodanote"}}}}
	trail := dictationTrailHTML(e, true)
	if !strings.Contains(trail, "· sounded like a word you taught<") {
		t.Errorf("missing the sound-alike cause in %s", trail)
	}
	if strings.Contains(trail, "your corrections") {
		t.Errorf("a sound-alike rewrite named as a correction rule: %s", trail)
	}
}
