//go:build compat

package compat

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/undervoke/agent-protocol-kit/message"
	"github.com/undervoke/agent-protocol-kit/session"
)

func (r *rig) store(surface session.Surface) session.Store {
	r.t.Helper()
	store, err := r.host().Store(surface)
	if err != nil {
		r.t.Fatal(err)
	}
	return store
}

func (r *rig) read(selection session.Selection) session.Conversation {
	r.t.Helper()
	c, err := session.Read(context.Background(), selection)
	if err != nil {
		r.t.Fatal(err)
	}
	return c
}

// saved waits until the only session of a store has ended its last turn.
func (r *rig) saved(store session.Store) session.Conversation {
	r.t.Helper()
	var c session.Conversation
	r.wait("the stored turn to complete", func() bool {
		list, err := store.List(context.Background(), 0)
		if err != nil || len(list) > 1 {
			r.t.Fatalf("saved sessions: %+v %v", list, err)
		}
		if len(list) == 0 {
			return false
		}
		if list[0].CWD != r.work || list[0].Title == "" {
			r.t.Fatalf("saved session: %+v", list[0])
		}
		c = r.read(session.Selection{Store: store, ID: list[0].ID, Unfinished: true})
		return len(c.Turns) > 0 && c.Turns[len(c.Turns)-1].State == session.Completed
	})
	return c
}

func texts(records []session.Record) string {
	var all strings.Builder
	for _, r := range records {
		for _, p := range r.Parts {
			all.WriteString(string(p.Kind) + " " + string(p.Input) + " " + p.Text + "\n")
		}
	}
	return all.String()
}

// stores checks that the store has the session, with an input that reached the
// model. A harness that stores its messages in another form otherwise reads as a
// session without them. Delete with the harness from session.Read.
func (r *rig) stores(connected session.Connection, input string) {
	r.t.Helper()
	c := r.saved(r.store(connected.Surface))
	if c.Identity != connected.Identity || !strings.Contains(texts(c.Context.Records), input) {
		r.t.Fatalf("stored: %+v", c)
	}
}

// keeps compares the context that is read after a compaction with the request
// that the harness made from it. A harness that marks a compaction in another
// way otherwise passes for one that never compacted, and a fork gets what the
// model no longer had.
func (r *rig) keeps(surface session.Surface, request int) {
	r.t.Helper()
	sent := r.m.call(request)
	c := r.saved(r.store(surface))
	if c.Context.Summary != session.ReadableSummary || len(c.Compactions) != 1 || !strings.Contains(texts(c.Context.Records), summarized) {
		r.t.Errorf("compactions: %+v", c.Compactions)
	}
	if !strings.Contains(texts(c.Records), "echo hi") {
		r.t.Error("the records lack what was compacted")
	}
	// The answer to the request came after it.
	for _, one := range c.Context.Records[:len(c.Context.Records)-1] {
		for _, p := range one.Parts {
			quoted, _ := json.Marshal(strings.TrimSpace(p.Text))
			if text := string(quoted[1 : len(quoted)-1]); one.Role != session.SystemRole && one.Kind != session.SummaryRecord && !strings.Contains(sent, text) {
				r.t.Errorf("the model did not get %+v", p)
			}
		}
	}
	if calls := strings.Count(texts(c.Context.Records), "echo hi"); (calls > 0) != strings.Contains(sent, "echo hi") {
		r.t.Errorf("the context has %d calls:\n%s\nsent:\n%.3000s", calls, texts(c.Context.Records), sent)
	}
}

// A new session can open although the harness drops what it does not recognize
// in it, which only the next request shows. Delete with the harness from
// session.Transfer.
//
// recovers stops a worker in its second turn, and continues its work in a new
// session. The second input has the text of the first, which has to stay.
func (r *rig) recovers(surface session.Surface, call func(string) reply, start func(resume *session.Saved) *message.Worker) {
	r.t.Helper()
	ctx := context.Background()
	r.m.script = []reply{call("echo 1 >> ran; echo RESULT-$((40+1))"), {Text: "ANSWER-1"}, call("echo 2 >> ran; echo RESULT-$((40+2))"), {Hang: true}, {Text: "ANSWER-2"}}
	w := start(nil)
	r.prompt(w)
	store := r.store(surface)
	first := r.saved(store)
	before, err := store.Mark(ctx, first.ID)
	if err != nil {
		r.t.Fatal(err)
	}
	injecting, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	receipt, _ := w.Inject(injecting, message.Message{Text: "OPEN-0"})
	r.m.call(3)
	// Claude Code stores what it did a moment later.
	r.wait("the unfinished turn", func() bool {
		return strings.Contains(texts(r.read(session.Selection{Store: store, ID: first.ID, Unfinished: true}).Records), "RESULT-42")
	})
	r.stopAll()

	input := session.Input{Before: &before, Text: "OPEN-0"}
	if surface == session.ClaudeStreamJSON {
		input = session.Input{ID: receipt.NativeID}
	}
	from := session.Selection{Store: store, ID: first.ID, Unfinished: true, Retry: &input}
	source, _ := os.ReadFile(first.Path)
	made, err := session.Transfer(ctx, from, session.Destination{Store: store, CWD: r.work})
	if err != nil || made.Outcome != session.Created || made.Retry.Outcome != session.Excluded {
		r.t.Fatalf("transfer: %+v %+v %v", made, made.Retry, err)
	}
	if after, _ := os.ReadFile(first.Path); string(after) != string(source) {
		r.t.Error("the source changed")
	}
	from.Unfinished, from.Retry = false, nil
	if fork := texts(r.read(from).Context.Records); !strings.Contains(fork, "ANSWER-1") || strings.Contains(fork, "RESULT-42") {
		r.t.Errorf("completed turns:\n%s", fork)
	}

	w = start(made.Session)
	injecting, cancel = context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	w.Inject(injecting, message.Message{Text: "NEXT-1"})
	sent := r.m.call(4)
	for _, text := range []string{"RESULT-41", "ANSWER-1", "RESULT-42", "NEXT-1"} {
		if !strings.Contains(sent, text) {
			r.t.Errorf("the resumed session lacks %s", text)
		}
	}
	if n := strings.Count(sent, "OPEN-0"); n != 1 {
		r.t.Errorf("the resumed session has the input %d times", n)
	}
	if ran, _ := os.ReadFile(filepath.Join(r.work, "ran")); string(ran) != "1\n2\n" {
		r.t.Errorf("tools ran: %q", ran)
	}
	if r.t.Failed() {
		r.t.Logf("changes %q\n%.6000s", made.Changes, sent)
	}
}

