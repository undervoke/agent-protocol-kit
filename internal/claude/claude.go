// Package claude leaves requests for the plugin in message/claude, which runs in
// a Claude Code session, and works out where Claude Code starts to compact.
package claude

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/undervoke/agent-protocol-kit/internal/host"
)

// takes is how long the plugin has to take a request, which it looks for twice a
// second.
const takes = 5 * time.Second

// Ask leaves a file for the plugin and reports whether a session took it. A
// request that nobody takes is taken back, so the session gets nothing then, nor
// with an error unless it is taken.
func Ask(ctx context.Context, dir, session, id string, request map[string]any) (taken bool, err error) {
	path, err := leave(dir, session+"."+id+".json", request)
	if err != nil {
		return false, err
	}
	waiting, cancel := context.WithTimeout(ctx, takes)
	defer cancel()
	host.PollUntil(waiting, func() bool {
		_, err := os.Stat(path)
		return errors.Is(err, fs.ErrNotExist)
	})
	// Only one side can remove the file, so a removal here means that no
	// session has the request or will get it.
	switch err := os.Remove(path); {
	case err == nil:
		return false, context.Cause(ctx)
	case errors.Is(err, fs.ErrNotExist):
		return true, nil
	default:
		return true, err
	}
}

// Answer waits until the plugin settles a request that it took, for a kind of
// request whose answer is a file.
func Answer(ctx context.Context, dir, session, id string, answer any) error {
	path := filepath.Join(dir, session+"."+id+".answer")
	var raw []byte
	var err error
	if !host.PollUntil(ctx, func() bool {
		raw, err = os.ReadFile(path)
		return !errors.Is(err, fs.ErrNotExist)
	}) {
		return context.Cause(ctx)
	}
	if err != nil {
		return err
	}
	os.Remove(path)
	return json.Unmarshal(raw, answer)
}

// leave writes the file in one step, because the plugin can look at any moment.
func leave(dir, name string, request map[string]any) (path string, err error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	request["until"] = time.Now().Add(takes).UnixMilli()
	raw, err := json.Marshal(request)
	if err != nil {
		return "", err
	}
	path = filepath.Join(dir, name)
	if err := os.WriteFile(path+".new", raw, 0o600); err != nil {
		return "", err
	}
	return path, os.Rename(path+".new", path)
}
