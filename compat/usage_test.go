//go:build compat

package compat

import (
	"path/filepath"
	"testing"

	"github.com/undervoke/agent-protocol-kit/message"
	models "github.com/undervoke/agent-protocol-kit/model"
	"github.com/undervoke/agent-protocol-kit/session"
)

// The cases below cover an update of a harness that moves or renames what
// session.Host.ContextUsage reads. A meter then shows a session that is about to
// compact as empty, or keeps the count from before a compaction. Delete each
// with context_usage of its harness.

func (r *rig) usage(id session.Identity) session.ContextUsage {
	r.t.Helper()
	got, err := r.host().ContextUsage(r.t.Context(), id)
	if err != nil {
		r.t.Fatal(err)
	}
	return got
}

// fills waits until the session tells the usage that its last answer reported,
// and returns it.
func (r *rig) fills(id session.Identity, used int) (got session.ContextUsage) {
	r.t.Helper()
	r.wait("the usage of the last answer", func() bool {
		var err error
		got, err = r.host().ContextUsage(r.t.Context(), id)
		return err == nil && got.Used != nil && *got.Used/10 == used/10 // with the answer itself or without
	})
	return got
}

// compactsAt checks what comes with the usage.
func (r *rig) compactsAt(got session.ContextUsage, model string, window, start int, source session.UsageSource) {
	r.t.Helper()
	if got.Model != model || got.Window == nil || *got.Window != window || got.CompactsAt == nil || *got.CompactsAt != start ||
		got.CompactsAtSource != source || got.AutoCompact != session.AutoCompactOn {
		r.t.Fatalf("usage: %+v, window %v, compacts at %v", got, got.Window, got.CompactsAt)
	}
}

// forgets waits until the count from before a compaction is gone.
func (r *rig) forgets(id session.Identity) {
	r.t.Helper()
	r.wait("the usage to be unknown after the compaction", func() bool { return r.usage(id).Used == nil })
}

// It also covers an update that no longer shows the plugin the percent of a
// launch plan, or the start that the percent counts from. The reading then tells
// a later start than the plan, and a meter shows room that is not there.
func TestClaudeContextUsage(t *testing.T) {
	r := claudeRig(t)
	plan, err := models.CompactAt(session.ClaudeCode, models.Target{Window: 400000, Buffer: 10, Scope: models.Scope{Launch: true}})
	if err != nil {
		t.Fatal(err)
	}
	for name, value := range plan.Env {
		r.vars = append(r.vars, name+"="+value)
	}
	for name, content := range message.ClaudeCompactor() {
		r.write("plugin/"+name, content)
	}
	r.m.script = []reply{{Text: "A0", Used: 30000}}
	id := session.Identity{Harness: "claude-code", ID: "6f1f1a52-0000-4000-8000-000000000021"}
	r.terminal("claude", append(plan.Args, "--session-id", id.ID, "--plugin-dir", filepath.Join(r.home, "plugin"))...)
	r.send(id, "OPEN-0")
	got := r.fills(id, 30000)
	r.compactsAt(got, r.m.asks(0), 1000000, plan.Starts, session.SourceDerived)
	if got.CompactWindow == nil || *got.CompactWindow != 400000 {
		t.Fatalf("compact window: %v", got.CompactWindow)
	}
	r.compactIdle(id)
	r.forgets(id)
}

func TestPiContextUsage(t *testing.T) {
	r := piRig(t)
	r.merge(".pi/agent/models.json", []any{map[string]any{"id": "sized", "contextWindow": 128000}}, "providers", "fake", "models")
	r.merge(".pi/agent/settings.json", "sized", "defaultModel")
	r.merge(".pi/agent/settings.json", 28000, "compaction", "reserveTokens")
	r.merge(".pi/agent/settings.json", 0, "compaction", "keepRecentTokens")
	r.write(".pi/agent/extensions/apk-receiver.ts", message.PiReceiver)
	r.m.script = []reply{{Text: "A0", Used: 30000}}
	id := session.Identity{Harness: "pi", ID: "6f1f1a52-0000-4000-8000-000000000022"}
	r.terminal("pi", "--session-id", id.ID)
	r.send(id, "OPEN-0")
	r.compactsAt(r.fills(id, 30000), "fake/sized", 128000, 100000, session.SourceReported)
	r.compactIdle(id)
	r.forgets(id)
}

func TestOpenCodeContextUsage(t *testing.T) {
	r := openCodeRig(t)
	r.merge(".config/opencode/opencode.json", 20000, "compaction", "buffer")
	r.merge(".config/opencode/opencode.json", 0, "compaction", "keep", "tokens")
	r.m.script = []reply{{Text: "A0", Used: 30000}}
	id := r.promptOpenCode()
	r.compactsAt(r.fills(id, 30000), "fake/fake", 80000, 60000, session.SourceReported)
	r.compactIdle(id)
	r.forgets(id)
}

func TestHermesContextUsage(t *testing.T) {
	r := hermesRig(t)
	r.merge(".hermes/config.yaml", 0.8, "compression", "threshold")
	r.m.script = []reply{{Text: "A0", Used: 30000}}
	id := startHermes(r)
	r.send(id, "OPEN-0")
	r.compactsAt(r.fills(id, 30000), "fake", 128000, 102400, session.SourceDerived)
}

func TestAntigravityContextUsage(t *testing.T) {
	r := agyRig(t)
	r.vars = append(r.vars, "AGY_CLI_AUTO_COMPACT_OVERRIDE=60000")
	id := agyTerminal(r)
	var got session.ContextUsage
	// agy counts by itself, whatever the model reports.
	r.wait("the usage of the first answer", func() bool {
		got, _ = r.host().ContextUsage(t.Context(), id)
		return got.Used != nil
	})
	if *got.Used < 5000 || *got.Used > 50000 || got.CompactsAt == nil || *got.CompactsAt != 60000 {
		t.Fatalf("used %d, compacts at %v", *got.Used, got.CompactsAt)
	}
	r.types("/compact")
	r.forgets(id)
	r.types("OPEN-1")
	r.wait("the usage after the compaction", func() bool { return r.usage(id).Used != nil })
}

func TestGrokContextUsage(t *testing.T) {
	r := grokRig(t)
	r.toml(".grok/config.toml", 50, "model", "fake", "auto_compact_threshold_percent")
	r.m.script = []reply{r.identifyWith(grokTool), {Text: "A1", Used: 30000}}
	r.terminal("grok", "--always-approve", "--trust", "OPEN-0")
	r.m.call(1)
	r.compactsAt(r.fills(r.recipient(), 30000), "fake", 128000, 64000, session.SourceDerived)
}
