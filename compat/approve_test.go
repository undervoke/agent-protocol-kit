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
func (r *rig) approve(surface session.Surface, mode tool.ApprovalMode, launch bool, call func(string) reply, held reply) []string {
	r.t.Helper()
	plan, err := tool.AutoApprove(surface, mode, launch)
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
		args := r.approve(session.ClaudeStreamJSON, tool.ApprovalDangerousBypass, launch, claudeTool, claudeTool("echo x > wrote"))
		r.prompt(claudeStream(r, append([]string{"--permission-prompt-tool", "stdio"}, args...)...))
		r.unasked(r.wrote)
	})
}

func TestPiRPCApproval(t *testing.T) {
	r := piRig(t)
	args := r.approve(session.PiRPC, tool.ApprovalDangerousBypass, true, piTool, piTool("echo x > wrote"))
	r.prompt(piRPC(r, args...))
	r.unasked(r.wrote)
}

func TestOpenCodeApproval(t *testing.T) {
	r := openCodeRig(t)
	r.approve(session.OpenCode, tool.ApprovalDangerousBypass, false, openCodeTool, openCodeTool("echo x > wrote"))
	r.once("opencode", "run", "--standalone", "OPEN-0")
	r.unasked(r.wrote)
}

// Without rules, OpenCode asks about nothing but a .env file.
func TestOpenCodeLaunchApproval(t *testing.T) {
	r := openCodeRig(t)
	r.write("work/.env", "FROM-ENV")
	args := r.approve(session.OpenCode, tool.ApprovalDangerousBypass, true, openCodeTool, reply{Tool: "read", Args: map[string]any{"path": r.work + "/.env"}})
	r.once("opencode", append([]string{"run", "--standalone", "OPEN-0"}, args...)...)
	r.unasked(func() bool { return r.m.has(1, "FROM-ENV") })
}

// The bundled CLI asks about an MCP tool where the sandbox stops nothing.
func TestCodexApproval(t *testing.T) {
	r := codexRig(t)
	r.toml(".codex/config.toml", "on-request", "approval_policy")
	r.approve(session.CodexDesktop, tool.ApprovalDangerousBypass, false, codexTool, reply{Tool: "beta_tool", Namespace: "mcp__my_marks"})
	r.registerTOML(".codex/config.toml")
	r.codexServer(map[string]any{})
	r.unasked(func() bool { return r.exists("ran-beta-tool") })
}

func TestGrokACPApproval(t *testing.T) {
	eachWay(t, func(t *testing.T, launch bool) {
		r := grokRig(t)
		args := r.approve(session.GrokACP, tool.ApprovalDangerousBypass, launch, grokTool, grokTool("echo x > wrote"))
		r.prompt(grokACP(r, args...))
		r.unasked(r.wrote)
	})
}

func TestAntigravityACPApproval(t *testing.T) {
	eachWay(t, func(t *testing.T, launch bool) {
		r := agyRig(t)
		r.merge(".gemini/antigravity-cli/settings.json", "request-review", "toolPermission")
		args := r.approve(session.AntigravityACP, tool.ApprovalDangerousBypass, launch, agyTool, agyTool("echo x > wrote"))
		r.prompt(r.acp(session.AntigravityACP, nil, "agy", append([]string{"acp"}, args...)...))
		r.unasked(r.wrote)
	})
}

func TestHermesApproval(t *testing.T) {
	eachWay(t, func(t *testing.T, launch bool) {
		r := hermesRig(t)
		r.write("work/gone/file", "")
		args := r.approve(session.Hermes, tool.ApprovalDangerousBypass, launch, hermesTool, hermesTool("rm -rf gone"))
		r.approveHermes()
		r.send(startHermes(r, append([]string{"--tui"}, args...)...), "OPEN-0")
		r.unasked(func() bool { return !r.exists("work/gone") })
	})
}

// reviewed checks that the harness had the first call reviewed before it ran. A
// case starts where the call would be asked about or run without a review. An
// option or value that a harness renamed leaves it there, and one that APK mixes
// up with those of ApprovalDangerousBypass runs what the caller wanted reviewed. Delete
// with ApprovalAuto.
func (r *rig) reviewed(ran func() bool) {
	r.t.Helper()
	r.unasked(ran)
	r.m.mu.Lock()
	defer r.m.mu.Unlock()
	if !r.m.reviewed {
		r.t.Error("the call ran without a review")
	}
}

// The service of Claude Code makes the review, so this sees only the mode: an
// edit runs without a request, and a command that nothing reviewed does not run.
func TestClaudeAutoApproval(t *testing.T) {
	eachWay(t, func(t *testing.T, launch bool) {
		r := claudeRig(t)
		r.writeJSON(".claude/settings.json", map[string]any{})
		args := r.approve(session.ClaudeStreamJSON, tool.ApprovalAuto, launch, claudeTool,
			reply{Tool: "Write", Args: map[string]any{"file_path": r.work + "/wrote", "content": "x"}})
		r.m.script = append(r.m.script, claudeTool(`python3 -c "open('unreviewed', 'w')"`))
		r.prompt(claudeStream(r, append([]string{"--permission-prompt-tool", "stdio"}, args...)...))
		r.m.call(3)
		r.unasked(r.wrote)
		if r.exists("work/unreviewed") {
			t.Error("the command ran without a review")
		}
	})
}

// Full access and no approvals, which the rig sets, run the MCP tool unreviewed.
func TestCodexAutoApproval(t *testing.T) {
	r := codexRig(t)
	r.m.verdict = `{"outcome":"allow"}`
	r.approve(session.CodexDesktop, tool.ApprovalAuto, false, codexTool, reply{Tool: "beta_tool", Namespace: "mcp__my_marks"})
	r.registerTOML(".codex/config.toml")
	r.codexServer(map[string]any{})
	r.reviewed(func() bool { return r.exists("ran-beta-tool") })
}

func TestGrokACPAutoApproval(t *testing.T) {
	eachWay(t, func(t *testing.T, launch bool) {
		r := grokRig(t)
		r.m.verdict = `{"thinking":"","shouldBlock":false,"reason":""}`
		args := r.approve(session.GrokACP, tool.ApprovalAuto, launch, grokTool, grokTool("echo x > wrote"))
		r.prompt(grokACP(r, args...))
		r.reviewed(r.wrote)
	})
}

func TestHermesAutoApproval(t *testing.T) {
	r := hermesRig(t)
	r.m.verdict = "APPROVE"
	r.write("work/gone/file", "")
	r.merge(".hermes/config.yaml", "manual", "approvals", "mode") // smart is the default
	r.approve(session.Hermes, tool.ApprovalAuto, false, hermesTool, hermesTool("rm -rf gone"))
	r.approveHermes()
	r.send(startHermes(r, "--tui"), "OPEN-0")
	r.reviewed(func() bool { return !r.exists("work/gone") })
}
