package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"time"

	"github.com/undervoke/agent-protocol-kit/internal/claude"
	"github.com/undervoke/agent-protocol-kit/internal/host"
)

// connectClaude reads the registry each Claude Code process keeps of itself:
// <pid>.json names the inbox socket, and <pid>.<hash>.key holds the token that
// lets another process write to it.
func connectClaude(ctx context.Context, h Host, c *Connection) {
	root := h.dir("CLAUDE_CONFIG_DIR", ".claude")
	entries, _ := filepath.Glob(filepath.Join(root, "sessions", "*.json"))
	for _, path := range entries {
		var entry struct {
			PID                 int
			SessionID           string `json:"sessionId"`
			ProcStart           string `json:"procStart"`
			Version             string
			MessagingSocketPath string `json:"messagingSocketPath"`
		}
		if readJSON(path, &entry) != nil || entry.SessionID != c.ID {
			continue
		}
		c.Version = entry.Version
		if entry.MessagingSocketPath == "" {
			c.set(Unknown, "the session runs without an inbox")
			return
		}
		c.Route = Route{Address: entry.MessagingSocketPath, Records: filepath.Join(root, "projects", "*", c.ID+".jsonl"),
			Secret:   claudeToken(filepath.Join(root, "sessions"), entry.PID, entry.ProcStart),
			Requests: filepath.Join(root, "apk", "compact")}
		c.dial(ctx, entry.MessagingSocketPath)
		if c.State == Connectable && c.Route.Secret == "" {
			c.set(Unknown, "the session's inbox token is not readable")
		}
		return
	}
	c.set(Unknown, "no running Claude Code process registered this session; --bare sessions do not register an inbox")
}

// claudeToken returns the inbox token of one process. A leftover key can
// belong to an earlier process with the same PID, which procStart tells apart.
func claudeToken(dir string, pid int, procStart string) string {
	keys, _ := filepath.Glob(filepath.Join(dir, fmt.Sprintf("%d.*.key", pid)))
	for _, path := range keys {
		var key struct {
			PeerToken string `json:"peerToken"`
			ProcStart string `json:"procStart"`
		}
		if readJSON(path, &key) == nil && key.ProcStart == procStart {
			return key.PeerToken
		}
	}
	return ""
}

var claudeStatus = map[string]Status{"busy": Working, "waiting": Waiting, "idle": Idle}

// runningClaude asks Claude Code, which documents this listing for scripts.
func runningClaude(ctx context.Context, h Host) ([]Process, error) {
	cmd := exec.CommandContext(ctx, "claude", "agents", "--json")
	cmd.Env = append(os.Environ(), "HOME="+h.env("HOME"), "CLAUDE_CONFIG_DIR="+h.env("CLAUDE_CONFIG_DIR"))
	// A launcher script that is killed leaves the real command running, which
	// keeps the output open.
	cmd.WaitDelay = 100 * time.Millisecond
	output, err := cmd.Output()
	if err != nil {
		return nil, failure("claude agents --json", err)
	}
	var sessions []struct {
		PID        int
		SessionID  string `json:"sessionId"`
		Status     string
		WaitingFor string `json:"waitingFor"`
	}
	if err := json.Unmarshal(output, &sessions); err != nil {
		return nil, fmt.Errorf("claude agents --json: %w", err)
	}
	var list []Process
	for _, s := range sessions {
		// A background session stays listed after its process ended.
		if s.PID == 0 || s.SessionID == "" || host.IsProbe(s.SessionID) {
			continue
		}
		p := Process{Identity: Identity{ID: s.SessionID}, PID: s.PID, Status: claudeStatus[s.Status]}
		// It tells this while no turn runs, as when /model is open.
		if p.Status == Waiting && s.WaitingFor == "dialog open" {
			p.Status = Idle
		}
		list = append(list, p)
	}
	return list, nil
}

