package model

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/undervoke/agent-protocol-kit/internal/hermes"
	"github.com/undervoke/agent-protocol-kit/internal/host"
	"github.com/undervoke/agent-protocol-kit/internal/opencode"
	"github.com/undervoke/agent-protocol-kit/session"
)

// Launch is a new session that is to start with a model.
type Launch struct {
	Dir string   // where the session will start, or "" for the current directory
	Env []string // its environment, also when empty, or nil for that of this process
	// Model is the one from List, or has at least its ID. With Efforts, Prepare
	// refuses an effort that is not among them, where the harness would start
	// with another effort or even another model.
	Model Model
	// Provider is for Hermes Agent, and counts more than that of Model. Without
	// either, Hermes Agent finds one with its configuration.
	Provider string
	Effort   string // one of Model.Efforts, or "" for the default
	// Title is for OpenCode and Hermes Agent, where Prepare creates the session.
	// In Hermes Agent no other session can have it.
	Title string
}

// Prepared tells how to start the session.
type Prepared struct {
	Outcome Outcome `json:"outcome"`
	// Reason tells why the outcome is not Ready.
	Reason string `json:"reason,omitempty"`
	// Args are the options to start the harness with, after its subcommand if it
	// has one.
	Args []string `json:"args,omitempty"`
	// SessionID is set when Prepare created the session, which Args then open.
	SessionID string `json:"session_id,omitempty"`
	// Limits are what stays without guarantee.
	Limits []string `json:"limits"`
}

type Outcome string

const (
	Ready Outcome = "ready"
	// Refused means that the harness does not offer the selection. Nothing was
	// created.
	Refused Outcome = "refused"
	// Leftover means that a session without the selection was created, or that
	// one may have been. SessionID tells which, if it is known.
	Leftover Outcome = "leftover"
	// Unsupported means that APK cannot select for the surface.
	Unsupported Outcome = "unsupported"
)

// ErrNotRunning means that the background process that creates the sessions of
// the harness does not run, or takes no requests yet. APK starts it only for
// List on OpenCode.
var ErrNotRunning = errors.New("the background process of the harness is not available")

// launches are by surface, because the ones of a harness can start differently.
var launches = map[session.Surface]func(context.Context, Launch) (Prepared, error){
	session.OpenCode:         openCodeLaunch,
	session.Hermes:           hermesLaunch,
	session.Pi:               piLaunch,
	session.PiRPC:            piLaunch,
	session.ClaudeCode:       claudeLaunch,
	session.ClaudeStreamJSON: claudeLaunch,
	session.AntigravityCLI:   antigravityLaunch,
	session.GrokCLI:          grokLaunch,
}

// Prepare selects the model and the effort that a new session starts with. It
// starts neither the harness nor its background process, and changes no setting.
// OpenCode and Hermes Agent take no options for both, so there it creates the
// session in that process. An error means that nothing was created.
func Prepare(ctx context.Context, surface session.Surface, l Launch) (Prepared, error) {
	capabilities, err := surface.Capabilities("")
	if err != nil {
		return Prepared{}, err
	}
	prepare := launches[surface]
	if prepare == nil {
		return Prepared{Outcome: Unsupported, Reason: capabilities.Find("model_launch", "new_session").Note, Limits: []string{}}, nil
	}
	// A harness takes an empty one for its default, without a word. Delete when
	// callers can no longer pass an ID from a file or a request.
	if l.Model.ID == "" {
		return Prepared{}, errors.New("the launch names no model")
	}
	if l.Provider, err = provider(surface, l.Provider, l.Model); err != nil {
		return Prepared{}, err
	}
	if lacks := lacksEffort(l.Model, l.Effort); lacks != "" {
		return refused("%s", lacks)
	}
	made, err := prepare(ctx, l)
	if made.Outcome == Ready {
		made.Limits = append(made.Limits, "the selection can change in the session")
	}
	return made, err
}

// provider returns the one to use, for a surface that takes one apart from the
// ID of the model.
func provider(surface session.Surface, asked string, m Model) (string, error) {
	asked = cmp.Or(asked, m.Provider)
	// Dropping it could start the model of another provider. Delete when every
	// surface takes one.
	if asked != "" && surface != session.Hermes {
		return "", fmt.Errorf("%s takes no provider apart from the ID of the model", surface)
	}
	return asked, nil
}

// lacksEffort tells that the model does not take the effort, as far as List told.
func lacksEffort(m Model, effort string) string {
	if effort == "" || m.Efforts == nil || slices.Contains(m.Efforts, effort) {
		return ""
	}
	return fmt.Sprintf("%s does not take the effort %s, only %q", m.ID, effort, m.Efforts)
}

func refused(format string, args ...any) (Prepared, error) {
	return Prepared{Outcome: Refused, Reason: fmt.Sprintf(format, args...), Limits: []string{}}, nil
}

