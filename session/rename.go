package session

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"strings"
	"time"
	"unicode"

	"github.com/undervoke/agent-protocol-kit/internal/host"
)

// Renamed tells what became of one Rename request.
type Renamed struct {
	Surface Surface       `json:"surface"`
	Outcome RenameOutcome `json:"outcome"`
	// Title is the one that the harness has for the session after the request,
	// which can differ from what was asked for, or the first prompt on one line.
	Title string `json:"title,omitempty"`
	// Live is set when the outcome is RenameDone.
	Live LiveTitle `json:"live,omitempty"`
	// Reason tells why the outcome is not RenameDone.
	Reason string `json:"reason,omitempty"`
}

type RenameOutcome string

const (
	RenameDone RenameOutcome = "renamed"
	// RenameRefused means that the harness did not take the title.
	RenameRefused RenameOutcome = "refused"
	// RenameUnsupported means that APK has no route to rename this session as it
	// is, which Reason explains.
	RenameUnsupported RenameOutcome = "unsupported"
	// RenameUnconfirmed means that the harness can have renamed the session, or
	// still do it.
	RenameUnconfirmed RenameOutcome = "unconfirmed"
)

// LiveTitle tells whether every process that has the session open, if one has,
// goes by the new title without opening the session again.
type LiveTitle string

const (
	LiveShown   LiveTitle = "shown" // at the latest when it draws the title next
	LiveUnknown LiveTitle = "unknown"
)

// renaming is how one session gets another title.
type renaming struct {
	// title reads the one that the harness has.
	title func(context.Context) (string, error)
	// ask returns RenameDone when the harness reports success, and else a reason.
	ask  func(ctx context.Context, title string) (RenameOutcome, string)
	live LiveTitle
}

// renamers find how to rename a session of each surface that can.
var renamers = map[Surface]func(ctx context.Context, h Host, id string) (renaming, error){
	OpenCode:       renameOpenCode,
	AntigravityCLI: renameAntigravity,
	ClaudeCode:     renameClaude,
	CodexDesktop:   renameCodex,
	Pi:             renamePi,
	GrokCLI:        renameGrok,
	Hermes:         renameHermes,
}

// noRoute is why APK cannot rename a session as it is.
type noRoute string

func (n noRoute) Error() string { return string(n) }

// Rename gives a session the title that its user would give it, whether it is
// open or saved, also one that a worker saved. It calls no model. The title is
// put on one line without control characters, and has to have something visible.
// Give ctx a deadline: Claude Code renames an open session when its turn ends. An
// error means that nothing was asked.
func (h Host) Rename(ctx context.Context, id Identity, title string) (Renamed, error) {
	title = strings.Join(strings.FieldsFunc(title, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }), " ")
	// OpenCode lets a model write the title when it gets an empty one, and Hermes
	// Agent removes the title. Delete when neither does.
	if !strings.ContainsFunc(title, func(r rune) bool { return unicode.IsGraphic(r) && !unicode.IsSpace(r) }) {
		return Renamed{}, errors.New("the title is blank")
	}
	if id.Harness == CursorSDK.Harness() {
		capabilities, err := CursorSDK.Capabilities("")
		return Renamed{Surface: CursorSDK, Outcome: RenameUnsupported, Reason: capabilities.Find("session_rename", "saved").Note}, err
	}
	surface, err := id.surface()
	if err != nil {
		return Renamed{}, err
	}
	r, err := renamers[surface](ctx, h, id.ID)
	if missing, ok := errors.AsType[noRoute](err); ok {
		return Renamed{Surface: surface, Outcome: RenameUnsupported, Reason: string(missing)}, nil
	}
	var before string
	if err == nil {
		before, err = r.title(ctx)
	}
	if err == nil && ctx.Err() != nil {
		err = context.Cause(ctx)
	}
	if err != nil {
		return Renamed{}, fmt.Errorf("rename %s %s: %w", id.Harness, id.ID, err)
	}
	got := r.settle(ctx, before, title)
	got.Surface = surface
	return got, nil
}

// settle asks for the title, and goes by what the harness has afterwards: a
// harness can report success for a request of which it ignored a part.
func (r renaming) settle(ctx context.Context, before, title string) Renamed {
	got := Renamed{Title: before}
	got.Outcome, got.Reason = r.ask(ctx, title)
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	var err error
	host.PollUntil(ctx, func() bool {
		var now string
		if now, err = r.title(ctx); err == nil {
			got.Title = now
		}
		return err != nil || got.Title == title || got.Title != before || got.Outcome != RenameDone
	})
	switch {
	case got.Outcome == RenameDone && (got.Title == title || got.Title != before),
		got.Outcome == RenameUnconfirmed && got.Title == title && before != title:
		got.Outcome, got.Live, got.Reason = RenameDone, r.live, ""
	case got.Outcome == RenameDone && err != nil:
		got.Outcome, got.Reason = RenameUnconfirmed, err.Error()
	case got.Outcome == RenameDone:
		got.Outcome, got.Reason = RenameUnconfirmed, "the harness reported success, but still has the earlier title"
	}
	if got.Outcome != RenameDone {
		got.Title = oneLine(got.Title)
	}
	return got
}

// answered tells what a request over HTTP came to, where denied is the outcome
// when the server did not do it.
func answered(response *http.Response, denied RenameOutcome) (RenameOutcome, string) {
	body, _ := io.ReadAll(io.LimitReader(response.Body, 1<<10))
	reason := response.Status + " " + strings.TrimSpace(string(body))
	switch {
	case response.StatusCode < 300:
		return RenameDone, ""
	case response.StatusCode < 500 || response.StatusCode == http.StatusNotImplemented:
		return denied, reason
	}
	return RenameUnconfirmed, reason
}

// ran tells what a command that renames a session came to.
func ran(ctx context.Context, cmd *exec.Cmd) (output []byte, outcome RenameOutcome, reason string) {
	// A launcher script that is killed leaves the real command running, which
	// keeps the output open.
	cmd.WaitDelay = 100 * time.Millisecond
	output, err := cmd.CombinedOutput()
	switch {
	case err == nil:
		return output, RenameDone, ""
	case ctx.Err() != nil:
		return output, RenameUnconfirmed, context.Cause(ctx).Error()
	}
	return output, RenameRefused, fmt.Sprintf("%s: %v: %s", cmd.Args[0], err, strings.TrimSpace(string(output)))
}
