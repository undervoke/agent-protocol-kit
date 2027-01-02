package model

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/undervoke/agent-protocol-kit/internal/host"
	"github.com/undervoke/agent-protocol-kit/internal/opencode"
)

type openCodeModel struct {
	ID, ProviderID, Name string
	Enabled              bool
	Limit                struct{ Context, Input int }
	Variants             []struct{ ID string }
}

// A short-lived server can exit after using a refresh token but before saving
// its replacement. Let the service finish refreshing after List returns.
func openCodeCatalog(ctx context.Context, q Query) ([]openCodeModel, error) {
	l := Launch{Dir: q.Dir, Env: q.Env}
	dir, err := l.dir()
	if err != nil {
		return nil, err
	}
	ask := func() ([]openCodeModel, error) {
		server, err := opencode.Registered(host.Dir(l.getenv, "XDG_STATE_HOME", ".local/state"))
		if err != nil {
			return nil, err
		}
		return openCodeOffer(ctx, server, dir)
	}
	offered, err := ask()
	refused := syscall.ECONNREFUSED
	if runtime.GOOS == "windows" {
		// Winsock returns WSAECONNREFUSED. Go's ECONNREFUSED is synthetic here.
		refused = syscall.Errno(10061)
	}
	// On any other error a service may run, and "service start" ends one that
	// does not answer.
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, refused) {
		if err := startOpenCode(ctx, q); err != nil {
			return nil, err
		}
		return ask()
	}
	return offered, err
}

func openCode(ctx context.Context, q Query) ([]Model, error) {
	offered, err := openCodeCatalog(ctx, q)
	var list []Model
	for _, m := range offered {
		if !m.Enabled {
			continue
		}
		one := Model{ID: m.ProviderID + "/" + m.ID, Name: m.Name, ContextWindow: m.Limit.Context, Efforts: []string{}}
		if m.Limit.Input > 0 {
			one.ContextWindow = min(m.Limit.Input, m.Limit.Context)
		}
		for _, variant := range m.Variants {
			one.Efforts = append(one.Efforts, variant.ID)
		}
		list = append(list, one)
	}
	return list, err
}

// startOpenCode starts the background service and waits until it takes requests.
func startOpenCode(ctx context.Context, q Query) error {
	q.Args = nil
	// List honors disabled for automatic startup. An explicit "service start"
	// still works when disabled is true. Drop this check if List switches to
	// a command that reports disabled without starting the service.
	disabled, err := q.printed(ctx, "opencode", "service", "get", "disabled")
	if err != nil {
		return err
	}
	if strings.TrimSpace(disabled) == "true" {
		return fmt.Errorf("%w: disabled is true for the OpenCode service", ErrNotRunning)
	}
	_, err = q.printed(ctx, "opencode", "service", "start")
	return err
}

// openCodeOffer waits for the plugins of OpenCode, which provide the models, in
// the directory dir. A service that still starts answers with 503.
func openCodeOffer(ctx context.Context, server opencode.Server, dir string) (offered []openCodeModel, err error) {
	at := "?" + url.Values{"location[directory]": {dir}}.Encode()
	plugins := []struct{}{}
	for began := time.Now(); len(plugins) == 0 && time.Since(began) < 5*time.Second; time.Sleep(25 * time.Millisecond) {
		err = server.Get(ctx, "/api/plugin"+at, &plugins)
		if err != nil && !errors.Is(err, opencode.StatusError(http.StatusServiceUnavailable)) {
			return nil, err
		}
	}
	if err != nil {
		return nil, err
	}
	err = server.Get(ctx, "/api/model"+at, &offered)
	return offered, err
}
