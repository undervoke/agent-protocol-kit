// Package model lists the models a harness offers, selects the one that a new
// session starts with, reports the automatic compaction threshold, and plans how
// to change it and the default model of subagents.
package model

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"

	"github.com/undervoke/agent-protocol-kit/internal/host"
	"github.com/undervoke/agent-protocol-kit/session"
	"github.com/undervoke/agent-protocol-kit/tool"
)

// Model is a model a harness offers. What the harness does not tell stays
// empty, which never stands for "none", "off" or a default.
type Model struct {
	// ID is what the harness takes as a model: provider/model for OpenCode and
	// Pi.
	ID string `json:"id"`
	// Provider is set on Hermes Agent only, which takes it apart from the ID:
	// several providers can have a model with the same one.
	Provider string `json:"provider,omitempty"`
	Name     string `json:"name,omitempty"`
	// ContextWindow is the window that the harness has for the model, in tokens,
	// which need not be the maximum context: what the model can really take. On
	// OpenCode and Pi it is the configured window, which the harness counts
	// against and a setting changes, as those of CompactAt do. On Claude Code and
	// Codex Desktop it stays what it is without such a setting. Claude Code and Pi
	// also have a number for a model they do not know. See Query.Windows for
	// Claude Code.
	ContextWindow int `json:"context_window,omitempty"`
	// Efforts are the values the harness takes for this model, by its own names.
	// Empty means that the model takes none, and nil that the harness does not
	// tell. On OpenCode they are the variants of the model.
	Efforts []string `json:"efforts"`
	// DefaultEffort is the one of the model itself, which a setting can replace.
	DefaultEffort string `json:"default_effort,omitempty"`
	// Condition is what the model decides about the paths to MCP tools, for
	// Result.Through of package tool. Only Codex Desktop leaves that to the
	// model. Needs tells what decides a name that is not there.
	Condition tool.Condition `json:"condition,omitempty"`
	Needs     []string       `json:"needs,omitempty"`
}

// Query is the launch to ask for, because its settings and sign-in decide what
// a harness offers.
type Query struct {
	Dir  string   // where the session would start, or "" for the current directory
	Env  []string // its environment, also when empty, or nil for that of this process
	Args []string // its options, without one that chooses a session
	// Windows are the IDs of the models whose window is wanted on Claude Code,
	// which sends about ten requests for each to its provider to tell. The
	// others tell every window without a request, except Antigravity, Grok Build
	// and Hermes Agent, which tell none.
	Windows []string
}

type adapter struct {
	list      func(context.Context, Query) ([]Model, error)
	compactAt func(Target) Compaction
	// bufferAlone tells that compactAt takes no window for every model, and the
	// buffer without one.
	bufferAlone bool
	starts      func(context.Context, CompactionQuery) (int, error)
	subagents   func(SubagentModel) SubagentPlan
}

var adapters = map[string]adapter{
	"claude-code": {list: claudeCode, compactAt: claudeCompaction, starts: claudeStarts, subagents: claudeSubagents},
	"codex":       {list: codexDesktop, compactAt: codexCompaction, subagents: codexSubagents},
	"opencode":    {list: openCode, compactAt: openCodeCompaction, bufferAlone: true, subagents: openCodeSubagents},
	"pi":          {list: pi, compactAt: piCompaction, starts: piStarts},
	"antigravity": {list: antigravity, compactAt: antigravityCompaction},
	"grok":        {list: grok, compactAt: grokCompaction, bufferAlone: true, subagents: grokSubagents},
	"hermes":      {list: hermesAgent, compactAt: hermesCompaction, bufferAlone: true, subagents: hermesSubagents},
}

// List asks the harness for its models without changing settings. Except on
// OpenCode and Hermes Agent, it runs a temporary process that leaves sessions
// unchanged but can write logs and caches. Claude Code runs no hooks unless
// Args has --settings of its own. Pi extensions and OpenCode plugins can add
// models; --no-extensions leaves out those of Pi. Host.Running leaves out the
// session that this opens on Claude Code and Pi, and hook.Serve passes its
// start, also where an earlier APK installed the adapters.
//
// On OpenCode, List asks the background service for models in Dir. Env locates
// the service. If none runs, List starts one with Env and leaves it running,
// or returns ErrNotRunning if the service is disabled. Startup can resume
// interrupted sessions and make model calls. A running service uses its own
// settings and sign-ins. Recent changes may take time to appear. Args is ignored.
//
// On Hermes Agent it starts nothing and asks the gateway of the home that Env
// names, or returns ErrNotRunning. Dir and Args do not count there. ctx is the
// only time limit, and the gateway can take ten seconds when the endpoint of the
// default model does not answer.
func List(ctx context.Context, surface session.Surface, q Query) ([]Model, error) {
	list := adapters[surface.Harness()].list
	if list == nil {
		return nil, fmt.Errorf("%s has no command that lists models; FromCursor reads what the Cursor SDK returns", surface)
	}
	return list(ctx, q)
}

func (q Query) environment() []string {
	if q.Env == nil {
		return os.Environ()
	}
	return slices.Clip(q.Env)
}

func (q Query) command(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, append(args, q.Args...)...)
	cmd.Dir, cmd.Env = q.Dir, q.environment()
	return cmd
}

// printed returns what a command of a harness prints.
func (q Query) printed(ctx context.Context, name string, args ...string) (string, error) {
	q.Args = append(slices.Clip(q.Args), args...)
	cmd := q.command(ctx, name)
	var said strings.Builder
	cmd.Stderr = &said
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, strings.TrimSpace(said.String()))
	}
	return string(out), nil
}

// process is a harness that answers on stdout until its stdin ends.
type process struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout *bufio.Reader
	stderr strings.Builder
}

func start(cmd *exec.Cmd) (*process, error) {
	p := &process{cmd: cmd}
	cmd.Stderr = &p.stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	p.stdin, p.stdout = stdin, bufio.NewReader(stdout)
	return p, cmd.Start()
}

// ask writes a request and reads up to the line that answers it.
func ask[T any](p *process, request any, answers func(T) bool) (T, error) {
	if err := json.NewEncoder(p.stdin).Encode(request); err != nil {
		return *new(T), p.failed(err)
	}
	for {
		line, err := p.stdout.ReadBytes('\n')
		if err != nil {
			return *new(T), p.failed(err)
		}
		var said T
		if json.Unmarshal(line, &said) == nil && answers(said) {
			return said, nil
		}
	}
}

// failed adds what a process said before it ended.
func (p *process) failed(err error) error {
	p.close()
	return fmt.Errorf("%s: %w: %s", p.cmd.Args[0], err, strings.TrimSpace(p.stderr.String()))
}

func (p *process) close() { host.Stop(p.cmd, p.stdin) }
