package main

import (
	"fmt"
	"html"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	branchkit "github.com/branchkit/plugin-sdk-go"
	"github.com/branchkit/plugin-sdk-go/ui"

	"github.com/branchkit/branchkit-plugin-voice/speech"
	"github.com/branchkit/branchkit-plugin-voice/views"
)

// Recent dictations — the Option+B "Dictation" HUD tab, and the answer to
// "where did my text go?"
//
// A dictated transcript is typed at the cursor and then, as far as the user is
// concerned, gone. If focus moved mid-transcribe, the app swallowed the paste,
// or it landed in the wrong window, the words exist only in platform.log. That
// is a recovery problem, not a nostalgia one, and it is the single most
// annoying way to lose a long dictation.
//
// IN-MEMORY ONLY, deliberately. Command history has a durable half
// (`recognition_log`) because margins are training data; prose is not. Writing
// the user's dictated sentences to a new on-disk store is a fresh category of
// data-at-rest and wants an explicit decision, not a default — and it would buy
// little, since recovery is a "just now" need. Nor does voice log them: the
// platform's own transcript lines keep the words only under its log-recording
// setting (on by default in a dev build, off in a release build), so that is
// the one place to dig further back.
//
// A pure VIEW of transcripts the plugin already handles: no new subscription,
// timer, or sensor, so it does not trip the one-in-one-out sensing freeze.

const dictationHistoryCap = 15

// dictationEntry is one dictation's trip through the text pipeline:
// what each step produced, and the facts that decided it. The
// record is what makes cleanup visible and reversible: the panel shows what a
// step changed, "Fix a word" picks from what Whisper actually heard, and
// "type original" can put the unedited transcript back.
type dictationEntry struct {
	ID string
	At time.Time
	// Heard is the speech stage's transcript, before any step touched it.
	Heard string
	// Repaired is Heard after the repair step: corrections (the
	// hallucination filter among them), the all-caps fix, and for a speak
	// session the stop-phrase backstop.
	Repaired string
	// Repair is what that step did: whether a rule changed the text, and
	// which stretches the sound-alike check rewrote to a taught word.
	Repair speech.RepairNote
	// Shaped is Repaired after the dictation profile.
	Shaped string
	// Refined is Shaped after the refine step (refine.go): the local model's
	// clean-up when it ran and its edit was accepted, else Shaped.
	Refined string
	// RefineNote says what the refine step did: cleaned up, unchanged,
	// refused (and why), skipped (and why), or "" when it is switched off.
	RefineNote string
	// Proposed is what the model answered when that differed from Shaped,
	// whether the edit was kept (then it equals Refined) or refused. A
	// refused one is shown as a suggestion that was not used
	// (suggestionLineHTML). In memory only, like the rest of the record;
	// never logged.
	Proposed string
	// Text is what was sent to the user: typed at the caret (seam
	// included), or kept on the clipboard when focus moved. Empty when a step
	// removed everything, which is itself worth seeing. It reached them
	// unless TypeError is set.
	Text string
	// TypeError is why typing Text failed (input.type_text refused or
	// errored), so nothing landed. The overlay saying so closes after a few
	// seconds; this is what stays.
	TypeError string
	// Profile is the profile applied ("" = prose), and ProfileFrom what chose
	// it: "mode" (an active mode declared it), "app" (your per-app setting),
	// a trait name (the app's kind, e.g. "terminal"), or "" for the default.
	Profile     string
	ProfileFrom string
	// App is the app focused when the hold ended; Kept means focus had moved
	// by the time the text arrived, so it went to the clipboard instead.
	App  string
	Kept bool
	// Caret says whether the text around the caret could be read ("read") or
	// not ("none"), i.e. whether the seam was fitted.
	Caret string
	Speak bool
	// Confidence and WordScores are the speech stage's own scores for Heard
	// (word scores aligned to its words; positive = the decoder was better
	// than even odds on the word). Absent when the stage sent none. Kept as
	// evidence for later steps (learned corrections, refinement), not shown.
	Confidence *float64
	WordScores []float64
}

