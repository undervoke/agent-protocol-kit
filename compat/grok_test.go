//go:build compat

package compat

import (
	"testing"

	"github.com/undervoke/agent-protocol-kit/message"
	"github.com/undervoke/agent-protocol-kit/session"
)

func grokRig(t *testing.T) *rig {
	m := newModel(t)
	// Without a proxy that answers, nothing reaches the servers of Grok Build.
	r := newRig(t, m, "HTTPS_PROXY=http://127.0.0.1:9", "HTTP_PROXY=http://127.0.0.1:9", "GROK_DISABLE_AUTOUPDATER=1")
	r.toml(".grok/config.toml", false, "features", "telemetry")
	r.toml(".grok/config.toml", "fake", "models", "default")
	r.grokModel("fake")
	return r
}

func (r *rig) grokModel(id string) {
	for key, value := range map[string]any{"base_url": r.m.URL + "/v1", "api_key": "local", "api_backend": "chat_completions", "context_window": 128000} {
		r.toml(".grok/config.toml", value, "model", id, key)
	}
}

func grokTool(command string) reply {
	return reply{Tool: "Shell", Args: map[string]any{"command": command, "description": "run"}}
}

func grokACP(r *rig, options ...string) *message.Worker {
	return r.acp(session.GrokACP, nil, "grok", append(options, "agent", "stdio")...)
}

func TestGrokInteractiveSession(t *testing.T) {
	r := grokRig(t)
	r.m.script = []reply{r.identifyWith(grokTool)}
	r.terminal("grok", "--always-approve", "--trust", "OPEN-0")
	r.m.call(1)
	r.lists(session.GrokCLI, r.recipient())
}
