package model

import (
	"cmp"
	"errors"
	"fmt"
	"strings"

	"github.com/undervoke/agent-protocol-kit/session"
	"github.com/undervoke/agent-protocol-kit/tool"
)

// SubagentModel is what subagents are to start with.
type SubagentModel struct {
	// Model is the one from List, or has at least its ID. With Efforts, an
	// effort that is not among them gets a plan without a Mechanism.
	Model Model
	// Provider is for Hermes Agent, as in Launch.
	Provider string
	Effort   string // one of Model.Efforts, or "" for the default
}

// SubagentPlan is how a surface can start subagents with a model.
type SubagentPlan struct {
	Settings []tool.Setting `json:"settings,omitempty"`
	// Mechanism is what makes the harness honor the request. Empty means
	// nothing does, and Limits tells why.
	Mechanism string   `json:"mechanism,omitempty"`
	Needs     []string `json:"needs,omitempty"`  // conditions the caller has to meet
	Limits    []string `json:"limits,omitempty"` // what stays without guarantee
}

// SubagentDefault plans the model and the effort of every subagent for which
// neither the call nor its definition names a model, with settings that stay. It
// writes and starts nothing. A plan is for all of the selection or has no
// Mechanism. Whether a session that is already open follows it is unknown.
func SubagentDefault(surface session.Surface, m SubagentModel) (SubagentPlan, error) {
	supports, err := surface.Capabilities("")
	if err != nil {
		return SubagentPlan{}, err
	}
	const protocol = "subagent_default"
	plan := adapters[surface.Harness()].subagents
	if plan == nil {
		return noSubagentDefault("%s", supports.Find(protocol, "model").Note), nil
	}
	// A harness takes an empty one for that of the session, without a word.
	// Delete when callers can no longer pass an ID from a file or a request.
	if m.Model.ID == "" {
		return SubagentPlan{}, errors.New("the selection names no model")
	}
	if m.Provider, err = provider(surface, m.Provider, m.Model); err != nil {
		return SubagentPlan{}, err
	}
	switch lacks := lacksEffort(m.Model, m.Effort); {
	case m.Effort != "" && !supports.Supports(protocol, "effort"):
		return noSubagentDefault("%s; ask without an effort to use the model", supports.Find(protocol, "effort").Note), nil
	case lacks != "":
		return noSubagentDefault("%s", lacks), nil
	}
	return plan(m), nil
}

func noSubagentDefault(format string, args ...any) SubagentPlan {
	return SubagentPlan{Limits: []string{fmt.Sprintf(format, args...)}}
}

// set adds a setting of the user.
func (p *SubagentPlan) set(value string, key ...string) {
	p.Settings = append(p.Settings, tool.Setting{File: "settings", Key: key, Value: value})
}

// effort sets the one that was asked for. Without one, an effort that is still
// set from before would count for the new model. unchecked tells what the harness
// does with one that the model lacks.
func (p *SubagentPlan) effort(m SubagentModel, unchecked string, key ...string) {
	if m.Effort == "" {
		p.Needs = append(p.Needs, strings.Join(key, ".")+" is not set, because it would count for this model too")
		return
	}
	p.set(m.Effort, key...)
	if m.Model.Efforts == nil {
		p.Limits = append(p.Limits, "not checked whether the model takes the effort: "+unchecked)
	}
}