// recordDictation appends a dictation to the ring. Skipped only when nothing
// was heard: a transcript that a step reduced to nothing (the hallucination
// filter blanking "So.") is recorded, because "where did my word go?" has
// to be answerable.
func (h *Host) recordDictation(e dictationEntry) {
	e.Text = strings.TrimSpace(e.Text)
	if strings.TrimSpace(e.Heard) == "" && e.Text == "" {
		return
	}
	e.ID = speech.SimpleID()
	e.At = time.Now()
	h.dictationMu.Lock()
	h.dictationEntries = append(h.dictationEntries, e)
	if len(h.dictationEntries) > dictationHistoryCap {
		h.dictationEntries = h.dictationEntries[len(h.dictationEntries)-dictationHistoryCap:]
	}
	h.dictationMu.Unlock()
	// An open Settings page shows this list: redraw it, after the entry is
	// in the ring, so the new dictation appears without a reload.
	h.redrawSettings()
}

// snapshotDictations returns the ring newest-first.
func (h *Host) snapshotDictations() []dictationEntry {
	h.dictationMu.Lock()
	defer h.dictationMu.Unlock()
	out := make([]dictationEntry, len(h.dictationEntries))
	for i, e := range h.dictationEntries {
		out[len(h.dictationEntries)-1-i] = e
	}
	return out
}

// findDictation returns the entry with this id, or nil once it has rolled off.
func (h *Host) findDictation(id string) *dictationEntry {
	h.dictationMu.Lock()
	defer h.dictationMu.Unlock()
	for i := range h.dictationEntries {
		if h.dictationEntries[i].ID == id {
			e := h.dictationEntries[i]
			return &e
		}
	}
	return nil
}

// NOTE ON RECOVERY, and why there is no one-click Copy button.
//
// The obvious affordance is a button that puts the text back on the clipboard.
// `input.clipboard_write` requires the `clipboard` capability, and voice
// does not hold it — its privileges are input, dispatch, microphone,
// events.speech, events.*, system.indicator, notifications and
// stage.neural_engine. Adding one for a convenience button is a real expansion
// of what this plugin may do, it would surface as a new grant the user has to
// approve, and it is not a call to make quietly on the way past.
//
// Re-inserting with `input.type_text` (which voice DOES hold) was the other
// option and is worse: it types wherever focus happens to be now, which is
// exactly how the text went missing in the first place.
//
// So the panel shows the text, selectable, and the user copies it. That solves
// the actual problem — the words are not lost — without touching the
// permission surface. If a Copy button is wanted later it is a one-line
// manifest change plus a grant, and it should be decided on its own merits.

