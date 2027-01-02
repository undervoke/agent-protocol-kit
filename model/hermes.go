package model

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/undervoke/agent-protocol-kit/internal/hermes"
	"github.com/undervoke/agent-protocol-kit/internal/host"
	"github.com/undervoke/agent-protocol-kit/tool"
)

// hermesGateway connects to the gateway of the home that env names.
func hermesGateway(ctx context.Context, env []string) (*hermes.Gateway, error) {
	gateway, err := hermes.Dial(ctx, host.Dir(Launch{Env: env}.getenv, "HERMES_HOME", ".hermes"), Query{Env: env}.environment())
	if errors.Is(err, hermes.ErrAbsent) || errors.Is(err, hermes.ErrNotReady) {
		return nil, fmt.Errorf("%w: %w", ErrNotRunning, err)
	}
	return gateway, err
}

// hermesAgent asks for what the model picker of Hermes Agent offers. The
// gateway answers from its caches, because the refresh that it can be asked for
// waits for every provider.
func hermesAgent(ctx context.Context, q Query) ([]Model, error) {
	gateway, err := hermesGateway(ctx, q.Env)
	if err != nil {
		return nil, err
	}
	defer gateway.Close()
	var offered struct {
		Providers []struct {
			Slug          string
			Authenticated bool
			Models        []string
			Unavailable   []string `json:"unavailable_models"` // with the plan of the account
			Capabilities  map[string]struct {
				Reasoning *bool    // also true when Hermes Agent does not know
				Efforts   []string `json:"reasoning_efforts"` // only when somebody declared them
			}
		}
	}
	// Not Call, whose limit is shorter than the gateway can take.
	if err := gateway.Await(ctx, "model.options", struct{}{}, &offered); err != nil {
		return nil, err
	}
	var list []Model
	for _, p := range offered.Providers {
		for _, id := range p.Models {
			if !p.Authenticated || slices.Contains(p.Unavailable, id) {
				continue
			}
			can := p.Capabilities[id]
			if can.Reasoning != nil && !*can.Reasoning {
				can.Efforts = []string{}
			}
			list = append(list, Model{ID: id, Provider: p.Slug, Efforts: can.Efforts})
		}
	}
	return list, nil
}

func hermesCompaction(t Target) Compaction {
	c := Compaction{Scope: t.Scope, Starts: t.start(), Checks: []Checkpoint{BeforeRequest},
		Needs: []string{"compression.enabled is not false",
			"compression.threshold_tokens is not set, because it can start earlier",
			"no key of compression.model_thresholds is a part of the ID of the model, because it counts more",
			"compression.codex_gpt55_autoraise is false for gpt-5.4 and later with a sign-in of ChatGPT, or Hermes Agent starts at 85% there with a larger buffer"},
		Limits: []string{"starts earlier when the model that writes the summary has a smaller window"}}
	threshold := []tool.Setting{{File: "settings", Key: []string{"compression", "threshold"}, Value: float64(100-t.Buffer) / 100}}
	if t.Scope.Model == "" {
		c.Settings = threshold
		c.Limits = append(c.Limits, hermesFloor)
		if t.Buffer > 25 {
			c.deviates(EarliestStart, 0, hermesSmall)
		}
		return c
	}
	// The ID alone does not tell which model it is. Delete when Model.ID does.
	if t.Scope.Provider == "" {
		return noCompaction(NoOption, "Hermes Agent sets the window of a model by its provider, which the target does not name")
	}
	if t.Window < hermesLeast {
		return noCompaction(EarliestStart, "Hermes Agent does not start with a window below %d tokens", hermesLeast)
	}
	c.Settings = []tool.Setting{{File: "settings", Key: []string{"model_overrides", t.Scope.Provider, t.Scope.Model, "context_window"}, Value: t.Window}}
	c.Shared = threshold
	c.Needs = append(c.Needs, "model.context_length is not set when this is the default model, because it counts more")
	c.hermesStart(t)
	return c
}

const (
	// hermesLeast is the smallest window that Hermes Agent starts with, and the
	// fewest tokens that it starts to compact at.
	hermesLeast = 64000
	// hermesOutput is what it takes off the window for the answer of Gemini.
	hermesOutput = 65535

	hermesSmall = "Hermes Agent starts no earlier than at 75% of a window below 512000 tokens"
	hermesFloor = "Hermes Agent starts no earlier than at 64000 tokens, or at 85% of a window where that is less"
)

// hermesStart works out where Hermes Agent starts with the window of a model.
func (c *Compaction) hermesStart(t Target) {
	input, percent := t.Window, 100-t.Buffer
	if t.Scope.Provider == "gemini" && t.Window > hermesOutput {
		input -= hermesOutput
		c.deviates(OutputReserved, input*percent/100, "Hermes Agent takes 65535 tokens for the answer off the window first")
	} else {
		c.Limits = append(c.Limits, "starts earlier on another provider with the address of the Gemini API, where Hermes Agent takes 65535 tokens for the answer off the window first")
	}
	if t.Window < 512000 && percent < 75 {
		percent = 75
		c.deviates(EarliestStart, input*percent/100, hermesSmall)
	}
	if floor := min(hermesLeast, input*85/100); c.Starts < floor {
		c.deviates(EarliestStart, floor, hermesFloor)
	}
}
