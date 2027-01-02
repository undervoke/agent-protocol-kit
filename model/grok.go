package model

import (
	"context"
	"strings"

	"github.com/undervoke/agent-protocol-kit/tool"
)

// grok reads "grok models", which prints an ID on each line, such as
// "  * grok-4.6 (default)" and "  - grok-4.5".
func grok(ctx context.Context, q Query) ([]Model, error) {
	q.Env = append(q.environment(), "GROK_DISABLE_AUTOUPDATER=1")
	out, err := q.printed(ctx, "grok", "models")
	if err != nil {
		return nil, err
	}
	var list []Model
	_, lines, _ := strings.Cut(out, "Available models:")
	for line := range strings.Lines(lines) {
		if mark, id, found := strings.Cut(strings.TrimSpace(line), " "); found && (mark == "*" || mark == "-") {
			list = append(list, Model{ID: strings.TrimSuffix(id, " (default)")})
		}
	}
	return list, nil
}

func grokCompaction(t Target) Compaction {
	c := Compaction{Scope: t.Scope, Starts: t.start(), Checks: []Checkpoint{BeforeRequest},
		Needs: []string{"a new session, which reads the setting", "GROK_AUTO_COMPACT_THRESHOLD_PERCENT is not set, because it counts more"}}
	set := func(value int, key ...string) {
		c.Settings = append(c.Settings, tool.Setting{File: "settings", Key: key, Value: value})
	}
	const threshold = "auto_compact_threshold_percent"
	if t.Scope.Model == "" {
		set(100-t.Buffer, "session", threshold)
		c.Limits = append(c.Limits, "the one that model has for a model counts more")
		return c
	}
	set(t.Window, "model", t.Scope.Model, "context_window")
	set(100-t.Buffer, "model", t.Scope.Model, threshold)
	c.Needs = append(c.Needs, "Grok Build offers the model, because the setting adds one that it does not know")
	return c
}
