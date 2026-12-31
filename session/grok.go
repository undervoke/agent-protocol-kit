package session

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/undervoke/agent-protocol-kit/internal/jsonrpc"
	"github.com/undervoke/agent-protocol-kit/internal/wire"
)

// connectGrok finds nothing to look for: Grok Build documents no route into a
// session that another process has open, and nothing that tells its end.
func connectGrok(_ context.Context, _ Host, c *Connection) {
	c.set(Unknown, "Grok Build has no public route into an open TUI yet, and does not tell whether a session ended")
}

// runningGrok reads the list in which each terminal of Grok Build enters its
// sessions. A killed one leaves them there, and another process can have its
// PID by now.
func runningGrok(ctx context.Context, h Host) ([]Process, error) {
	var sessions []struct {
		SessionID string `json:"session_id"`
		PID       int
		PIDStart  int64 `json:"pid_start"`
	}
	err := readJSON(filepath.Join(h.dir("GROK_HOME", ".grok"), "active_sessions.json"), &sessions)
	if errors.Is(err, fs.ErrNotExist) || err == nil && len(sessions) == 0 {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	var list []Process
	for _, s := range sessions {
		list = append(list, Process{Identity: Identity{ID: s.SessionID}, PID: s.PID})
	}
	if err := begin(ctx, list); err != nil {
		return nil, err
	}
	var open []Process
	for i, p := range list {
		if startedAt(p, sessions[i].PIDStart) {
			open = append(open, p)
		}
	}
	return open, nil
}

// startedAt compares a process with the start that Grok Build entered for it:
// the starttime of /proc/PID/stat on Linux, and microseconds since 1970 on macOS.
func startedAt(p Process, start int64) bool {
	if runtime.GOOS == "linux" {
		stat, _ := os.ReadFile(fmt.Sprintf("/proc/%d/stat", p.PID))
		// The name of the program is in parentheses and can contain spaces.
		fields := strings.Fields(string(stat[bytes.LastIndexByte(stat, ')')+1:]))
		return len(fields) > 19 && fields[19] == strconv.FormatInt(start, 10)
	}
	// ps tells whole seconds, and no time for a process that ended.
	return time.UnixMicro(start).Sub(p.Started).Abs() < 2*time.Second
}

// usageGrok reads the store of the session, because Grok Build tells its usage
// only to the one status line that a user can have.
func usageGrok(ctx context.Context, h Host, id string) (r reading, err error) {
	home := h.dir("GROK_HOME", ".grok")
	path := filepath.Join(home, "agent-host", "sessions", id, "session.sqlite")
	db, err := openDatabase(path)
	if errors.Is(err, fs.ErrNotExist) {
		return r, ErrNotFound
	} else if err != nil {
		return r, err
	}
	defer db.Close()
	rows, err := query(ctx, db, `SELECT root.value AS root, model.value ->> 'modelId' AS model FROM ItemTable AS manifest
		JOIN cursorDiskKV AS root ON root.key = 'agentKv:blob:' || (manifest.value ->> 'latestRootBlobIdHex')
		LEFT JOIN ItemTable AS model ON model.key = 'agentHost:turnModel'
		WHERE manifest.key = 'agentHost:sessionManifest'`)
	r = reading{AutoCompact: AutoCompactOn, MeasuredAt: changed(path)} // no setting turns it off
	if err != nil || len(rows) == 0 {
		return r, err
	}
	root, err := wire.Parse(rows[0].blob("root"))
	if err != nil {
		return r, err
	}
	count := root.Sub(5)
	r.Model, r.Used, r.Window = rows[0].text("model"), int(count.Uint(1)), int(count.Uint(2))
	r.CompactsAt, r.StartSource = r.Window*grokThreshold(home, r.Model)/100, SourceDerived
	return r, nil
}

// grokThreshold returns the percentage of the window where Grok Build compacts,
// or 0 when the settings cannot be read.
func grokThreshold(home, model string) int {
	type threshold struct {
		Percent *int `toml:"auto_compact_threshold_percent"`
	}
	var settings struct {
		Session threshold
		Model   map[string]threshold
	}
	if _, err := toml.DecodeFile(filepath.Join(home, "config.toml"), &settings); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return 0
	}
	standard := 85
	return *cmp.Or(settings.Model[model].Percent, settings.Session.Percent, &standard)
}

