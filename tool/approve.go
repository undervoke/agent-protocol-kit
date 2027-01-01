package tool

import (
	"strings"

	"github.com/undervoke/agent-protocol-kit/session"
)

// ApprovalPlan is how a surface can run tool calls without asking.
type ApprovalPlan struct {
	Settings []Setting `json:"settings,omitempty"`
	Args     []string  `json:"args,omitempty"` // options to launch with
	// Mechanism is what makes the harness honor the request. Empty means
	// nothing does, and Limits tells why.
	Mechanism string `json:"mechanism,omitempty"`
	// Condition is what the plan gives a session. Result.Under takes it, with
	// what else the caller launches with, to tell what an Ask comes to.
	Condition Condition `json:"condition,omitempty"`
	Needs     []string  `json:"needs,omitempty"`  // conditions the caller has to meet
	Limits    []string  `json:"limits,omitempty"` // what is still asked about or refused
}

// AutoApprove plans how calls that no rule or hook holds run without asking,
// while what a rule denies stays denied, for one launch or with what stays until
// it is changed. It writes nothing, and leaves trust and warnings to the user. A
// plan with a Mechanism but no Settings or Args has nothing to change. A launch
// that cannot override what stays gets a plan without a Mechanism.
func AutoApprove(surface session.Surface, launch bool) (ApprovalPlan, error) {
	supports, err := surface.Capabilities("")
	if err != nil {
		return ApprovalPlan{}, err
	}
	plan := approvers[surface.Harness()](surface, launch)
	if plan.Mechanism == "" {
		plan.Limits = []string{supports.Find("auto_approve", "launch").Note}
	}
	return plan, nil
}

// option is a plan for one launch, named after its first argument.
func option(condition Condition, args ...string) ApprovalPlan {
	return ApprovalPlan{Args: args, Mechanism: args[0], Condition: condition}
}

// stays is a plan for a key in the settings.
func stays(condition Condition, value string, key ...string) ApprovalPlan {
	return ApprovalPlan{Settings: []Setting{{File: "settings", Key: key, Value: value}}, Mechanism: strings.Join(key, "."), Condition: condition}
}

// approvers plan for a harness. A plan without a Mechanism is for a launch that
// cannot override what stays.
var approvers = map[string]func(surface session.Surface, launch bool) ApprovalPlan{
	"opencode": func(_ session.Surface, launch bool) ApprovalPlan {
		if !launch {
			return ApprovalPlan{Mechanism: runsUnruled, Limits: []string{"an ask rule from any source still applies", asksEnv}}
		}
		plan := option(Condition{"auto": "true"}, "--auto")
		plan.Needs = []string{"the session starts with opencode or opencode run, because opencode mini and the service take no such option"}
		plan.Limits = []string{"opencode run refuses what a policy requires approval for"}
		return plan
	},
	"antigravity": func(surface session.Surface, launch bool) ApprovalPlan {
		condition := Condition{"toolPermission": "always-proceed"}
		plan := stays(condition, "always-proceed", "toolPermission")
		if launch {
			plan = option(condition, "--dangerously-skip-permissions")
		}
		plan.Needs = []string{"the user trusts the workspace"}
		if launch && surface == session.AntigravityACP {
			plan.Needs = append(plan.Needs, "the option stands after agy acp")
		}
		plan.Limits = []string{"commands on the system denylist are refused, and so are the credential files that Antigravity manages",
			"an administrator can require a review, which agy -p refuses"}
		return plan
	},
	"claude-code": func(surface session.Surface, launch bool) ApprovalPlan {
		condition := Condition{"permission_mode": "bypassPermissions"}
		plan := option(condition, "--permission-mode", "bypassPermissions")
		if !launch {
			plan = stays(condition, "bypassPermissions", "permissions", "defaultMode")
			plan.Needs = []string{"the settings are those of the user, because Claude Code ignores this mode in the files of a project", modeCounts}
		}
		plan.Needs = append(plan.Needs, "it does not run as root, and neither --restricted nor permissions.disableBypassPermissionsMode is set")
		if surface == session.ClaudeCode {
			plan.Needs = append(plan.Needs, "the user has accepted the warning about this mode, which an interactive session shows first")
		}
		plan.Limits = []string{"removing a critical path, such as / or the home directory, still asks, and is refused where nobody can answer",
			"questions to the user, MCP tools that require interaction and connectors that an organization set to ask still wait"}
		return plan
	},
	"codex": func(_ session.Surface, launch bool) ApprovalPlan {
		if launch {
			return ApprovalPlan{}
		}
		plan := stays(Condition{"approval_policy": "never"}, "never", "approval_policy")
		plan.Limits = []string{"rm with -f or --force is refused in every sandbox mode unless a rule allows the command",
			"the sandbox stays as it is: what it stops, such as a write outside the workspace or to .git or .codex, fails instead of asking",
			"unless sandbox_mode is danger-full-access, an MCP tool is refused that is not annotated as harmless and that no rule allows",
			desktopPolicy, bundledOnly}
		return plan
	},
	"pi": func(session.Surface, bool) ApprovalPlan {
		return ApprovalPlan{Mechanism: runsAll, Limits: []string{"an extension can still hold or refuse a call"}}
	},
	"grok": func(surface session.Surface, launch bool) ApprovalPlan {
		condition := Condition{"permission_mode": "bypassPermissions"}
		plan := option(condition, "--permission-mode", "bypassPermissions")
		if !launch {
			plan = stays(condition, "always-approve", "ui", "permission_mode")
			plan.Needs = []string{grokUserOnly, modeCounts}
		} else if surface == session.GrokACP {
			plan.Needs = []string{"the option stands before agent stdio"}
		}
		plan.Needs = append(plan.Needs, "neither an administrator nor a Windows sandbox profile turns always-approve off")
		plan.Limits = []string{"under file rules, a symlink that cannot be resolved and an ambiguous redirection still ask", "the network lists of a team still apply"}
		return plan
	},
	"hermes": func(_ session.Surface, launch bool) ApprovalPlan {
		plan := stays(Condition{"approvals.mode": "off"}, "off", "approvals", "mode")
		if launch {
			plan = option(Condition{"yolo": "true"}, "--yolo")
		}
		plan.Limits = []string{"commands that can destroy the system, sudo with a password on stdin, approvals.deny and commands too complex to check are refused",
			"the file tools refuse credentials, system paths and the config.yaml of Hermes Agent, and still ask about instruction files such as AGENTS.md and CLAUDE.md"}
		return plan
	},
	"cursor": func(session.Surface, bool) ApprovalPlan {
		return ApprovalPlan{Mechanism: "the Cursor SDK runs local calls without asking",
			Needs:  []string{"neither autoReview nor sandboxOptions.enabled is true and no sandbox.json turns the sandbox on, because calls that need approval are refused then"},
			Limits: []string{"Cursor refuses its own credential files, what .cursorignore lists and what an administrator blocks"}}
	},
}

const modeCounts = "no --permission-mode is given, because it counts more"
