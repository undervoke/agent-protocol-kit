package model

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/undervoke/agent-protocol-kit/internal/hermes"
	"github.com/undervoke/agent-protocol-kit/internal/host"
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
