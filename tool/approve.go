package tool

import (
	"fmt"
	"strings"

	"github.com/undervoke/agent-protocol-kit/session"
)

// ApprovalMode selects how the harness handles ordinary approval requests.
type ApprovalMode string

const (
	// ApprovalAuto requests native risk review. The harness decides which calls
	// to review and can still ask the user or refuse a call.
	ApprovalAuto ApprovalMode = "auto"
	// ApprovalDangerousBypass skips ordinary approvals where the harness can.
	ApprovalDangerousBypass ApprovalMode = "dangerous_bypass"
)

// ApprovalPlan is how a surface can run tool calls in an ApprovalMode.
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
	Limits    []string  `json:"limits,omitempty"` // what is still asked about, refused or not reviewed
}

// AutoApprove plans tool approval for one launch or as a persistent setting.
// Both modes preserve explicit denials and leave trust and warnings to the user.
// The Cursor SDK options apply to one agent. A missing Mechanism means the mode
// is unsupported in the requested scope; Limits explains why. A Mechanism with
// no Settings or Args means nothing needs changing. AutoApprove writes nothing.
func AutoApprove(surface session.Surface, mode ApprovalMode, launch bool) (ApprovalPlan, error) {
	supports, err := surface.Capabilities("")
	if err != nil {
		return ApprovalPlan{}, err
	}
	planners := approvers[mode]
	// Without this, a missing or misspelled mode finds no planner and returns a
	// plan that looks unsupported. Delete when ApprovalMode is no longer a string.
	if planners == nil {
		return ApprovalPlan{}, fmt.Errorf("approval mode: %q is neither auto nor dangerous_bypass", mode)
	}
	var plan ApprovalPlan
	if planner := planners[surface.Harness()]; planner != nil {
		plan = planner(surface, launch)
	}
	if plan.Mechanism == "" {
		feature := string(mode) + "_setting"
		if launch {
			feature = string(mode) + "_launch"
		}
		plan.Limits = []string{supports.Find("auto_approve", feature).Note}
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

func claudeApproval(launch bool, mode string) ApprovalPlan {
	condition := Condition{"permission_mode": mode}
	if launch {
		return option(condition, "--permission-mode", mode)
	}
	plan := stays(condition, mode, "permissions", "defaultMode")
	plan.Needs = []string{"the settings are those of the user, because Claude Code ignores this mode in the files of a project", modeCounts}
	return plan
}

func grokApproval(surface session.Surface, launch bool, mode, setting string) ApprovalPlan {
	condition := Condition{"permission_mode": mode}
	if !launch {
		plan := stays(condition, setting, "ui", "permission_mode")
		plan.Needs = []string{grokUserOnly, modeCounts}
		return plan
	}
	plan := option(condition, "--permission-mode", mode)
	if surface == session.GrokACP {
		plan.Needs = []string{"the option stands before agent stdio"}
	}
	return plan
}

type approvalPlanners map[string]func(surface session.Surface, launch bool) ApprovalPlan

var approvers = map[ApprovalMode]approvalPlanners{
	ApprovalAuto:            reviewers,
	ApprovalDangerousBypass: bypasses,
}

var bypasses = approvalPlanners{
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
		plan := claudeApproval(launch, "bypassPermissions")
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
		plan := grokApproval(surface, launch, "bypassPermissions", "always-approve")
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

var reviewers = approvalPlanners{
	"antigravity": func(surface session.Surface, launch bool) ApprovalPlan {
		if surface == session.AntigravityACP {
			return ApprovalPlan{}
		}
		condition := Condition{"agentMode": "auto"}
		plan := stays(condition, "auto", "agentMode")
		if launch {
			plan = option(condition, "--mode", "auto")
		} else {
			plan.Needs = []string{"neither --mode nor an agentMode in --settings is given, because both count more"}
		}
		plan.Needs = append(plan.Needs, "--dangerously-skip-permissions is absent because it bypasses review",
			"toolPermission is neither always-proceed (which bypasses approval if auto is unavailable) nor strict (which takes precedence)",
			"the account supports auto and the terminal sandbox works; API key sessions fall back to the default mode",
			"the user trusts the workspace")
		plan.Limits = []string{"only commands that would leave the terminal sandbox are reviewed: sandboxed commands and most edits run without a review",
			"protected files, destructive commands and what the review does not clear still ask, and are refused where nobody can answer"}
		return plan
	},
	"claude-code": func(_ session.Surface, launch bool) ApprovalPlan {
		plan := claudeApproval(launch, "auto")
		plan.Needs = append(plan.Needs, "--dangerously-skip-permissions is absent because it takes precedence",
			"the account, provider and model support auto and policy allows it; otherwise Claude Code starts in manual mode")
		plan.Limits = []string{"reads, edits in the workspace and what an allow rule covers can run without a review",
			"a missing or negative verdict blocks the call; repeated blocks can prompt in an interactive session",
			"ask rules, questions to the user and interactive MCP tools can still require input"}
		return plan
	},
	"codex": func(_ session.Surface, launch bool) ApprovalPlan {
		if launch {
			return ApprovalPlan{}
		}
		plan := stays(Condition{"approval_policy": "on-request", "approvals_reviewer": "auto_review"}, "auto_review", "approvals_reviewer")
		plan.Settings = append(plan.Settings, Setting{File: "settings", Key: []string{"approval_policy"}, Value: "on-request"})
		plan.Needs = []string{"an administrator allows both values"}
		plan.Limits = []string{"only what would ask is reviewed: commands and edits that the sandbox permits run without a review, nearly all of them with danger-full-access",
			"what the review denies or cannot decide is refused without asking, and repeated denials end the turn",
			desktopPolicy, bundledOnly}
		return plan
	},
	"grok": func(surface session.Surface, launch bool) ApprovalPlan {
		plan := grokApproval(surface, launch, "auto", "auto")
		plan.Needs = append(plan.Needs, "--always-approve is absent because Grok Build documents that it takes precedence",
			"auto_mode.enabled, GROK_AUTO_PERMISSION_MODE and the service allow auto; otherwise Grok Build can ask for approval")
		plan.Limits = []string{"mostly shell commands are reviewed: routine ones and edits of ordinary files, even outside the workspace, run without a review",
			"edits of protected files still ask, and so does a call whose review fails; both are refused where nobody can answer",
			"a call that the review blocks is refused or asks"}
		return plan
	},
	"hermes": func(_ session.Surface, launch bool) ApprovalPlan {
		if launch {
			return ApprovalPlan{}
		}
		plan := stays(Condition{"approvals.mode": "smart", "yolo": "false"}, "smart", "approvals", "mode")
		plan.Needs = []string{"--yolo, HERMES_YOLO_MODE and /yolo are off because each skips review",
			"a person can answer: hermes -q and cron jobs refuse what would be reviewed, and -z runs it"}
		plan.Limits = []string{"only commands that match a dangerous pattern are reviewed: others run without a review",
			"a negative verdict or a failed review can prompt the user",
			"commands that can destroy the system, sudo with a password on stdin and approvals.deny are refused, and the file tools still ask about instruction files such as AGENTS.md"}
		return plan
	},
	"cursor": func(session.Surface, bool) ApprovalPlan {
		return ApprovalPlan{Settings: []Setting{{File: "agent_options", Key: []string{"local", "autoReview"}, Value: true}}, Mechanism: "local.autoReview",
			Needs: []string{"Agent.resume needs the option again because it does not keep it",
				"the backend and the team's Auto-run settings allow Auto-review"},
			Limits: []string{"if the team disables Auto-review, the SDK can fall back to Run Everything and run calls without review",
				"a call that fails review is refused or sent to the caller's onToolApproval handler",
				"allowlisted calls and customTools run without a review"}}
	},
}

const modeCounts = "no --permission-mode is given, because it counts more"