func leftover(id, reason string) (Prepared, error) {
	return Prepared{Outcome: Leftover, Reason: reason, SessionID: id, Limits: []string{}}, nil
}

// created is for a session that has the selection, which args open.
func created(id string, args []string, limits ...string) (Prepared, error) {
	return Prepared{Outcome: Ready, Args: args, SessionID: id, Limits: append(limits, "the session stays when it is never opened")}, nil
}

// options passes the selection to a harness that takes options for it. unknown
// tells what the harness does with a model that it does not offer, and lacking
// what it does with an effort that the model lacks.
func (l Launch) options(effort, unknown, lacking string) (Prepared, error) {
	p := Prepared{Outcome: Ready, Args: []string{"--model", l.Model.ID}, Limits: []string{"not checked whether the harness offers the model: " + unknown}}
	if l.Effort == "" {
		return p, nil
	}
	if l.Model.Efforts == nil {
		p.Limits = append(p.Limits, "not checked whether the model takes the effort: "+lacking)
	}
	p.Args = append(p.Args, effort, l.Effort)
	return p, nil
}

func piLaunch(_ context.Context, l Launch) (Prepared, error) {
	return l.options("--thinking", "Pi takes one with a similar ID instead", "Pi takes another one instead, which can be higher")
}

func claudeLaunch(_ context.Context, l Launch) (Prepared, error) {
	// The variable wins over the option. Delete when it no longer does.
	const variable = "CLAUDE_CODE_EFFORT_LEVEL"
	if set := l.getenv(variable); l.Effort != "" && set != "" && set != l.Effort {
		return refused("%s=%s in the environment replaces the effort %s", variable, set, l.Effort)
	}
	return l.options("--effort", "Claude Code asks its provider for any model", "Claude Code lowers it or leaves it out")
}

func antigravityLaunch(_ context.Context, l Launch) (Prepared, error) {
	const instead = "a terminal starts with the default model instead"
	return l.options("--effort", instead, instead)
}

func grokLaunch(_ context.Context, l Launch) (Prepared, error) {
	return l.options("--reasoning-effort", "without a sign-in Grok Build asks for one, and with one this is unknown", "Grok Build leaves it out")
}

func (l Launch) getenv(name string) (value string) {
	for _, entry := range (Query{Env: l.Env}).environment() {
		if key, v, _ := strings.Cut(entry, "="); key == name {
			value = v
		}
	}
	return value
}

// dir returns the directory as the harness will see its own, without links.
func (l Launch) dir() (string, error) {
	dir, err := filepath.Abs(l.Dir)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(dir)
}

func openCodeLaunch(ctx context.Context, l Launch) (Prepared, error) {
	dir, err := l.dir()
	if err != nil {
		return Prepared{}, err
	}
	server, err := opencode.Registered(host.Dir(l.getenv, "XDG_STATE_HOME", ".local/state"))
	if errors.Is(err, os.ErrNotExist) {
		return Prepared{}, fmt.Errorf("%w: no OpenCode service is registered", ErrNotRunning)
	} else if err != nil {
		return Prepared{}, err
	}
	offered, missing, err := openCodeSelection(ctx, server, dir, l)
	if err != nil {
		return Prepared{}, err
	} else if missing != "" {
		return refused("OpenCode offers no %s in %s", missing, dir)
	}
	model := map[string]string{"providerID": offered.ProviderID, "id": offered.ID}
	if l.Effort != "" {
		model["variant"] = l.Effort
	}
	wanted := map[string]any{"location": map[string]string{"directory": dir}, "model": model}
	if l.Title != "" {
		wanted["title"] = l.Title
	}
	return createOpenCode(ctx, server, wanted)
}

func createOpenCode(ctx context.Context, server opencode.Server, wanted map[string]any) (Prepared, error) {
	body, err := json.Marshal(wanted)
	if err != nil {
		return Prepared{}, err
	}
	response, err := server.Do(ctx, http.MethodPost, "/api/session", body)
	if unreachable(err) {
		return Prepared{}, fmt.Errorf("%w: %w", ErrNotRunning, err)
	} else if err != nil {
		return leftover("", err.Error())
	}
	defer response.Body.Close()
	answer, _ := io.ReadAll(response.Body)
	var made struct{ Data struct{ ID string } }
	json.Unmarshal(answer, &made)
	switch reason := fmt.Sprintf("OpenCode answered the creation of a session with %s: %.500s", response.Status, answer); {
	case response.StatusCode >= 400 && response.StatusCode < 500:
		return refused("%s", reason)
	case made.Data.ID == "":
		return leftover("", reason)
	}
	return created(made.Data.ID, []string{"--session", made.Data.ID})
}

