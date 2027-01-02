//go:build compat

package compat

import (
	"slices"
	"testing"

	models "github.com/undervoke/agent-protocol-kit/model"
	"github.com/undervoke/agent-protocol-kit/session"
	"github.com/undervoke/agent-protocol-kit/tool"
)

// The cases below check that a harness starts to compact where model.CompactAt
// says, and that session.Read finds what it then keeps. Delete them with
// model.CompactAt, unless session still reads compactions.

// compacts fills the context in one turn up to a little below where the target
// should start, and then a little above it. run starts the turn with the options
// of the plan. Replies that are in the script already come before.
func (r *rig) compacts(surface session.Surface, target models.Target, starts int, call func(string) reply, run func(args []string)) {
	r.t.Helper()
	c, err := models.CompactAt(surface, target)
	args := r.apply(surface, tool.Plan{Settings: slices.Concat(c.Settings, c.Shared), Args: c.Args}, err)
	for name, value := range c.Env {
		r.vars = append(r.vars, name+"="+value)
	}
	below, above := call("echo hi"), call("echo hi")
	below.Used, above.Used = starts-500, starts+500
	r.m.script = append(r.m.script, below, above, reply{Text: "end"})
	last := len(r.m.script) - 1
	run(args)
	if c.Starts != starts || r.m.has(last-1, summarized) || !r.m.has(last, summarized) {
		r.t.Errorf("starts at %d; compacted below %d: %v, above it: %v", c.Starts, starts, r.m.has(last-1, summarized), r.m.has(last, summarized))
	}
	if supports, _ := surface.Capabilities(""); supports.Supports("conversation_history", "records") {
		r.keeps(surface, last)
	}
}

func TestClaudeCompaction(t *testing.T) {
	r := claudeRig(t)
	// 77% of 180000, below the 167000 where Claude Code starts without a percent.
	r.compacts(session.ClaudeStreamJSON, models.Target{Window: 200000, Buffer: 30, Scope: models.Scope{Launch: true}}, 138600, claudeTool, func(args []string) {
		r.prompt(claudeStream(r, args...))
	})
}

func TestCodexCompaction(t *testing.T) {
	r := codexRig(t)
	r.compacts(session.CodexDesktop, models.Target{Window: 80000, Buffer: 25}, 60000, codexTool, func([]string) { r.codexServer(map[string]any{}) })
}

// The targets below have another window than the rig gives the model, so that a
// harness which no longer takes it starts elsewhere.

func TestOpenCodeCompaction(t *testing.T) {
	r := openCodeRig(t)
	r.compacts(session.OpenCode, models.Target{Window: 90000, Buffer: 30, Scope: models.Scope{Model: "fake/fake"}}, 63000, openCodeTool, func([]string) {
		r.promptOpenCode()
	})
}

func TestPiCompaction(t *testing.T) {
	r := piRig(t)
	// Pi otherwise finds nothing to summarize in a turn as short as this.
	r.merge(".pi/agent/settings.json", 0, "compaction", "keepRecentTokens")
	r.compacts(session.PiRPC, models.Target{Window: 100000, Buffer: 40, Scope: models.Scope{Model: "fake/fake"}}, 60000, piTool, func([]string) {
		r.prompt(piRPC(r))
	})
}

func TestAntigravityCompaction(t *testing.T) {
	r := agyRig(t)
	r.compacts(session.AntigravityACP, models.Target{Window: 80000, Buffer: 25, Scope: models.Scope{Launch: true}}, 60000, agyTool, func([]string) {
		r.prompt(agyACP(r))
	})
}

func TestGrokCompaction(t *testing.T) {
	r := grokRig(t)
	r.compacts(session.GrokACP, models.Target{Window: 160000, Buffer: 50, Scope: models.Scope{Model: "fake"}}, 80000, grokTool, func([]string) {
		r.prompt(grokACP(r))
	})
}

func TestHermesCompaction(t *testing.T) {
	r := hermesRig(t)
	r.merge(".hermes/config.yaml", nil, "model", "context_length") // counts more
	// Hermes Agent otherwise finds nothing to summarize between both ends of the
	// conversation, which it keeps.
	r.m.script = slices.Repeat([]reply{hermesTool("echo hi")}, 30)
	r.compacts(session.Hermes, models.Target{Window: 200000, Buffer: 20, Scope: models.Scope{Model: "fake", Provider: "custom"}}, 160000, hermesTool, func([]string) {
		r.send(startHermes(r), "OPEN-0")
	})
}