// renderDictationHistoryHTML renders the Dictation HUD tab.
func (h *Host) renderDictationHistoryHTML() string {
	entries := h.snapshotDictations()
	if len(entries) == 0 {
		return `<div style="padding:14px;opacity:.6;font-size:12px">` +
			`No dictations yet this session. Hold ` + keyName("opt+t") + ` and speak.</div>`
	}
	var b strings.Builder
	b.WriteString(`<div data-signals:fix-row__ifmissing="''" ` +
		`data-signals:fix-heard__ifmissing="''" data-signals:fix-correct__ifmissing="''" ` +
		`style="display:flex;flex-direction:column;gap:6px;padding:8px">`)
	b.WriteString(`<div style="font-size:10px;opacity:.5;padding:0 2px 2px">` +
		`Select text to copy it back, or fix a word it misheard. Say “type original” for the last one as it was heard.</div>`)
	for i, e := range entries {
		preview := clip(e.Text, 260)
		if preview == "" {
			preview = clip(e.Heard, 260)
		}
		// Words to pick for "Fix a word" come from what was HEARD: a
		// correction matches the transcript before any step touched it.
		heard := clip(e.Heard, 260)
		if heard == "" {
			heard = preview
		}
		id := jsEscapeID(e.ID)
		save := branchkit.MethodPost("dictation_correct", "{heard: $fixHeard, correct: $fixCorrect}")

		// The id lets a redraw match each row to itself: a new dictation is
		// inserted above the others, which keep their elements, so a text
		// selection or a half-typed correction in an older row survives.
		fmt.Fprintf(&b, `<div id="dictation-%s" style="padding:8px 10px;background:var(--scrim-2);border-radius:6px">`,
			html.EscapeString(e.ID))

		// Normal reading: plain, selectable, so a lost dictation can be copied
		// straight back out.
		fmt.Fprintf(&b,
			`<div data-show="$fixRow !== '%s'" style="font-size:12px;line-height:1.45;`+
				`word-wrap:break-word;user-select:text;-webkit-user-select:text;cursor:text">%s</div>`,
			id, html.EscapeString(preview))

		// Picking mode: the SAME text as clickable words.
		//
		// Typing out what it misheard was the worst part of this flow — you had
		// to read the transcript carefully and retype a word you did not choose
		// and might spell differently, to make a rule that only fires on an
		// exact match. The word is already on screen; clicking it is the whole
		// interaction. Only the correction still has to be typed.
		//
		// Two renderings rather than one clickable one, because plain text has
		// to stay SELECTABLE for the recovery case — word chips and a text
		// selection fight each other for the same drag.
		fmt.Fprintf(&b,
			`<div data-show="$fixRow === '%s'" style="display:none;font-size:12px;line-height:1.8;word-wrap:break-word">`, id)
		for _, w := range strings.Fields(heard) {
			// Trailing punctuation is part of the sentence, not of the word a
			// rule should match: "Whisperflow?" must yield "Whisperflow".
			word := strings.Trim(w, `.,!?;:"'()[]{}`)
			if word == "" {
				fmt.Fprintf(&b, `%s `, html.EscapeString(w))
				continue
			}
			// BOTH escapes, in this order, and the order is the bug this
			// nearly shipped with. `jsEscapeID` makes the value safe as a
			// JavaScript string literal; it does nothing about HTML. A word
			// containing a quote became `\"` — which HTML still reads as the
			// attribute's closing quote, breaking out of the attribute
			// entirely. Escaping the JS-escaped text for HTML closes it: the
			// browser decodes `&#34;` back to `"` only after the attribute
			// boundary is settled, so the expression sees what it should.
			fmt.Fprintf(&b,
				`<span role="button" tabindex="0" data-on:click="$fixHeard = '%s'" `+
					`style="cursor:pointer;padding:1px 3px;border-radius:3px;`+
					`background:var(--scrim-4)" `+
					`title="use this word">%s</span> `,
				html.EscapeString(jsEscapeID(word)), html.EscapeString(w))
		}
		b.WriteString(`</div>`)

		b.WriteString(dictationTrailHTML(e, i == 0))

		fmt.Fprintf(&b,
			`<div style="display:flex;gap:8px;align-items:center;margin-top:3px">`+
				`<span style="font-size:10px;opacity:.5">%s</span>`+
				`<button class="small" data-show="$fixRow !== '%s'" `+
				`data-on:click="$fixRow = '%s'; $fixHeard = ''; $fixCorrect = ''" `+
				`title="Teach it a word it got wrong here">Fix a word</button>`+
				`%s</div>`,
			html.EscapeString(relTime(e.At)), id, id, h.styleControlHTML(e))

		fmt.Fprintf(&b,
			`<div data-show="$fixRow === '%s'" style="display:none;gap:6px;margin-top:6px;align-items:center">`+
				`<span style="font-size:11px;opacity:.6">heard:</span> `+
				// VALUE form, not the `data-bind:name` key form. HTML lowercases
				// attribute names, so a camelCase bind KEY yields an all-lowercase signal, while
				// the click handler and `data-signals:fix-heard` both address
				// `$fixHeard` — two different signals, and the symptom is exactly
				// what it looked like: clicking a word did nothing visible. The
				// docs recommend this form for templated markup for this reason.
				`<input type="text" data-bind="fixHeard" placeholder="click a word above" `+
				`style="width:30%%;padding:4px 6px;border-radius:4px;border:1px solid var(--border,#333);`+
				`background:var(--bg-input);color:var(--_ink);font-size:12px"> `+
				`<span style="font-size:11px;opacity:.6">→</span> `+
				`<input type="text" data-bind="fixCorrect" placeholder="should be…" `+
				`style="width:30%%;padding:4px 6px;border-radius:4px;border:1px solid var(--border,#333);`+
				`background:var(--bg-input);color:var(--_ink);font-size:12px"> `+
				`<button class="small" data-on:click="%s; $fixRow = ''">Save</button> `+
				`<button class="small" data-on:click="$fixRow = ''">Cancel</button>`+
				`</div>`,
			id, html.EscapeString(save))

		b.WriteString(`</div>`)
	}
	b.WriteString(`</div>`)
	return b.String()
}

