//go:build compat

package compat

import (
	"context"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/undervoke/agent-protocol-kit/message"
	"github.com/undervoke/agent-protocol-kit/session"
)

// renames covers an update of a harness that moves, renames or reinterprets the
// request for a new title. Callers then cannot rename its sessions any more, get
// a turn that the user pays for, or are told of a title that the harness does not
// list. Delete each caller with session_rename of its harness.
func (r *rig) renames(surface session.Surface, id session.Identity, title string, live session.LiveTitle) {
	r.t.Helper()
	asked := r.m.count()
	ctx, cancel := context.WithTimeout(r.t.Context(), 30*time.Second)
	defer cancel()
	got, err := r.host().Rename(ctx, id, title)
	if err != nil || got != (session.Renamed{Surface: surface, Outcome: session.RenameDone, Title: title, Live: live}) {
		r.t.Fatalf("renamed: %+v %v", got, err)
	}
	r.titled(surface, id, title)
	if r.m.count() != asked {
		r.t.Fatal("the model was asked for something")
	}
}

func (r *rig) titled(surface session.Surface, id session.Identity, title string) {
	r.t.Helper()
	saved, err := r.store(surface).List(r.t.Context(), 0)
	if !slices.ContainsFunc(saved, func(s session.Saved) bool { return s.ID == id.ID && s.Title == title }) {
		r.t.Fatalf("saved sessions: %+v %v", saved, err)
	}
}

// shows waits until the terminal has the title, in its window or as its name.
func (r *rig) shows(title string) {
	r.t.Helper()
	r.wait("the terminal to show "+title, func() bool {
		return strings.Contains(r.tmux("display-message", "-p", "#{pane_title}")+r.tmux("capture-pane", "-p"), title)
	})
}

// quits ends the terminal, which leaves its session saved.
func (r *rig) quits() {
	r.t.Helper()
	r.tmux("kill-server")
	r.wait("the harness to exit", func() bool { return syscall.Kill(r.pane, 0) != nil })
}

func TestClaudeRename(t *testing.T) {
	r := claudeRig(t)
	for name, content := range message.ClaudeCompactor() {
		r.write("plugin/"+name, content)
	}
	r.m.script = []reply{{Text: "A0"}, claudeTool("touch running; until [ -e go ]; do sleep 0.1; done"), {Text: "A1"}}
	id := session.Identity{Harness: "claude-code", ID: "6f1f1a52-0000-4000-8000-000000000023"}
	r.terminal("claude", "--session-id", id.ID, "--plugin-dir", filepath.Join(r.home, "plugin"))
	r.send(id, "OPEN-0")
	r.m.call(0)
	r.reaches(session.ClaudeCode, session.Idle)
	r.renames(session.ClaudeCode, id, "Idle title", session.LiveShown)
	r.shows("Idle title")

	r.send(id, "OPEN-1")
	r.wait("the running tool", func() bool { return r.exists("work/running") })
	time.AfterFunc(2*time.Second, func() { r.write("work/go", "") })
	got, err := r.host().Rename(t.Context(), id, "Busy title")
	if err != nil || got.Outcome != session.RenameDone || r.m.count() != 3 {
		t.Fatalf("renamed during a turn: %+v %v, after %d requests", got, err, r.m.count())
	}
	r.shows("Busy title")

	r.quits()
	r.wait("the session to be closed", func() bool { return len(r.open(session.ClaudeCode)) == 0 })
	r.renames(session.ClaudeCode, id, "-saved title", session.LiveShown)
}

func TestPiRename(t *testing.T) {
	r := piRig(t)
	r.write(".pi/agent/extensions/apk-receiver.ts", message.PiReceiver)
	id := session.Identity{Harness: "pi", ID: "6f1f1a52-0000-4000-8000-000000000024"}
	r.terminal("pi", "--session-id", id.ID)
	r.send(id, "OPEN-0")
	r.m.call(0)
	r.wait("the answer to be saved", func() bool {
		saved, _ := r.store(session.Pi).List(t.Context(), 0)
		return len(saved) == 1
	})
	r.renames(session.Pi, id, "Open title", session.LiveShown)
	r.shows("Open title")
	r.quits()
	r.renames(session.Pi, id, "Saved title", session.LiveUnknown)
}

func TestOpenCodeRename(t *testing.T) {
	r := openCodeRig(t)
	id := r.promptOpenCode()
	r.m.call(0)
	r.renames(session.OpenCode, id, "Saved title", session.LiveShown)
	r.terminal("opencode", "--session", id.ID)
	r.shows("Saved title")
	r.renames(session.OpenCode, id, "Open title", session.LiveShown)
	r.shows("Open title")
}

func TestGrokRename(t *testing.T) {
	r := grokRig(t)
	r.m.script = []reply{r.identifyWith(grokTool)}
	r.terminal("grok", "--always-approve", "--trust", "OPEN-0")
	r.m.call(1)
	id := r.recipient()
	r.renames(session.GrokCLI, id, "Open title", session.LiveShown)
	r.shows("Open title")
	r.quits()
	r.renames(session.GrokCLI, id, "Saved title", session.LiveShown)
}

func TestHermesRename(t *testing.T) {
	r := hermesRig(t)
	id := startHermes(r)
	r.send(id, "OPEN-0")
	r.m.call(0)
	r.reaches(session.Hermes, session.Idle)
	r.renames(session.Hermes, id, "Open title", session.LiveShown)
	time.Sleep(2 * time.Second) // Hermes reads the title at most every 1.5 seconds
	r.tmux("send-keys", "x")    // and only when it draws its status bar
	r.shows("Open title")
	r.stopAll()
	r.running = nil
	r.quits()
	r.renames(session.Hermes, id, "-saved title", session.LiveShown)
}

func TestAntigravityRename(t *testing.T) {
	if runtime.GOOS == "linux" {
		t.Skip("session_rename in support.tsv says why")
	}
	r := agyRig(t)
	id := agyTerminal(r)
	r.reaches(session.AntigravityCLI, session.Idle)
	r.renames(session.AntigravityCLI, id, "Open title", session.LiveUnknown)
	r.types("OPEN-1")
	r.m.call(1)
	r.reaches(session.AntigravityCLI, session.Idle)
	r.quits()
	r.titled(session.AntigravityCLI, id, "Open title")
}

func TestCodexRename(t *testing.T) {
	r := codexRig(t)
	r.m.script = []reply{r.identifyWith(codexTool)}
	r.codexExec()
	r.renames(session.CodexDesktop, r.recipient(), "Saved title", session.LiveUnknown)
}
