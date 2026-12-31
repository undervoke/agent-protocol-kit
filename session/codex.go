package session

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/undervoke/agent-protocol-kit/internal/codex"
	"github.com/undervoke/agent-protocol-kit/internal/jsonrpc"
)

// connectCodex checks the thread through a separate App Server on the same
// CODEX_HOME. Whether Desktop has the thread open is not visible from there.
func connectCodex(ctx context.Context, h Host, c *Connection) {
	c.ID = strings.ToLower(c.ID)
	if _, err := os.Stat(codex.Executable); err != nil {
		c.set(Unknown, "Codex Desktop is not installed at "+codex.Desktop)
		return
	}
	c.Route = Route{Executable: codex.Executable, Env: []string{"CODEX_HOME=" + h.dir("CODEX_HOME", ".codex")}}
	client, err := codex.Start(ctx, c.Route.Executable, c.Route.Env)
	if err != nil {
		c.set(Unknown, err.Error())
		return
	}
	defer client.Close()
	c.Version = client.Version
	var thread struct{}
	if err := client.Call("thread/read", map[string]any{"threadId": c.ID}, &thread); err != nil {
		c.set(Unknown, err.Error())
		return
	}
	c.set(Connectable, "")
}

// renameCodex asks a separate App Server for each step, whose process does not
// outlive the request.
func renameCodex(ctx context.Context, h Host, id string) (renaming, error) {
	if _, err := os.Stat(codex.Executable); err != nil {
		return renaming{}, noRoute("Codex Desktop is not installed at " + codex.Desktop)
	}
	call := func(ctx context.Context, method string, params, result any) error {
		client, err := codex.Start(ctx, codex.Executable, []string{"CODEX_HOME=" + h.dir("CODEX_HOME", ".codex")})
		if err != nil {
			return err
		}
		defer client.Close()
		return client.Call(method, params, result)
	}
	id = strings.ToLower(id)
	return renaming{live: LiveUnknown,
		title: func(ctx context.Context) (string, error) {
			var read struct{ Thread struct{ Name string } }
			err := call(ctx, "thread/read", map[string]any{"threadId": id}, &read)
			if errors.Is(err, jsonrpc.ErrRejected) {
				err = fmt.Errorf("%w: %w", ErrNotFound, err)
			}
			return read.Thread.Name, err
		},
		ask: func(ctx context.Context, title string) (RenameOutcome, string) {
			err := call(ctx, "thread/name/set", map[string]any{"threadId": id, "name": title}, &struct{}{})
			switch {
			case errors.Is(err, jsonrpc.ErrRejected):
				return RenameRefused, err.Error()
			case err != nil:
				return RenameUnconfirmed, err.Error()
			}
			return RenameDone, ""
		},
	}, nil
}