// handleRetypeLast types the newest Recent dictation again at the cursor
// ("type again"): the rescue for text that went to the
// wrong place, was kept on the clipboard because focus moved, or was typed
// into an app that dropped it. With form "raw" ("type original") it types
// what was heard instead, before corrections and the profile: the way back
// from a cleanup that made it worse. Either way the text is fitted to the
// caret it lands at NOW, not the one it was first typed at. History stays in
// memory for the session only, so after a restart there is nothing to retype.
func (h *Host) handleRetypeLast(req *branchkit.OnActionRequest) (any, error) {
	var p RetypeLastParams
	if err := req.UnmarshalParams(&p); err != nil {
		return nil, err
	}
	entries := h.snapshotDictations()
	if len(entries) == 0 {
		branchkit.Logf("voice", "retype last: no dictation this session")
		return h.handled(), nil
	}
	raw := p.Form != nil && *p.Form == "raw"
	text := retypeSource(entries[0], raw)
	if text == "" {
		branchkit.Logf("voice", "retype last: nothing to type (raw=%v)", raw)
		return h.handled(), nil
	}
	text, caret := h.fitDictationToCaret(text)
	branchkit.Logf("voice", "retype last: %d chars (raw=%v caret=%s) tr=%s", len(text), raw, caret, h.traceID())
	err := h.plugin.InputTypeText(branchkit.InputTypeTextRequest{Text: text})
	if err != nil {
		h.reportTypingFailure(err)
	}
	if err == nil && !raw {
		h.clearTypingFailure(entries[0].ID)
	}
	return h.handled(), nil
}

// clearTypingFailure marks a dictation whose text "type again" just typed
// as having landed. Without it the entry keeps saying "not typed" after the
// retype worked, and a second retry types it twice. Only that case changes
// the record: a failed retype says nothing about the original attempt (the
// overlay reports it), and "type original" types different text.
func (h *Host) clearTypingFailure(id string) {
	h.dictationMu.Lock()
	defer h.dictationMu.Unlock()
	for i := range h.dictationEntries {
		if h.dictationEntries[i].ID == id {
			h.dictationEntries[i].TypeError = ""
			return
		}
	}
}

// retypeSource is the text a retype starts from, before the caret fit: what
// was heard for "raw", else the shaped text (the seam is refitted, so the
// typed text's own leading space is not reused).
func retypeSource(e dictationEntry, raw bool) string {
	if raw {
		return strings.TrimSpace(e.Heard)
	}
	if e.Refined != "" {
		return e.Refined
	}
	if e.Shaped != "" {
		return e.Shaped
	}
	return e.Text
}

// clip shortens s to n bytes on a rune boundary, with an ellipsis.
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "…"
}

// dictationTrailHTML says what happened to one dictation between the
// microphone and the caret, when anything did. Nothing at all for the common
// case, a transcript typed as heard.
//
// Up to three lines, each answering one question:
//
//   - what is different from what was heard: the words that changed, marked
//     in place (changeLineHTML), followed by which steps changed them;
//   - what the local model wanted and did not get (suggestionLineHTML);
//   - where the text went if not to the caret, and anything that failed.
//
// It used to be one run of notes: the whole sentence again as `heard: “…”`
// whenever a full stop was dropped, then "formatted as chat", then "model's
// edit refused: the model removed "that" with no correction to justify it".
// Read together that says the model removed a word, when nothing but a full
// stop had changed (the owner, 2026-11-27: "I'm confused what the change is
// based on what is shown"). So a line now shows a change only if the typed
// text has one, a refused edit is named as not used, and a model that ran
// and changed nothing is not mentioned.
//
// newest says this is the most recent dictation: the only one "type again"
// retypes, so the only one whose failure note offers it.
func dictationTrailHTML(e dictationEntry, newest bool) string {
	var b strings.Builder
	change := changeLineHTML(e)
	b.WriteString(change)
	suggestion := suggestionLineHTML(e)
	b.WriteString(suggestion)

	var notes []string
	if strings.TrimSpace(e.Heard) != "" && e.Text == "" {
		notes = append(notes, "removed by a correction rule")
	}
	// The change line names the steps that changed words. Without one, the
	// profile's punctuation is still worth a few words, and a model call
	// that failed still explains a wait.
	if change == "" {
		if f := formattedNote(e); f != "" {
			notes = append(notes, f)
		}
		if caretFitChanged(e) {
			notes = append(notes, caretFitNote)
		}
	}
	if suggestion == "" && !modelEditKept(e) && refineNoteIsNews(e.RefineNote) {
		notes = append(notes, e.RefineNote)
	}
	if e.Kept {
		notes = append(notes, "focus moved, so it went to the clipboard")
	}
	if e.TypeError != "" {
		note := "not typed: " + clip(e.TypeError, 160)
		if newest {
			note += " (say “type again”)"
		}
		notes = append(notes, note)
	}
	if e.Speak {
		notes = append(notes, "speak session")
	}
	if len(notes) > 0 {
		b.WriteString(`<div style="font-size:10px;opacity:.6;margin-top:3px;word-wrap:break-word">`)
		b.WriteString(html.EscapeString(strings.Join(notes, " · ")))
		b.WriteString(`</div>`)
	}
	return b.String()
}