// listGrok asks an agent of Grok Build, whose store has no documented format.
func listGrok(ctx context.Context, dir string, limit int) ([]Saved, error) {
	// The agent would create it.
	if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	client, err := startGrok(ctx, dir)
	if err != nil {
		return nil, err
	}
	defer client.Close()
	return listACP(client, limit)
}

// startGrok starts an agent that has no session open.
func startGrok(ctx context.Context, dir string) (*jsonrpc.Client, error) {
	// Without --no-leader it would join the daemon that terminals share, or start
	// one.
	cmd := exec.CommandContext(ctx, "grok", "agent", "--no-leader", "stdio")
	cmd.Env = append(os.Environ(), "GROK_HOME="+dir, "GROK_DISABLE_AUTOUPDATER=1")
	client, err := jsonrpc.Start(cmd, "2.0")
	if err != nil {
		return nil, err
	}
	if err := client.Call("initialize", map[string]any{"protocolVersion": 1, "clientCapabilities": map[string]any{}}, &struct{}{}); err != nil {
		client.Close()
		return nil, err
	}
	return client, nil
}

func listACP(client *jsonrpc.Client, limit int) (list []Saved, err error) {
	for params := map[string]any{}; ; {
		var page struct {
			Sessions []struct {
				SessionID  string `json:"sessionId"`
				CWD, Title string
				UpdatedAt  time.Time `json:"updatedAt"`
			}
			NextCursor string `json:"nextCursor"`
		}
		if err := client.Call("session/list", params, &page); err != nil {
			return list, err
		}
		for _, s := range page.Sessions {
			if len(list) == limit {
				return list, nil
			}
			list = append(list, Saved{Identity: Identity{ID: s.SessionID}, Title: s.Title, CWD: s.CWD, UpdatedAt: s.UpdatedAt.UTC()})
		}
		if page.NextCursor == "" {
			return list, nil
		}
		params["cursor"] = page.NextCursor
	}
}

// renameGrok calls a private extension of ACP. An agent of its own reaches the
// sessions that others have open too.
func renameGrok(_ context.Context, h Host, id string) (renaming, error) {
	dir := h.dir("GROK_HOME", ".grok")
	return renaming{live: LiveShown,
		title: func(ctx context.Context) (string, error) {
			list, err := listGrok(ctx, dir, -1)
			i := slices.IndexFunc(list, func(s Saved) bool { return s.ID == id })
			if err != nil {
				return "", err
			} else if i < 0 {
				return "", ErrNotFound
			}
			return list[i].Title, nil
		},
		ask: func(ctx context.Context, title string) (RenameOutcome, string) {
			client, err := startGrok(ctx, dir)
			if err != nil {
				return RenameRefused, err.Error()
			}
			defer client.Close()
			err = client.Call("_x.ai/session/rename", map[string]any{"sessionId": id, "title": title}, &struct{}{})
			rejection, rejected := errors.AsType[*jsonrpc.Rejection](err)
			switch {
			case err == nil:
				return RenameDone, ""
			case !rejected:
				return RenameUnconfirmed, err.Error()
			}
			reason := fmt.Sprintf("%s %s", rejection.Message, rejection.Data)
			// Grok Build answers a title that is too long with the same code as
			// parameters that it does not know.
			if strings.Contains(string(rejection.Data), "title too l") {
				return RenameRefused, reason
			}
			return RenameUnsupported, "this Grok Build does not take the private request _x.ai/session/rename as APK sends it: " + reason
		},
	}, nil
}