func claudeSubagents(m SubagentModel) SubagentPlan {
	// Claude Code sends "default" to its provider literally. Delete when Claude
	// Code resolves "default" in CLAUDE_CODE_SUBAGENT_MODEL.
	if m.Model.ID == "default" {
		return noSubagentDefault(`Claude Code would send "default" to its provider as the ID of a model; name the model that it stands for`)
	}
	const variable = "CLAUDE_CODE_SUBAGENT_MODEL"
	p := SubagentPlan{Mechanism: variable,
		Needs: []string{"CLAUDE_CODE_WORKFLOW_SUBAGENT_MODEL is not set, because it counts more for the agents of a workflow"},
		Limits: []string{
			"the built-in agents Explore and Plan keep their own model, unless CLAUDE_CODE_SUBAGENT_MODEL_FORCE is set, which also replaces the one that a call or a definition names",
			"a fork keeps the model and the effort of the session",
			"not checked whether Claude Code offers the model: it asks its provider for any model"}}
	p.set(m.Model.ID, "env", variable)
	p.effort(m, "Claude Code lowers it or leaves it out", "env", "CLAUDE_CODE_SUBAGENT_EFFORT")
	if m.Effort != "" {
		p.Needs = append(p.Needs, "CLAUDE_CODE_EFFORT_LEVEL is not set, because it counts more than the effort")
		p.Limits = append(p.Limits, "the effort also applies to agents that keep a model of their own")
	}
	return p
}

func codexSubagents(m SubagentModel) SubagentPlan {
	p := SubagentPlan{Mechanism: "agents.default_subagent_model", Limits: []string{
		"checked with the bundled CLI, not in Codex Desktop itself",
		"not checked whether Codex Desktop offers the model: it starts no subagent with one that it does not"}}
	p.set(m.Model.ID, "agents", "default_subagent_model")
	// Codex takes the effort of the session only together with its model.
	m.Effort = cmp.Or(m.Effort, m.Model.DefaultEffort)
	if m.Effort == "" {
		p.Limits = append(p.Limits, "the subagents start with the default effort of the model, which can be lower than that of the session")
	}
	p.effort(m, "Codex Desktop starts no subagent with one that it lacks", "agents", "default_subagent_reasoning_effort")
	return p
}

func hermesSubagents(m SubagentModel) SubagentPlan {
	p := SubagentPlan{Mechanism: "delegation.model",
		Needs:  []string{"delegation.base_url is not set and delegation.backend is no other than default, because both can lead to another model or provider"},
		Limits: []string{"not checked whether the provider has the model"}}
	p.set(m.Model.ID, "delegation", "model")
	if m.Provider != "" {
		p.set(m.Provider, "delegation", "provider")
	} else {
		p.Needs = append(p.Needs, "delegation.provider is not set, because it would count for this model too")
		p.Limits = append(p.Limits, "the subagents use the provider of the session")
	}
	p.effort(m, "Hermes Agent takes that of the session for one that it does not know", "delegation", "reasoning_effort")
	return p
}

func openCodeSubagents(m SubagentModel) SubagentPlan {
	// OpenCode would start no subagent. Delete when Model holds the provider by
	// itself.
	if provider, model, _ := strings.Cut(m.Model.ID, "/"); provider == "" || model == "" {
		return noSubagentDefault("OpenCode names a model as provider/model, not as %q", m.Model.ID)
	}
	p := SubagentPlan{Mechanism: "agents.<name>.model",
		Needs: []string{"no agent file such as agents/general.md names a model, because it counts more"},
		Limits: []string{"only for the built-in agents general and explore; one that the user defined without a model keeps that of the session",
			"not checked whether OpenCode offers the model: it starts no subagent with one that it does not"}}
	model := m.Model.ID
	if m.Effort != "" {
		model += "#" + m.Effort
		if m.Model.Efforts == nil {
			p.Limits = append(p.Limits, "not checked whether the model has the variant: OpenCode starts no subagent with one that it lacks")
		}
	}
	p.set(model, "agents", "general", "model")
	p.set(model, "agents", "explore", "model")
	return p
}

func grokSubagents(m SubagentModel) SubagentPlan {
	p := SubagentPlan{Mechanism: "subagents.models",
		Needs: []string{"the user's config.toml, because Grok Build reads this key in no other"},
		Limits: []string{"only for the built-in agents general-purpose and explore; one that the user defined, or that a program given to Execute starts, keeps the model of the session",
			"the subagents start with the default effort of the model, not with that of the session",
			"not checked whether Grok Build offers the model: it takes that of the session for one that it does not"}}
	p.set(m.Model.ID, "subagents", "models", "general-purpose")
	p.set(m.Model.ID, "subagents", "models", "explore")
	return p
}