// formattedNote says which profile shaped the text and why it applied, or ""
// when no profile changed anything.
func formattedNote(e dictationEntry) string {
	if e.Repaired == e.Shaped || e.Profile == "" {
		return ""
	}
	why := ""
	switch e.ProfileFrom {
	case "mode":
		why = " (from the active mode)"
	case "app":
		why = " (your setting for this app)"
	case "":
	default:
		why = " (" + e.ProfileFrom + " app)"
	}
	return "formatted as " + e.Profile + why
}

// caretFitNote names the last step: the text's first capital and final
// punctuation made to agree with what is already around the caret.
const caretFitNote = "fitted to the text at the cursor"

// caretFitChanged reports whether fitting the text to the caret changed
// more than the space before it (Text is recorded without that space).
func caretFitChanged(e dictationEntry) bool {
	refined := strings.TrimSpace(e.Refined)
	return refined != "" && e.Text != "" && refined != e.Text
}

// modelEditKept reports whether the model changed the text and its answer
// is what was typed. Refined is empty when no model step ran at all.
func modelEditKept(e dictationEntry) bool {
	refined := strings.TrimSpace(e.Refined)
	return refined != "" && refined != strings.TrimSpace(e.Shaped)
}

// refineNoteIsNews reports whether a refine note says something the person
// would want told when no line shows the model's edit: a call that failed or
// timed out (it explains a wait), a refusal with nothing to show. Not a
// skip, and not a model that changed nothing: the clean-up's "unchanged by
// the model", or a style's "written as Formal" when the rewrite it kept is
// the text it was given (a rewrite that did change it is named on the
// change line).
func refineNoteIsNews(note string) bool {
	for _, quiet := range []string{"skipped:", "unchanged by the model", "written as "} {
		if strings.HasPrefix(note, quiet) {
			return false
		}
	}
	return note != ""
}

// styleControlHTML is the style control on one recent dictation: the moment a
// dictation came out wrong for an app is the moment to choose that app's
// style. Nothing for a speak session or a dictation with no known app.
func (h *Host) styleControlHTML(e dictationEntry) string {
	if e.App == "" || e.Speak {
		return ""
	}
	name := h.appDisplayName(e.App)
	// The app's exception, "" when it follows the default. The picker marks
	// that, not the resolved style: every button sets the exception, so
	// marking the resolved style would make clicking the marked button pin
	// the app (and stop it following later default changes). Default sets
	// it back to following the default.
	current := h.appStyleFor(e.App)
	// No model: no style takes effect and nothing can be chosen, so nothing
	// is marked, as in the Styles section.
	ready := styleModelReady()
	if !ready {
		current = "-"
	}
	defLabel := "Default"
	if d := h.defaultStyle(); d != "" {
		defLabel = "Default (" + styleLabel(d) + ")"
	}
	choices := append([]views.StyleChoice{{ID: "", Label: defLabel}}, views.RowStyleChoices...)
	var b strings.Builder
	fmt.Fprintf(&b, `<span style="margin-left:auto;font-size:10px;opacity:.6">Style in %s:</span>`+
		`<span role="group" aria-label="Style in %s" style="display:inline-flex;gap:4px">`,
		html.EscapeString(name), html.EscapeString(name))
	for _, c := range choices {
		if !ready {
			fmt.Fprintf(&b, `<button class="%s" aria-pressed="%t" aria-disabled="true" title="Download the style model first" style="opacity:.45;pointer-events:none">%s</button>`,
				views.StyleBtnClass(current, c.ID), current == c.ID, html.EscapeString(c.Label))
			continue
		}
		set := branchkit.MethodPost("app_styles/set", ui.Args("bundle_id", e.App, "style", c.ID))
		fmt.Fprintf(&b, `<button class="%s" aria-pressed="%t" data-on:click="%s">%s</button>`,
			views.StyleBtnClass(current, c.ID), current == c.ID, html.EscapeString(set), html.EscapeString(c.Label))
	}
	b.WriteString(`</span>`)
	return b.String()
}