// unreachable reports whether a request did not even reach a server.
func unreachable(err error) bool {
	failed, ok := errors.AsType[*net.OpError](err)
	return ok && failed.Op == "dial"
}

// openCodeSelection returns the model as the service offers it, or tells what is
// missing. The service loads the plugins of a directory with the first request
// for it and can answer before they have added their models, so that something is
// missing counts only after a while.
func openCodeSelection(ctx context.Context, server opencode.Server, dir string, l Launch) (found openCodeModel, missing string, err error) {
	for began := time.Now(); ; time.Sleep(100 * time.Millisecond) {
		var offered []openCodeModel
		offered, err = openCodeOffer(ctx, server, dir)
		missing = "model " + l.Model.ID
		for _, m := range offered {
			if !m.Enabled || m.ProviderID+"/"+m.ID != l.Model.ID {
				continue
			}
			found, missing = m, ""
			if l.Effort != "" && !slices.ContainsFunc(m.Variants, func(v struct{ ID string }) bool { return v.ID == l.Effort }) {
				missing = fmt.Sprintf("variant %s of %s", l.Effort, l.Model.ID)
			}
		}
		switch {
		case unreachable(err):
			return found, missing, fmt.Errorf("%w: %w", ErrNotRunning, err)
		case ctx.Err() != nil:
			return found, missing, context.Cause(ctx)
		case err == nil && missing == "", time.Since(began) > 5*time.Second:
			return found, missing, err
		}
	}
}

// hermesLaunch creates the session without a check of the model, because the
// gateway takes more than it lists.
func hermesLaunch(ctx context.Context, l Launch) (Prepared, error) {
	dir, err := l.dir()
	if err != nil {
		return Prepared{}, err
	}
	gateway, err := hermesGateway(ctx, l.Env)
	if err != nil {
		return Prepared{}, err
	}
	defer gateway.Close()
	// The gateway would return the session that has the title, with the model that
	// it has. Delete when it refuses a title that is taken.
	if taken, err := titled(ctx, gateway, l.Title); err != nil {
		return Prepared{}, err
	} else if taken {
		return refused("a session of Hermes Agent already has the title %q", l.Title)
	}
	wanted := map[string]any{"request_id": host.UUID(), "source": "cli", "cwd": dir, "model": l.Model.ID}
	for key, value := range map[string]string{"provider": l.Provider, "reasoning": l.Effort, "title": l.Title} {
		if value != "" {
			wanted[key] = value
		}
	}
	var made hermesSession
	err = gateway.Call(ctx, "session.create", wanted, &made)
	// The gateway gives the title after it created the session, and tells of a
	// conflict with that one too.
	if hermes.Refused(err) && !hermes.Refused(err, "admission_conflict") {
		return refused("%s", err)
	} else if err != nil {
		return leftover("", err.Error())
	} else if reason := made.differs(l.Effort); reason != "" {
		return leftover(made.ID, reason)
	}
	limits := []string{
		"not checked whether the provider has the model: Hermes Agent takes more than it lists",
		"tools run with the environment of the gateway, because the terminal passes on its own only to a session that it creates",
	}
	if l.Effort != "" && l.Model.Efforts == nil {
		limits = append(limits, "not checked whether the model takes the effort")
	}
	if made.Info.Warning != "" {
		limits = append(limits, made.Info.Warning)
	}
	return created(made.ID, []string{"--resume=" + made.ID}, limits...)
}

func titled(ctx context.Context, gateway *hermes.Gateway, title string) (bool, error) {
	if title == "" {
		return false, nil
	}
	var found struct{ Sessions []struct{} }
	err := gateway.Call(ctx, "session.list", map[string]any{"title": title}, &found)
	return len(found.Sessions) > 0, err
}

// hermesSession is a session as the gateway created it.
type hermesSession struct {
	ID   string `json:"stored_session_id"`
	Info struct {
		Model   string
		Warning string                 `json:"config_warning"`
		Effort  string                 `json:"reasoning_effort"`
		Sent    string                 `json:"reasoning_effort_wire"` // to the provider
		Request struct{ Model string } `json:"launch_request"`        // with an alias resolved
	}
}

// differs tells what the gateway replaced of the selection, if anything.
func (s hermesSession) differs(effort string) string {
	switch sent := cmp.Or(s.Info.Sent, s.Info.Effort); {
	case s.ID == "": // the option would start a session with the default model
		return "the Hermes gateway did not tell which session it created"
	case s.Info.Model != s.Info.Request.Model:
		return strings.TrimSpace(fmt.Sprintf("Hermes Agent starts the session with %s. %s", s.Info.Model, s.Info.Warning))
	case effort != "" && sent != effort:
		return fmt.Sprintf("Hermes Agent sends the effort %s for %s", sent, effort)
	}
	return ""
}
