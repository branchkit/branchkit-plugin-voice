package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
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

// The panel says what the model did, and stays quiet when it was skipped.
func TestTrailNamesTheRefineOutcome(t *testing.T) {
	e := dictationEntry{Heard: "Tuesday, no, Wednesday.", Text: "Wednesday.", RefineNote: "cleaned up by the local model (1.2s)"}
	if trail := dictationTrailHTML(e, true); !strings.Contains(trail, "cleaned up by the local model") {
		t.Errorf("trail: %q", trail)
	}
	e = typedAsHeard("Snap left.")
	e.RefineNote = "skipped: too short to clean"
	if trail := dictationTrailHTML(e, true); trail != "" {
		t.Errorf("a skip needs no explanation: %q", trail)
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

// The word diff names what went and what came, removed before added, and
// treats a changed comma or capital as a change.
func TestWordDiff(t *testing.T) {
	for _, tt := range []struct{ from, to, want string }{
		{"Let's meet on Tuesday, no, Wednesday.", "Let's meet on Wednesday.", "=Let's meet on|-Tuesday, no,|=Wednesday."},
		{"Why does it read it twice, though?", "Why does it actually read it twice?", "=Why does it|+actually|=read it|-twice, though?|+twice?"},
		{"so we ship it", "we ship it", "-so|=we ship it"},
		{"we ship it", "we ship it now", "=we ship it|+now"},
		{"one two", "three four", "-one two|+three four"},
		{"same words", "same words", "=same words"},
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

// A kept edit shows the words the model removed, struck through, and the
// trail does not repeat the whole sentence as "heard:" beside it.
func TestModelEditShowsWhatAKeptEditRemoved(t *testing.T) {
	said := "Let's meet on Tuesday, no, Wednesday."
	e := dictationEntry{Heard: said, Repaired: said, Shaped: said,
		Refined: "Let's meet on Wednesday.", Proposed: "Let's meet on Wednesday.", Text: "Let's meet on Wednesday.",
		RefineNote: "cleaned up by the local model (640ms)"}
	edit := modelEditHTML(e)
	if !strings.Contains(edit, "model’s edit:") || !strings.Contains(edit, ">Tuesday, no,</del>") || strings.Contains(edit, "<ins") {
		t.Errorf("edit: %s", edit)
	}
	if trail := dictationTrailHTML(e, true); strings.Contains(trail, "heard:") || !strings.Contains(trail, "cleaned up by the local model") {
		t.Errorf("trail: %s", trail)
	}
	// A correction rule changed it too: the edit line no longer accounts for
	// everything, so what was heard is still shown.
	e.Heard = "Lets meet on Tuesday, no, Wednesday."
	if trail := dictationTrailHTML(e, true); !strings.Contains(trail, "heard:") {
		t.Errorf("trail after a correction: %s", trail)
	}
}

// A refused edit shows what was refused, and says it was not typed.
func TestModelEditShowsARefusedEdit(t *testing.T) {
	said := "Why does it read it twice, though?"
	e := dictationEntry{Heard: said, Repaired: said, Shaped: said, Refined: said, Text: said,
		Proposed:   "Why does it really truly actually read it twice, though?",
		RefineNote: "model's edit refused: the model added 3 words that were not said"}
	edit := modelEditHTML(e)
	if !strings.Contains(edit, "refused edit (not typed):") || !strings.Contains(edit, ">really truly actually</ins>") {
		t.Errorf("edit: %s", edit)
	}
}

// No model answer, or one that changed nothing, shows no edit line.
func TestModelEditIsQuietWithoutAnEdit(t *testing.T) {
	for _, e := range []dictationEntry{
		typedAsHeard("Snap left."),
		{Heard: "Hello there.", Shaped: "Hello there.", Refined: "Hello there.", Proposed: "Hello  there.", Text: "Hello there."},
		{Heard: "Hello there.", Shaped: "", Proposed: "Hello."},
	} {
		if edit := modelEditHTML(e); edit != "" {
			t.Errorf("%+v: %s", e, edit)
		}
	}
}

// A small edit in a long dictation shows the words around it, not all of it.
func TestModelEditKeepsOnlyTheWordsAroundAChange(t *testing.T) {
	said := "one two three four five six seven eight um nine ten eleven twelve thirteen fourteen fifteen sixteen like seventeen eighteen nineteen twenty"
	kept := "one two three four five six seven eight nine ten eleven twelve thirteen fourteen fifteen sixteen seventeen eighteen nineteen twenty"
	edit := modelEditHTML(dictationEntry{Shaped: said, Refined: kept, Proposed: kept})
	for _, want := range []string{"… six seven eight<", ">um</del>", ">nine ten eleven … fourteen fifteen sixteen<", ">like</del>", ">seventeen eighteen nineteen …<"} {
		if !strings.Contains(edit, want) {
			t.Errorf("missing %q in %s", want, edit)
		}
	}
	if strings.Contains(edit, "twelve") || strings.Contains(edit, "one two") {
		t.Errorf("unchanged words far from a change are shown: %s", edit)
	}
}

// What was said is text, never markup.
func TestModelEditEscapesWhatWasSaid(t *testing.T) {
	e := dictationEntry{Shaped: "type <b>bold</b> um here", Refined: "type <b>bold</b> here", Proposed: "type <b>bold</b> here"}
	if edit := modelEditHTML(e); strings.Contains(edit, "<b>") || !strings.Contains(edit, "&lt;b&gt;bold&lt;/b&gt;") {
		t.Errorf("edit: %s", edit)
	}
}
