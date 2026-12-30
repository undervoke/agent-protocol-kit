//go:build compat

package compat

import (
	"slices"
	"strings"
	"testing"

	models "github.com/undervoke/agent-protocol-kit/model"
	"github.com/undervoke/agent-protocol-kit/session"
	"github.com/undervoke/agent-protocol-kit/tool"
)

// The cases below check what the first request of a subagent asks for after the
// plan is applied. A harness that renames a key, a built-in agent or a variable
// starts the subagent with the model or the effort of the session instead,
// which the user pays for, and tells nobody. Delete them with
// model.SubagentDefault.

// subagentModel applies a plan as a consumer would.
func (r *rig) subagentModel(surface session.Surface, m models.SubagentModel) {
	r.t.Helper()
	plan, err := models.SubagentDefault(surface, m)
	if err == nil && plan.Mechanism == "" {
		r.t.Fatalf("%+v", plan)
	}
	r.apply(surface, tool.Plan{Settings: plan.Settings}, err)
}

// child waits for the first request of the subagent that got the prompt CHILD,
// and checks it. Those of the session also have its own prompt.
func (r *rig) child(m *model, model, effort string) {
	r.t.Helper()
	n := -1
	r.wait("the request of the subagent", func() bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		n = slices.IndexFunc(m.calls, func(body string) bool { return strings.Contains(body, "CHILD") && !strings.Contains(body, "OPEN-0") })
		return n >= 0
	})
	if got := m.asks(n); got != model || !m.has(n, effort) {
		r.t.Errorf("the subagent asked for %s, and with %s: %v", got, effort, m.has(n, effort))
	}
}

// Workflow has a variable of its own for its agents, which APK leaves alone.
func TestClaudeSubagentModel(t *testing.T) {
	t.Run("Agent", func(t *testing.T) {
		claudeSubagentModel(t, reply{Tool: "Agent", Args: map[string]any{"description": "x", "prompt": "CHILD"}})
	})
	t.Run("Workflow", func(t *testing.T) {
		claudeSubagentModel(t, reply{Tool: "Workflow", Args: map[string]any{"script": "export const meta = {name: 'x', description: 'x'}\nreturn await agent('CHILD')"}})
	})
}

func claudeSubagentModel(t *testing.T, call reply) {
	r := claudeRig(t)
	r.subagentModel(session.ClaudeStreamJSON, models.SubagentModel{Model: models.Model{ID: "claude-opus-4-6"}, Effort: "low"})
	r.m.script = []reply{call}
	r.prompt(claudeStream(r, "--effort", "high", "--dangerously-skip-permissions"))
	r.child(r.m, "claude-opus-4-6", `"effort":"low"`)
}

func TestOpenCodeSubagentModel(t *testing.T) {
	t.Run("general", func(t *testing.T) { openCodeSubagentModel(t, "general") })
	t.Run("explore", func(t *testing.T) { openCodeSubagentModel(t, "explore") })
}

func openCodeSubagentModel(t *testing.T, agent string) {
	r := openCodeRig(t)
	r.otherOpenCode()
	r.subagentModel(session.OpenCode, models.SubagentModel{Model: models.Model{ID: "fake/org/other"}, Effort: "low"})
	r.m.script = []reply{{Tool: "subagent", Args: map[string]any{"agent": agent, "description": "x", "prompt": "CHILD"}}}
	r.once("opencode", "run", "--standalone", "OPEN-0")
	r.child(r.m, "org/other", `"reasoning_effort":"low"`)
}

func TestCodexSubagentModel(t *testing.T) {
	r := codexRig(t)
	m := r.listed(session.CodexDesktop, "", ".codex/config.toml")
	i := slices.IndexFunc(m.Efforts, func(effort string) bool { return effort != m.DefaultEffort })
	r.subagentModel(session.CodexDesktop, models.SubagentModel{Model: m, Effort: m.Efforts[i]})
	r.m.script = []reply{{Tool: "spawn_agent", Namespace: "multi_agent_v1", Args: map[string]any{"message": "CHILD"}}}
	r.codexServer(map[string]any{})
	r.child(r.m, m.ID, `"effort":"`+m.Efforts[i]+`"`)
}

// Grok Build has no effort for subagents.
func TestGrokSubagentModel(t *testing.T) {
	t.Run("generalPurpose", func(t *testing.T) { grokSubagentModel(t, "generalPurpose") })
	t.Run("explore", func(t *testing.T) { grokSubagentModel(t, "explore") })
}

func grokSubagentModel(t *testing.T, agent string) {
	r := grokRig(t)
	r.grokModel("other")
	r.subagentModel(session.GrokACP, models.SubagentModel{Model: models.Model{ID: "other"}})
	r.m.script = []reply{{Tool: "Task", Args: map[string]any{"subagent_type": agent, "description": "x", "prompt": "CHILD"}}}
	r.prompt(grokACP(r))
	r.child(r.m, "other", "")
}

func TestHermesSubagentModel(t *testing.T) {
	r := hermesRig(t)
	second := r.secondHermes()
	r.subagentModel(session.Hermes, models.SubagentModel{Model: models.Model{ID: "org/other", Provider: "second"}, Effort: "low"})
	r.startGateway()
	r.m.script = []reply{{Tool: "delegate_task", Args: map[string]any{"tasks": []any{map[string]any{"goal": "CHILD"}}}}}
	r.once("hermes", "-z", "OPEN-0")
	r.child(second, "org/other", `"reasoning_effort":"low"`)
}