// editContext is how many unchanged words are shown each side of a change;
// a longer unchanged stretch is cut to an ellipsis, so a two-word change in
// a long dictation is two words to read, not a paragraph.
const editContext = 3

// editDiffMaxCells bounds the word-diff table. Past it (two long texts with
// nothing in common at either end) the changed stretch is shown as removed
// and added whole.
const editDiffMaxCells = 250_000

// editOp is one run of a word diff: words both texts have ('='), words only
// the first has ('-'), words only the second has ('+'), or one word spelled
// differently in the two ('~', words = [before, after]): "build." against
// "build", "let's" against "Let's".
type editOp struct {
	kind  byte
	words []string
}

// sameWord reports whether two words are the same word, whatever their
// capitals and the punctuation around them.
func sameWord(a, b string) bool {
	return a == b || editWordKey(a) == editWordKey(b)
}

// editWordKey is a word without its case and surrounding punctuation; a
// token that is only punctuation is its own key.
func editWordKey(w string) string {
	k := strings.ToLower(strings.TrimFunc(w, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}))
	if k == "" {
		return w
	}
	return k
}

// wordDiff compares two texts word by word (whitespace-separated). A word
// that only changed its capitals or punctuation stays in place as a '~', so
// a dropped full stop is one mark on one word and not a word removed and
// another added. Between two kept words the removed words come first, then
// the added ones.
func wordDiff(a, b []string) []editOp {
	pre := 0
	for pre < len(a) && pre < len(b) && sameWord(a[pre], b[pre]) {
		pre++
	}
	suf := 0
	for suf < len(a)-pre && suf < len(b)-pre && sameWord(a[len(a)-1-suf], b[len(b)-1-suf]) {
		suf++
	}
	am, bm := a[pre:len(a)-suf], b[pre:len(b)-suf]

	var ops []editOp
	var dels, ins []string
	flush := func() {
		if len(dels) > 0 {
			ops = append(ops, editOp{'-', dels})
		}
		if len(ins) > 0 {
			ops = append(ops, editOp{'+', ins})
		}
		dels, ins = nil, nil
	}
	pair := func(x, y string) {
		flush()
		if x != y {
			ops = append(ops, editOp{'~', []string{x, y}})
			return
		}
		if n := len(ops); n > 0 && ops[n-1].kind == '=' {
			ops[n-1].words = append(ops[n-1].words, x)
			return
		}
		ops = append(ops, editOp{'=', []string{x}})
	}

	for i := 0; i < pre; i++ {
		pair(a[i], b[i])
	}
	if len(am)*len(bm) > editDiffMaxCells {
		dels, ins = am, bm
	} else {
		// lcs[i][j] is the longest common subsequence of am[i:] and bm[j:].
		lcs := make([][]int32, len(am)+1)
		for i := range lcs {
			lcs[i] = make([]int32, len(bm)+1)
		}
		for i := len(am) - 1; i >= 0; i-- {
			for j := len(bm) - 1; j >= 0; j-- {
				switch {
				case sameWord(am[i], bm[j]):
					lcs[i][j] = lcs[i+1][j+1] + 1
				case lcs[i+1][j] >= lcs[i][j+1]:
					lcs[i][j] = lcs[i+1][j]
				default:
					lcs[i][j] = lcs[i][j+1]
				}
			}
		}
		i, j := 0, 0
		for i < len(am) && j < len(bm) {
			switch {
			case sameWord(am[i], bm[j]):
				pair(am[i], bm[j])
				i, j = i+1, j+1
			case lcs[i+1][j] >= lcs[i][j+1]:
				dels = append(dels, am[i])
				i++
			default:
				ins = append(ins, bm[j])
				j++
			}
		}
		dels = append(dels, am[i:]...)
		ins = append(ins, bm[j:]...)
	}
	flush()
	for i := 0; i < suf; i++ {
		pair(a[len(a)-suf+i], b[len(b)-suf+i])
	}
	return ops
}