func TestClaudeTransfer(t *testing.T) {
	r := claudeRig(t)
	r.recovers(session.ClaudeStreamJSON, claudeTool, func(resume *session.Saved) *message.Worker {
		if resume != nil {
			return claudeStream(r, "--resume", resume.ID)
		}
		return claudeStream(r)
	})
}

func TestPiTransfer(t *testing.T) {
	r := piRig(t)
	r.recovers(session.PiRPC, piTool, func(resume *session.Saved) *message.Worker {
		if resume != nil {
			return piRPC(r, "--session", resume.Path)
		}
		return piRPC(r)
	})
}

func TestAntigravityTransfer(t *testing.T) {
	r := agyRig(t)
	r.recovers(session.AntigravityACP, agyTool, func(resume *session.Saved) *message.Worker {
		if resume != nil {
			return agyACP(r, resume.ID)
		}
		return agyACP(r)
	})
}

// opens continues a conversation of another machine in a terminal. There a
// harness restores more of a session than for a worker, such as its model, so a
// session that a worker resumes can still fail for the user. Delete each caller
// when its surface leaves conversation_transfer.
func (r *rig) opens(surface session.Surface, start func(made *session.Saved)) {
	r.t.Helper()
	record := func(turn string, role session.Role, part session.Part) session.Record {
		return session.Record{Kind: session.MessageRecord, Role: role, Turn: turn, Time: time.Now().Add(-time.Hour), Parts: []session.Part{part}}
	}
	said := func(turn string, role session.Role, text string) session.Record {
		return record(turn, role, session.Part{Kind: session.TextPart, Text: text})
	}
	c := session.Conversation{
		Turns: []session.Turn{{ID: "1", State: session.Completed}, {ID: "2", State: session.Interrupted}},
		Context: session.Context{Records: []session.Record{
			said("1", session.UserRole, "INPUT-1"),
			record("1", session.AssistantRole, session.Part{Kind: session.ToolCallPart, CallID: "call_1", Name: "Other", Input: json.RawMessage(`{"command":"CALL-1"}`)}),
			record("1", session.ToolRole, session.Part{Kind: session.ToolResultPart, CallID: "call_1", Name: "Other", Text: "RESULT-1"}),
			said("1", session.AssistantRole, "ANSWER-1"),
			said("2", session.UserRole, "INPUT-2"),
			record("2", session.AssistantRole, session.Part{Kind: session.ToolCallPart, CallID: "call_2", Name: "Other", Input: json.RawMessage(`{"command":"CALL-2"}`)}),
			record("2", session.ToolRole, session.Part{Kind: session.ToolResultPart, CallID: "call_2", Name: "Other", Text: "RESULT-2", Failed: true}),
		}},
	}
	made, err := session.Create(r.t.Context(), c, session.Destination{Store: r.store(surface), CWD: r.work})
	if err != nil || made.Outcome != session.Created {
		r.t.Fatalf("create: %+v %v", made, err)
	}
	start(made.Session)
	r.send(made.Session.Identity, "NEXT-1")
	sent := r.m.call(0)
	for _, text := range []string{"INPUT-1", "CALL-1", "RESULT-1", "ANSWER-1", "INPUT-2", "CALL-2", "RESULT-2", "NEXT-1"} {
		if !strings.Contains(sent, text) {
			r.t.Errorf("the opened session lacks %s", text)
		}
	}
	if model := requestedModel([]byte(sent)); model == "transferred" {
		r.t.Error("the opened session asks for the model that stands for the unknown one")
	}
	// The new session can be the source of the next one.
	if again := texts(r.read(session.Selection{Store: r.store(surface), ID: made.Session.ID}).Context.Records); !strings.Contains(again, "RESULT-1") {
		r.t.Errorf("completed turns of the new session:\n%s", again)
	}
	if r.t.Failed() {
		r.t.Logf("sent:\n%.6000s", sent)
	}
}

func TestClaudeInteractiveTransfer(t *testing.T) {
	r := claudeRig(t)
	r.opens(session.ClaudeCode, func(made *session.Saved) { r.terminal("claude", "--resume", made.ID) })
}

func TestPiInteractiveTransfer(t *testing.T) {
	r := piRig(t)
	r.write(".pi/agent/extensions/apk-receiver.ts", message.PiReceiver)
	r.opens(session.Pi, func(made *session.Saved) { r.terminal("pi", "--session", made.Path) })
}

func TestOpenCodeTransfer(t *testing.T) {
	r := openCodeRig(t)
	startOpenCode(r)
	// Create asks the service of its own environment.
	t.Setenv("HOME", r.home)
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("XDG_STATE_HOME", "")
	r.opens(session.OpenCode, func(made *session.Saved) { r.terminal("opencode", "--session", made.ID) })
}
