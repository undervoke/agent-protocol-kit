package session

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/undervoke/agent-protocol-kit/internal/jsonrpc"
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

// listGrok asks an agent of Grok Build, whose store has no documented format.
func listGrok(ctx context.Context, dir string, limit int) ([]Saved, error) {
	// The agent would create it.
	if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	// Without --no-leader it would join the daemon that terminals share, or start
	// one.
	cmd := exec.CommandContext(ctx, "grok", "agent", "--no-leader", "stdio")
	cmd.Env = append(os.Environ(), "GROK_HOME="+dir, "GROK_DISABLE_AUTOUPDATER=1")
	client, err := jsonrpc.Start(cmd, "2.0")
	if err != nil {
		return nil, err
	}
	defer client.Close()
	if err := client.Call("initialize", map[string]any{"protocolVersion": 1, "clientCapabilities": map[string]any{}}, &struct{}{}); err != nil {
		return nil, err
	}
	return listACP(client, limit)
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
