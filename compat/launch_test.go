//go:build compat

package compat

import (
	"strings"
	"testing"
	"time"

	models "github.com/undervoke/agent-protocol-kit/model"
	"github.com/undervoke/agent-protocol-kit/session"
)

// starts checks what the first request of a session asks for that starts as
// model.Prepare tells. A harness that renames an option, or takes it and drops
// it, runs on its default model instead, and only the terminal may tell. The
// default of each rig is another model. Delete each caller when its surface
// leaves model_launch.
func (r *rig) starts(surface session.Surface, l models.Launch, model, effort string, start func(args []string)) models.Prepared {
	r.t.Helper()
	p := r.prepare(surface, l)
	if p.Outcome != models.Ready {
		r.t.Fatalf("%+v", p)
	}
	start(p.Args)
	if got := r.m.asks(0); got != model || !r.m.has(0, effort) {
		r.t.Errorf("%v asked for %s, and with %s: %v", p.Args, got, effort, r.m.has(0, effort))
	}
	return p
}

func (r *rig) prepare(surface session.Surface, l models.Launch) models.Prepared {
	r.t.Helper()
	l.Dir, l.Env = r.work, r.vars
	p, err := models.Prepare(r.t.Context(), surface, l)
	if err != nil {
		r.t.Fatal(err)
	}
	return p
}

// types enters the first prompt into a terminal. One that is still starting can
// show the text and then draw an empty input over it.
func (r *rig) types(text string) {
	r.t.Helper()
	r.wait("the prompt to be sent", func() bool {
		if !strings.Contains(r.tmux("capture-pane", "-p"), text) {
			r.tmux("send-keys", "-l", text)
			time.Sleep(300 * time.Millisecond)
			return false
		}
		r.tmux("send-keys", "Enter")
		time.Sleep(time.Second)
		return r.m.count() > 0
	})
}

func TestClaudeInteractiveLaunch(t *testing.T) {
	r := claudeRig(t)
	l := models.Launch{Model: models.Model{ID: "claude-opus-4-6", Efforts: []string{"low", "high"}}, Effort: "low"}
	r.starts(session.ClaudeCode, l, "claude-opus-4-6", `"effort":"low"`, func(args []string) { r.terminal("claude", append(args, "OPEN-0")...) })
}

func TestClaudeStreamLaunch(t *testing.T) {
	r := claudeRig(t)
	l := models.Launch{Model: models.Model{ID: "claude-opus-4-6"}, Effort: "low"}
	r.starts(session.ClaudeStreamJSON, l, "claude-opus-4-6", `"effort":"low"`, func(args []string) { r.prompt(claudeStream(r, args...)) })
}

func piLaunchRig(t *testing.T) (*rig, models.Launch) {
	r := piRig(t)
	r.merge(".pi/agent/models.json", []any{map[string]any{"id": "fake"}, map[string]any{"id": "org/other", "reasoning": true}}, "providers", "fake", "models")
	return r, models.Launch{Model: models.Model{ID: "fake/org/other"}, Effort: "low"}
}

func TestPiInteractiveLaunch(t *testing.T) {
	r, l := piLaunchRig(t)
	r.starts(session.Pi, l, "org/other", `"reasoning_effort":"low"`, func(args []string) { r.terminal("pi", append(args, "OPEN-0")...) })
}

func TestPiRPCLaunch(t *testing.T) {
	r, l := piLaunchRig(t)
	r.starts(session.PiRPC, l, "org/other", `"reasoning_effort":"low"`, func(args []string) { r.prompt(piRPC(r, args...)) })
}

func TestAntigravityInteractiveLaunch(t *testing.T) {
	r := agyRig(t)
	list, err := models.List(t.Context(), session.AntigravityCLI, models.Query{Dir: r.work, Env: r.vars})
	if err != nil || len(list) < 2 { // the first one is the default
		t.Fatalf("%+v %v", list, err)
	}
	r.starts(session.AntigravityCLI, models.Launch{Model: list[1], Effort: "low"}, list[1].ID, `"thinkingLevel":"LOW"`, func(args []string) {
		r.terminal("agy", append(args, "--no-server", "--dangerously-skip-permissions", "-i", "OPEN-0")...)
	})
}

func TestGrokInteractiveLaunch(t *testing.T) {
	r := grokRig(t)
	for key, value := range map[string]any{"base_url": r.m.URL + "/v1", "api_key": "local", "api_backend": "chat_completions", "context_window": 128000, "supports_reasoning_effort": true} {
		r.toml(".grok/config.toml", value, "model", "other", key)
	}
	l := models.Launch{Model: models.Model{ID: "other"}, Effort: "low"}
	r.starts(session.GrokCLI, l, "other", `"reasoning_effort":"low"`, func(args []string) {
		r.terminal("grok", append(args, "--always-approve", "--trust", "OPEN-0")...)
	})
}

func TestOpenCodeLaunch(t *testing.T) {
	r := openCodeRig(t)
	r.write(".config/opencode/plugins/apk-presence/tui.ts", session.OpenCodePresence)
	r.merge(".config/opencode/opencode.json", map[string]any{"limit": map[string]any{"context": 100000, "output": 8000},
		"capabilities": map[string]any{"tools": true, "input": []string{"text"}, "output": []string{"text"}}}, "providers", "fake", "models", "org/other")
	r.stream(func([]byte) {}, "opencode", "serve", "--service", "--port", "0")
	r.wait("the service", func() bool { return r.openCodeService().URL != "" })
	l := models.Launch{Model: models.Model{ID: "fake/org/other"}, Effort: "low"}
	p := r.starts(session.OpenCode, l, "org/other", `"reasoning_effort":"low"`, func(args []string) {
		r.terminal("opencode", args...)
		r.types("OPEN-0")
	})
	r.lists(session.OpenCode, session.Identity{Harness: "opencode", ID: p.SessionID})
}

func TestHermesLaunch(t *testing.T) {
	r := hermesRig(t)
	second := newModel(t)
	r.merge(".hermes/config.yaml", map[string]any{"base_url": second.URL + "/v1", "api_key": "fake", "models": map[string]any{"org/other": map[string]any{}}}, "providers", "second")
	r.stream(func([]byte) {}, "hermes", "gateway", "run")
	l := models.Launch{Dir: r.work, Env: r.vars, Model: models.Model{ID: "org/other"}, Provider: "second", Effort: "none-such", Title: "Launch"}
	// Only a gateway that is ready gets to refuse the effort.
	r.wait("the gateway", func() bool { _, err := models.Prepare(t.Context(), session.Hermes, l); return err == nil })
	l.Effort = "low"
	first := r.m
	r.m = second
	p := r.starts(session.Hermes, l, "org/other", `"reasoning_effort":"low"`, func(args []string) {
		r.terminal("hermes", append([]string{"chat", "--tui"}, args...)...)
		r.types("OPEN-0")
	})
	if open := r.open(session.Hermes); first.count() > 0 || len(open) != 1 || open[0].ID != p.SessionID {
		t.Errorf("the default provider got %d requests; open: %+v, not %s", first.count(), open, p.SessionID)
	}
	// The gateway would return this session again, with its effort, so a change of
	// how it lists a title would lose the new one. Delete with Launch.Title.
	l.Effort = "high"
	if again := r.prepare(session.Hermes, l); again.Outcome != models.Refused {
		t.Errorf("a title that is taken: %+v", again)
	}
}
