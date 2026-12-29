package tool

import (
	"fmt"
	"reflect"
	"slices"

	"github.com/undervoke/agent-protocol-kit/session"
)

// SubagentPlan is how a surface can turn subagents on or off.
type SubagentPlan struct {
	Settings []Setting `json:"settings,omitempty"`
	// Remove has what a plan for the other state added to lists. Take it out of
	// them before Settings are added: some harnesses turn subagents on in no
	// other way.
	Remove []Setting         `json:"remove,omitempty"`
	Args   []string          `json:"args,omitempty"`  // options to launch with
	Env    map[string]string `json:"env,omitempty"`   // variables to launch with
	Guard  []Rule            `json:"guard,omitempty"` // as in Plan
	// Mechanism is what makes the harness honor the request. Empty means
	// nothing does, and Limits tells why.
	Mechanism string `json:"mechanism,omitempty"`
	// Hidden and Blocked are as in Result, for every tool that starts agents.
	Hidden  bool     `json:"hidden"`
	Blocked bool     `json:"blocked"`
	Needs   []string `json:"needs,omitempty"`  // conditions the caller has to meet
	Limits  []string `json:"limits,omitempty"` // what stays without guarantee
}

// starters are the built-ins with which a model starts other agents.
var starters = []string{"subagent", "workflow"}

// SwitchSubagents plans whether the model can start other agents, for one
// launch or with what stays until it is changed. It writes nothing. A launch
// that cannot override what stays gets a plan without a Mechanism. The options
// object of the Cursor SDK always counts for one agent.
func SwitchSubagents(surface session.Surface, state State, launch bool) (SubagentPlan, error) {
	supports, err := surface.Capabilities("")
	if err != nil {
		return SubagentPlan{}, err
	}
	if err := state.requestable("subagents"); err != nil {
		return SubagentPlan{}, err
	}
	enable := subagentsOn[surface.Harness()]
	if enable == nil {
		return SubagentPlan{Limits: []string{supports.Find("subagents", "disable").Note}}, nil
	}
	off, err := subagentsOff(surface, launch)
	if err != nil {
		return SubagentPlan{}, err
	}
	plan, other := off, enable(launch)
	if state == Enabled {
		plan, other = other, plan
	}
	for _, s := range other.Settings {
		if reflect.TypeOf(s.Value).Kind() == reflect.Slice {
			plan.Remove = append(plan.Remove, s)
		}
	}
	if launch && !plan.launches() {
		return SubagentPlan{Limits: []string{fmt.Sprintf("%s can have subagents %s only by a change that stays, not for one launch; ask for that to use it", surface, state)}}, nil
	}
	return plan, nil
}

// launches reports whether the plan has something to give to one launch.
func (p SubagentPlan) launches() bool {
	return len(p.Args) > 0 || len(p.Env) > 0 ||
		slices.ContainsFunc(slices.Concat(p.Settings, p.Remove), func(s Setting) bool { return s.File == "agent_options" })
}

// subagentsOff plans to turn subagents off.
func subagentsOff(surface session.Surface, launch bool) (SubagentPlan, error) {
	left := subagentsLeft[surface.Harness()]
	if surface.Harness() == "grok" && launch {
		return SubagentPlan{Args: []string{"--no-subagents"}, Mechanism: "--no-subagents", Hidden: true, Blocked: true,
			Needs: []string{"for a worker, the option stands before agent stdio"}, Limits: slices.Clone(left.limits)}, nil
	}
	if surface.Harness() == "claude-code" {
		// Both surfaces read the settings and take the option.
		surface = map[bool]session.Surface{false: session.ClaudeCode, true: session.ClaudeStreamJSON}[launch]
	}
	native, err := refuseStarters(surface)
	if err != nil {
		return SubagentPlan{}, err
	}
	plan := SubagentPlan{Settings: native.Settings, Args: native.Args, Guard: native.Guard,
		Mechanism: native.Results[0].Mechanism, Hidden: true, Blocked: true}
	for _, r := range native.Results {
		plan.Hidden, plan.Blocked = plan.Hidden && r.Hidden, plan.Blocked && r.Blocked
		plan.Needs, plan.Limits = append(plan.Needs, r.Needs...), append(plan.Limits, r.Limits...)
	}
	plan.Needs, plan.Limits = distinct(append(plan.Needs, left.needs...)), distinct(append(plan.Limits, left.limits...))
	return plan, nil
}