// settleRespelled is a diff with each respelled word shown as the unchanged
// word it became. Beside words that were removed or added, a struck comma
// or a swapped capital is a speck that reads as damage; the typed text
// above the line shows the punctuation anyway.
func settleRespelled(ops []editOp) []editOp {
	var out []editOp
	for _, op := range ops {
		if op.kind == '~' {
			op = editOp{'=', op.words[1:]}
		}
		if n := len(out); n > 0 && op.kind == '=' && out[n-1].kind == '=' {
			out[n-1].words = append(append([]string(nil), out[n-1].words...), op.words...)
			continue
		}
		out = append(out, op)
	}
	return out
}

// editChanges counts a diff's changes: words removed or added, and words
// respelled (capitals or punctuation only).
func editChanges(ops []editOp) (words, respelled int) {
	for _, op := range ops {
		switch op.kind {
		case '-', '+':
			words += len(op.words)
		case '~':
			respelled++
		}
	}
	return words, respelled
}

// Removed against added must read apart without colour: struck through
// against underlined. Each sets its own colour and background: Stellar's
// normalize paints del and ins in their background colour (a redaction
// look), which drew every removed word as a blank bar.
const (
	editDelOpen = `<del title="removed" style="color:inherit;background:none;text-decoration:line-through;opacity:.6">`
	editInsOpen = `<ins title="added" style="color:inherit;text-decoration:underline;background:var(--scrim-4);border-radius:3px;padding:0 2px">`
)

// editDiffHTML draws a diff in place: removed words struck through, added
// words underlined, a respelled word marked only where it differs, and a
// few unchanged words around each for place.
func editDiffHTML(ops []editOp) string {
	var b strings.Builder
	for k, op := range ops {
		if k > 0 {
			b.WriteString(" ")
		}
		switch op.kind {
		case '-':
			b.WriteString(editDelOpen + html.EscapeString(strings.Join(op.words, " ")) + `</del>`)
		case '+':
			b.WriteString(editInsOpen + html.EscapeString(strings.Join(op.words, " ")) + `</ins>`)
		case '~':
			b.WriteString(respelledHTML(op.words[0], op.words[1]))
		default:
			fmt.Fprintf(&b, `<span style="opacity:.75">%s</span>`,
				html.EscapeString(unchangedContext(op.words, k == 0, k == len(ops)-1)))
		}
	}
	return b.String()
}

// respelledHTML is one word whose spelling changed, marked only between
// what its two spellings share: "build." to "build" strikes the full stop.
func respelledHTML(from, to string) string {
	x, y := []rune(from), []rune(to)
	pre := 0
	for pre < len(x) && pre < len(y) && x[pre] == y[pre] {
		pre++
	}
	suf := 0
	for suf < len(x)-pre && suf < len(y)-pre && x[len(x)-1-suf] == y[len(y)-1-suf] {
		suf++
	}
	var b strings.Builder
	b.WriteString(html.EscapeString(string(x[:pre])))
	if mid := x[pre : len(x)-suf]; len(mid) > 0 {
		b.WriteString(editDelOpen + html.EscapeString(string(mid)) + `</del>`)
	}
	if mid := y[pre : len(y)-suf]; len(mid) > 0 {
		b.WriteString(editInsOpen + html.EscapeString(string(mid)) + `</ins>`)
	}
	b.WriteString(html.EscapeString(string(x[len(x)-suf:])))
	return b.String()
}

// unchangedContext is an unchanged run as a diff shows it: only the words
// beside a change, the rest an ellipsis.
func unchangedContext(words []string, first, last bool) string {
	switch {
	case first && len(words) > editContext:
		return "… " + strings.Join(words[len(words)-editContext:], " ")
	case last && len(words) > editContext:
		return strings.Join(words[:editContext], " ") + " …"
	case !first && !last && len(words) > 2*editContext+1:
		return strings.Join(words[:editContext], " ") + " … " + strings.Join(words[len(words)-editContext:], " ")
	}
	return strings.Join(words, " ")
}

