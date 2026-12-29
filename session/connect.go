package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// State separates a session that ended from one whose state APK cannot see.
type State string

const (
	Connectable State = "connectable"
	Closed      State = "closed"
	Unknown     State = "unknown"
)

// Connection is the outcome of looking for a session's route.
type Connection struct {
	Identity
	Surface      Surface      `json:"surface"`
	State        State        `json:"state"`
	Reason       string       `json:"reason,omitempty"`
	Version      string       `json:"version,omitempty"`
	Capabilities Capabilities `json:"capabilities"`
	Route        Route        `json:"-"`
}

// Route is what an adapter needs to reach the session. Secret authorizes input
// into it, so a Connection never encodes its route.
type Route struct {
	Address    string // URL, socket path, host:port, or the home of a Hermes gateway
	Secret     string
	Executable string // harness CLI that carries the request
	Env        []string
	Records    string // glob of the files that record input, which may appear only with the first turn
	Requests   string // directory where the plugin of message.ClaudeCompactor takes requests
}

// connectors find the route into a session of each interactive surface. A
// worker has none: the caller that launched it holds its standard streams.
var connectors = map[Surface]func(context.Context, Host, *Connection){
	OpenCode:       connectOpenCode,
	AntigravityCLI: connectAntigravity,
	ClaudeCode:     connectClaude,
	CodexDesktop:   connectCodex,
	Pi:             connectPi,
	GrokCLI:        connectGrok,
	Hermes:         connectHermes,
}

// Connect finds the route into an interactive session without sending input.
func (h Host) Connect(ctx context.Context, id Identity) (Connection, error) {
	surface, err := id.surface()
	if err != nil {
		return Connection{}, err
	}
	c := Connection{Identity: id, Surface: surface, State: Unknown}
	connectors[surface](ctx, h, &c)
	c.Capabilities, err = c.Surface.Capabilities(c.Version)
	return c, err
}

// surface returns the interactive surface that the session is on.
func (id Identity) surface() (Surface, error) {
	surface := interactive(id.Harness)
	if surface == "" {
		return "", fmt.Errorf("no interactive surface for harness %q", id.Harness)
	}
	// The ID names files in harness state directories, so a separator would
	// read outside them. Delete when no adapter joins it into a path.
	if id.ID == "" || filepath.Base(id.ID) != id.ID || id.ID == ".." || id.ID == "." {
		return "", fmt.Errorf("session ID %q is not a single path segment", id.ID)
	}
	return surface, nil
}

func (c *Connection) set(state State, reason string) {
	c.State, c.Reason = state, reason
}

// dial tells a listening socket from one whose process is gone.
func (c *Connection) dial(ctx context.Context, socket string) {
	conn, err := (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, "unix", socket)
	switch {
	case err == nil:
		conn.Close()
		c.set(Connectable, "")
	case errors.Is(err, syscall.ECONNREFUSED), errors.Is(err, fs.ErrNotExist):
		c.set(Closed, "the session's process no longer listens")
	default:
		c.set(Unknown, err.Error())
	}
}

// files returns the names in a directory that end with the suffix. A directory
// that does not exist yet has none.
func files(dir, suffix string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	var names []string
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), suffix) {
			names = append(names, entry.Name())
		}
	}
	return names, err
}

func readJSON(path string, into any) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, into)
}
