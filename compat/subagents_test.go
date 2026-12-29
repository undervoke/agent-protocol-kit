//go:build compat

package compat

import (
	"encoding/json"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/undervoke/agent-protocol-kit/internal/codex"
	"github.com/undervoke/agent-protocol-kit/session"
	"github.com/undervoke/agent-protocol-kit/tool"
)

// The cases below turn subagents off and on again. A key, option or tool that a
// harness renamed lets the model start agents, which spend the user's tokens,
// after the user turned them off. That they are back afterwards tells that the
// case still looks for the right tool. Delete them with tool.SwitchSubagents.

// subagents switches them as a consumer would, and returns the launch options.
func (r *rig) subagents(surface session.Surface, state tool.State, launch bool) []string {
	r.t.Helper()
	plan, err := tool.SwitchSubagents(surface, state, launch)
	if err != nil || plan.Mechanism == "" {
		r.t.Fatalf("%s: %+v %v", state, plan, err)
	}
	for _, s := range plan.Remove {
		r.remove(r.file(surface, s), s.Value, s.Key...)
	}
	for name, value := range plan.Env {
		r.vars = append(r.vars, name+"="+value)
	}
	return r.apply(surface, tool.Plan{Settings: plan.Settings, Args: plan.Args, Guard: plan.Guard}, nil)
}

// remove takes values out of a list in a JSON file.
func (r *rig) remove(name string, values any, key ...string) {
	config := map[string]any{}
	readJSON(filepath.Join(r.home, name), &config)
	encoded, _ := json.Marshal(values)
	var gone []any
	json.Unmarshal(encoded, &gone)
	at := config
	for _, k := range key[:len(key)-1] {
		at, _ = at[k].(map[string]any)
	}
	last := key[len(key)-1]
	if list, ok := at[last].([]any); ok {
		at[last] = slices.DeleteFunc(list, func(v any) bool {
			return slices.ContainsFunc(gone, func(g any) bool { return reflect.DeepEqual(v, g) })
		})
	}
	r.writeJSON(name, config)
}

// offers checks whether the next turn offers the model the tools.
func (r *rig) offers(want bool, turn func(), tools ...string) {
	r.t.Helper()
	n := r.m.count()
	turn()
	for _, name := range tools {
		if got := r.m.has(n, `"name":"`+name+`"`); got != want {
			r.t.Errorf("request %d offers %s: %v", n, name, got)
		}
	}
}

func TestClaudeSubagents(t *testing.T) {
	r := claudeRig(t)
	var args []string
	turn := func() { r.prompt(claudeStream(r, args...)) }
	r.subagents(session.ClaudeStreamJSON, tool.Disabled, false)
	r.offers(false, turn, "Agent", "Workflow")
	r.subagents(session.ClaudeStreamJSON, tool.Enabled, false)
	r.offers(true, turn, "Agent", "Workflow")
	args = r.subagents(session.ClaudeStreamJSON, tool.Disabled, true)
	r.offers(false, turn, "Agent", "Workflow")
}

func TestOpenCodeSubagents(t *testing.T) {
	r := openCodeRig(t)
	turn := func() { r.once("opencode", "run", "--standalone", "OPEN-0") }
	r.subagents(session.OpenCode, tool.Disabled, false)
	r.offers(false, turn, "subagent")
	r.subagents(session.OpenCode, tool.Enabled, false)
	r.offers(true, turn, "subagent")
}

func TestCodexSubagents(t *testing.T) {
	r := codexRig(t)
	turn := func() { r.once(codex.Executable, "exec", "--skip-git-repo-check", "OPEN-0") }
	r.toml(".codex/config.toml", true, "features", "multi_agent_v2")
	r.subagents(session.CodexDesktop, tool.Disabled, false)
	r.offers(false, turn, "spawn_agent")
	r.subagents(session.CodexDesktop, tool.Enabled, false)
	r.offers(true, turn, "spawn_agent")
}

func TestGrokSubagents(t *testing.T) {
	r := grokRig(t)
	var args []string
	turn := func() { r.prompt(grokACP(r, args...)) }
	r.subagents(session.GrokACP, tool.Disabled, false)
	r.offers(false, turn, "Task")
	r.subagents(session.GrokACP, tool.Enabled, false)
	r.offers(true, turn, "Task")
	args = r.subagents(session.GrokACP, tool.Disabled, true)
	r.offers(false, turn, "Task")
	args = nil
	r.subagents(session.GrokACP, tool.Disabled, false)
	r.subagents(session.GrokACP, tool.Enabled, true)
	r.offers(true, turn, "Task")
}

func TestHermesSubagents(t *testing.T) {
	r := hermesRig(t)
	r.startGateway()
	turn := func() { r.once("hermes", "-z", "OPEN-0") }
	r.subagents(session.Hermes, tool.Disabled, false)
	r.offers(false, turn, "delegate_task")
	r.subagents(session.Hermes, tool.Enabled, false)
	r.offers(true, turn, "delegate_task")
}

// Antigravity keeps the tools visible, so this makes the calls.
func TestAntigravitySubagents(t *testing.T) {
	r := agyRig(t)
	r.subagents(session.AntigravityACP, tool.Disabled, false)
	r.m.script = []reply{
		{Tool: "invoke_subagent", Args: map[string]any{"TypeName": "self", "Role": "x", "Prompt": "CHILD"}},
		{Tool: "run_workflow", Args: map[string]any{"Script": "print(1)"}},
		{Tool: "swarm", Args: map[string]any{"action": "add", "name": "x", "brief": "CHILD"}},
	}
	r.prompt(agyACP(r))
	if n := strings.Count(r.m.call(3), "Subagents are turned off."); n != 3 {
		t.Errorf("refused %d of 3 calls", n)
	}
}

// The SDK rejects a stale name at creation, before a run starts.
func TestCursorOfflineSubagents(t *testing.T) {
	r := cursorOffline(t)
	plan, err := tool.SwitchSubagents(session.CursorSDK, tool.Disabled, true)
	if err != nil {
		t.Fatal(err)
	}
	option := plan.Settings[0]
	if got := r.cursor("tools", map[string]any{option.Key[0]: option.Value}); got.Agent == "" {
		t.Fatalf("the SDK could not start the agent without subagents: %s", got.Error)
	}
}