// editLineHTML is one labelled diff line: what it is, the diff, and a few
// quiet words after it. Respelled words are marked only when they are the
// whole change.
func editLineHTML(attr, label string, ops []editOp, after []string) string {
	if words, _ := editChanges(ops); words > 0 {
		ops = settleRespelled(ops)
	}
	var b strings.Builder
	fmt.Fprintf(&b, `<div %s style="font-size:11px;line-height:1.5;margin-top:3px;`+
		`word-wrap:break-word;user-select:text;-webkit-user-select:text">`+
		`<span style="font-size:10px;opacity:.6">%s</span> %s`,
		attr, html.EscapeString(label), editDiffHTML(ops))
	if len(after) > 0 {
		fmt.Fprintf(&b, ` <span style="font-size:10px;opacity:.6">· %s</span>`,
			html.EscapeString(strings.Join(after, " · ")))
	}
	b.WriteString(`</div>`)
	return b.String()
}

// changeLineHTML shows how the typed text differs from what was heard, and
// which steps did it: a correction rule, the profile, the local model. One
// line for all of them, because the question is "what happened to my
// words", not which step to ask.
//
// Nothing when only capitals or punctuation differ and the profile or the
// caret fit did it: a chat profile drops the final full stop of nearly
// every dictation in a terminal, and a line per dictation saying so teaches
// the eye to skip the line. The trail's notes ("formatted as chat", "fitted
// to the text at the cursor") cover those in a few words. A correction rule
// or a kept model edit that only respelled a word ("github" to "GitHub") is
// shown: those are choices about the words, and a note naming the step
// without the word would be a claim with no evidence.
func changeLineHTML(e dictationEntry) string {
	from, to := strings.Fields(e.Heard), strings.Fields(e.Text)
	if len(from) == 0 || len(to) == 0 {
		return ""
	}
	ops := wordDiff(from, to)
	words, respelled := editChanges(ops)
	kept := modelEditKept(e)
	corrected := e.Repair.RulesChanged
	soundAlike := len(e.Repair.SoundAlikes) > 0
	if words == 0 && (respelled == 0 || !(kept || corrected || soundAlike)) {
		return ""
	}
	var by []string
	if corrected {
		by = append(by, "your corrections")
	}
	if soundAlike {
		by = append(by, "sounded like a word you taught")
	}
	if f := formattedNote(e); f != "" {
		by = append(by, f)
	}
	if kept {
		by = append(by, modelCause(e.RefineNote))
	}
	if caretFitChanged(e) {
		by = append(by, caretFitNote)
	}
	return editLineHTML("data-dictation-change", "changed from what was heard:", ops, by)
}

// modelCause names the model step that changed the text, from its note: a
// style ("written as Formal") or the clean-up. Without the time it took,
// which belongs in the log.
func modelCause(note string) string {
	if strings.HasPrefix(note, "written as ") {
		if i := strings.Index(note, " ("); i > 0 {
			return note[:i]
		}
		return note
	}
	return "cleaned up by the local model"
}

// suggestionLineHTML shows an edit the local model proposed and the checks
// refused: the edit, marked the same way, under a label that says it was
// not used, then why. The typed text is untouched by it, which is the first
// thing the line has to say: its old wording ("model's edit refused: the
// model removed "that"") read as a removal that had happened.
func suggestionLineHTML(e dictationEntry) string {
	if strings.TrimSpace(e.Proposed) == "" || strings.TrimSpace(e.Proposed) == strings.TrimSpace(e.Refined) {
		return ""
	}
	ops := wordDiff(strings.Fields(e.Shaped), strings.Fields(e.Proposed))
	if words, respelled := editChanges(ops); words == 0 && respelled == 0 {
		return ""
	}
	var why []string
	if _, reason, ok := strings.Cut(e.RefineNote, "refused: "); ok {
		why = append(why, strings.TrimPrefix(reason, "the model "))
	}
	return editLineHTML("data-model-suggestion", "not used, suggested by the local model:", ops, why)
}
