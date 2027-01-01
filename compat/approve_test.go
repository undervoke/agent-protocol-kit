//go:build compat

package compat

import (
	"testing"

	"github.com/undervoke/agent-protocol-kit/session"
	"github.com/undervoke/agent-protocol-kit/tool"
)

// The cases below make a call that the harness asks about without the plan,
// unless it asks about none, and one that a rule denies. An option or value that a harness renamed or moved
// leaves a worker waiting for an answer that never comes, and a mode that
// outgrew the rules runs what the user denied. Delete them with tool.AutoApprove.

// approve applies the plan beside a rule that denies touch, and returns the
// launch options.
func (r *rig) approve(surface session.Surface, launch bool, call func(string) reply, held reply) []string {
	r.t.Helper()
	plan, err := tool.AutoApprove(surface, launch)
	if err != nil || plan.Mechanism == "" {
		r.t.Fatalf("%+v %v", plan, err)
	}
	args := r.apply(surface, tool.Plan{Settings: plan.Settings, Args: plan.Args}, nil)
	deny, err := tool.Permit(surface, []tool.Rule{{Target: tool.Target{Builtin: "shell", Command: "touch *"}, Effect: tool.Deny, Reason: "DENIED"}}, nil)
	r.m.script = []reply{held, call("touch denied")}
	return append(args, r.apply(surface, deny, err)...)
}

// unasked checks that the turn went on without a request and kept the denial.
func (r *rig) unasked(ran func() bool) {
	r.t.Helper()
	r.m.call(2)
	if n := r.asked.Load(); n != 0 || !ran() || r.exists("work/denied") {
		r.t.Errorf("%d requests, ran %v, ran what is denied %v", n, ran(), r.exists("work/denied"))
	}
}

func (r *rig) wrote() bool { return r.exists("work/wrote") }

// eachWay runs a case for what stays and for one launch.
func eachWay(t *testing.T, run func(t *testing.T, launch bool)) {
	t.Run("setting", func(t *testing.T) { run(t, false) })
	t.Run("launch", func(t *testing.T) { run(t, true) })
}

func TestClaudeApproval(t *testing.T) {
	eachWay(t, func(t *testing.T, launch bool) {
		r := claudeRig(t)
		r.writeJSON(".claude/settings.json", map[string]any{})
		args := r.approve(session.ClaudeStreamJSON, launch, claudeTool, claudeTool("echo x > wrote"))
		r.prompt(claudeStream(r, append([]string{"--permission-prompt-tool", "stdio"}, args...)...))
		r.unasked(r.wrote)
	})
}

func TestPiRPCApproval(t *testing.T) {
	r := piRig(t)
	args := r.approve(session.PiRPC, true, piTool, piTool("echo x > wrote"))
	r.prompt(piRPC(r, args...))
	r.unasked(r.wrote)
}

func TestOpenCodeApproval(t *testing.T) {
	r := openCodeRig(t)
	r.approve(session.OpenCode, false, openCodeTool, openCodeTool("echo x > wrote"))
	r.once("opencode", "run", "--standalone", "OPEN-0")
	r.unasked(r.wrote)
}

// Without rules, OpenCode asks about nothing but a .env file.
func TestOpenCodeLaunchApproval(t *testing.T) {
	r := openCodeRig(t)
	r.write("work/.env", "FROM-ENV")
	args := r.approve(session.OpenCode, true, openCodeTool, reply{Tool: "read", Args: map[string]any{"path": r.work + "/.env"}})
	r.once("opencode", append([]string{"run", "--standalone", "OPEN-0"}, args...)...)
	r.unasked(func() bool { return r.m.has(1, "FROM-ENV") })
}

// The bundled CLI asks about an MCP tool where the sandbox stops nothing.
func TestCodexApproval(t *testing.T) {
	r := codexRig(t)
	r.toml(".codex/config.toml", "on-request", "approval_policy")
	r.approve(session.CodexDesktop, false, codexTool, reply{Tool: "beta_tool", Namespace: "mcp__my_marks"})
	r.registerTOML(".codex/config.toml")
	r.codexServer(map[string]any{})
	r.unasked(func() bool { return r.exists("ran-beta-tool") })
}

func TestGrokACPApproval(t *testing.T) {
	eachWay(t, func(t *testing.T, launch bool) {
		r := grokRig(t)
		args := r.approve(session.GrokACP, launch, grokTool, grokTool("echo x > wrote"))
		r.prompt(grokACP(r, args...))
		r.unasked(r.wrote)
	})
}

func TestAntigravityACPApproval(t *testing.T) {
	eachWay(t, func(t *testing.T, launch bool) {
		r := agyRig(t)
		r.merge(".gemini/antigravity-cli/settings.json", "request-review", "toolPermission")
		args := r.approve(session.AntigravityACP, launch, agyTool, agyTool("echo x > wrote"))
		r.prompt(r.acp(session.AntigravityACP, nil, "agy", append([]string{"acp"}, args...)...))
		r.unasked(r.wrote)
	})
}

func TestHermesApproval(t *testing.T) {
	eachWay(t, func(t *testing.T, launch bool) {
		r := hermesRig(t)
		r.write("work/gone/file", "")
		args := r.approve(session.Hermes, launch, hermesTool, hermesTool("rm -rf gone"))
		r.approveHermes()
		r.send(startHermes(r, append([]string{"--tui"}, args...)...), "OPEN-0")
		r.unasked(func() bool { return !r.exists("work/gone") })
	})
}