// usageClaude reads the file in which the plugin in message/claude keeps the
// usage of its session.
func usageClaude(_ context.Context, h Host, id string) (reading, error) {
	path := filepath.Join(h.dir("CLAUDE_CONFIG_DIR", ".claude"), "apk", "usage", id+".json")
	var kept struct {
		Model                                   string
		Used, Window, CompactWindow, CompactsAt int
		AutoCompact                             bool
		Percent                                 *float64 // missing with an earlier plugin
	}
	if err := readJSON(path, &kept); errors.Is(err, fs.ErrNotExist) {
		return reading{}, missingAdapter("no session with the current plugin of message.ClaudeCompactor told its usage")
	} else if err != nil {
		return reading{}, err
	}
	if kept.Percent == nil {
		return reading{}, missingAdapter("the session has an earlier plugin of message.ClaudeCompactor")
	}
	// Claude Code tells where it would start without the percent.
	starts, source := claude.StartsAt(kept.CompactsAt, *kept.Percent), SourceReported
	if starts != kept.CompactsAt {
		source = SourceDerived
	}
	return reading{Model: kept.Model, Used: kept.Used, UsedSource: SourceProvider, Window: kept.Window, CompactWindow: kept.CompactWindow,
		CompactsAt: starts, StartSource: source, AutoCompact: automatic(kept.AutoCompact), MeasuredAt: changed(path)}, nil
}

// renameClaude leaves an open session to the process that has it, which would
// keep the earlier title if another one renamed it.
func renameClaude(ctx context.Context, h Host, id string) (renaming, error) {
	running, err := runningClaude(ctx, h)
	if err != nil {
		return renaming{}, err
	}
	open := slices.ContainsFunc(running, func(p Process) bool { return p.ID == id })
	root := h.dir("CLAUDE_CONFIG_DIR", ".claude")
	r := renaming{live: LiveShown, title: func(ctx context.Context) (string, error) {
		t, err := readClaude(ctx, root, id, "")
		if open && errors.Is(err, ErrNotFound) {
			return "", nil // nothing was said in it yet
		} else if err != nil {
			return "", err
		}
		return t.Title, nil
	}}
	if open {
		r.ask = func(ctx context.Context, title string) (RenameOutcome, string) {
			return askClaude(ctx, filepath.Join(root, "apk", "rename"), id, title)
		}
		return r, nil
	}
	r.ask = func(ctx context.Context, title string) (RenameOutcome, string) {
		return renameSavedClaude(ctx, h, id, title)
	}
	return r, nil
}

// renameSavedClaude resumes the session without input, so that Claude Code gives
// it its name and ends. The safe mode leaves out the hooks and plugins of the
// user.
func renameSavedClaude(ctx context.Context, h Host, id, title string) (RenameOutcome, string) {
	cmd := exec.CommandContext(ctx, "claude", "--safe-mode", "-p", "--resume", id, "--name="+title,
		"--input-format", "stream-json", "--output-format", "stream-json", "--verbose")
	cmd.Env = append(os.Environ(), "HOME="+h.env("HOME"), "CLAUDE_CONFIG_DIR="+h.env("CLAUDE_CONFIG_DIR"))
	_, outcome, reason := ran(ctx, cmd)
	return outcome, reason
}

// askClaude has the plugin in message/claude rename the session of its process.
func askClaude(ctx context.Context, dir, session, title string) (RenameOutcome, string) {
	id := host.UUID()
	switch taken, err := claude.Ask(ctx, dir, session, id, map[string]any{"title": title}); {
	case err != nil && !taken:
		return RenameRefused, err.Error()
	case err != nil:
		return RenameUnconfirmed, err.Error()
	case !taken:
		return RenameUnsupported, "the session is open without the current plugin of message.ClaudeCompactor"
	}
	var answer struct {
		Outcome RenameOutcome
		Reason  string
	}
	if err := claude.Answer(ctx, dir, session, id, &answer); err != nil {
		return RenameUnconfirmed, "Claude Code renames the session when its turn ends: " + err.Error()
	}
	return answer.Outcome, answer.Reason
}