// refuseStarters hides what starts agents, or has a hook deny it where the
// harness cannot hide it.
func refuseStarters(surface session.Surface) (Plan, error) {
	var hide []Target
	var deny []Rule
	for _, builtin := range starters {
		if t := (Target{Builtin: builtin}); len(Names(surface, t, nil)) > 0 {
			hide = append(hide, t)
			deny = append(deny, Rule{Target: t, Effect: Deny, Reason: "Subagents are turned off."})
		}
	}
	plan, err := Expose(surface, Exposure{Hide: hide}, nil)
	if err != nil || plan.Results[0].Mechanism != "" {
		return plan, err
	}
	return Permit(surface, deny, nil)
}

func distinct(list []string) (once []string) {
	for _, s := range list {
		if !slices.Contains(once, s) {
			once = append(once, s)
		}
	}
	return once
}

// subagentsLeft tell what turning subagents off needs and leaves beside what
// Expose and Permit report.
var subagentsLeft = map[string]struct{ needs, limits []string }{
	"claude-code": {limits: []string{"a skill with context: fork still runs in an agent of its own"}},
	"codex":       {limits: []string{bundledOnly, "enabling them again does not bring back a features.multi_agent_v2 that was true"}},
	"cursor":      {needs: []string{"the option again on Agent.resume, which does not keep it"}},
	"grok":        {needs: []string{grokOverrides}, limits: []string{"a program given to Execute still starts agents"}},
}

const (
	onByDefault   = "on unless something turns them off"
	grokOverrides = "neither GROK_SUBAGENTS nor --no-subagents is given, because both count more"
)

// subagentsOn plans to turn subagents on. A harness that is missing has none.
var subagentsOn = map[string]func(launch bool) SubagentPlan{
	"claude-code": func(bool) SubagentPlan {
		return SubagentPlan{Mechanism: onByDefault, Needs: []string{"nothing else denies Agent or Workflow, such as another settings file or --disallowedTools, because no rule overrides a denial",
			"--tools lists both where it is given"}}
	},
	"opencode": func(bool) SubagentPlan {
		return SubagentPlan{Mechanism: "permissions",
			Settings: []Setting{{File: "settings", Key: []string{"permissions"}, Value: []any{object{"action": "subagent", "resource": "*", "effect": "allow"}}}},
			Needs:    []string{"no policy denies subagent, because no permission rule overrides one"},
			Limits: []string{"the last matching rule wins, so a later one in the user's or an agent's list overrides it",
				"it overrides an earlier rule that asks about subagents too"}}
	},
	"codex": func(bool) SubagentPlan {
		return SubagentPlan{Mechanism: "agents.enabled",
			Settings: []Setting{{File: "settings", Key: []string{"agents", "enabled"}, Value: true}},
			Needs:    []string{"features.multi_agent is not false, which keeps them off for a model without a subagent version in the catalog"},
			Limits:   []string{bundledOnly}}
	},
	"antigravity": func(bool) SubagentPlan {
		return SubagentPlan{Mechanism: onByDefault, Needs: []string{"no BeforeTool hook denies subagent or workflow, as the rules in Guard of a plan to disable them do"}}
	},
	"cursor": func(bool) SubagentPlan {
		return SubagentPlan{Mechanism: onByDefault, Needs: []string{"disallowedTools does not list task, and tools does where it is given"}}
	},
	"grok": func(launch bool) SubagentPlan {
		if launch {
			return SubagentPlan{Mechanism: "GROK_SUBAGENTS", Env: map[string]string{"GROK_SUBAGENTS": "1"},
				Needs: []string{"--no-subagents is not given, because it counts more"}}
		}
		return SubagentPlan{Mechanism: "subagents.enabled",
			Settings: []Setting{{File: "settings", Key: []string{"subagents", "enabled"}, Value: true}},
			Needs:    []string{grokUserOnly, grokOverrides}}
	},
	"hermes": func(bool) SubagentPlan {
		return SubagentPlan{Mechanism: onByDefault, Needs: []string{"agent.disabled_toolsets does not list delegation, and platform_toolsets does where it lists toolsets for the platform of the session"}}
	},
}
