package session

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/undervoke/agent-protocol-kit/internal/wire"
)

// antigravity returns the directory that every conversation of agy is under.
func (h Host) antigravity() string {
	return filepath.Join(cmp.Or(h.GeminiDir, filepath.Join(h.env("HOME"), ".gemini")), "antigravity-cli")
}

// connectAntigravity follows the presence lock of a conversation to the agy
// process that holds it, and that process to the AgentAPI address in its
// daemon file.
func connectAntigravity(ctx context.Context, h Host, c *Connection) {
	root := h.antigravity()
	if _, err := os.Stat(filepath.Join(root, "presence", c.ID+".lock")); err != nil {
		c.set(Unknown, "no agy process on this machine opened the conversation")
		return
	}
	holders, err := h.holders(ctx, c.ID+".lock")
	if err != nil {
		c.set(Unknown, "the process that holds the conversation could not be looked up: "+err.Error())
		return
	}
	if len(holders) == 0 {
		c.set(Closed, "no agy process holds the conversation")
		return
	}
	daemons, _ := filepath.Glob(filepath.Join(root, "daemon", "cli_*.json"))
	for _, path := range daemons {
		var daemon struct {
			PID       int
			HTTPPort  int    `json:"httpPort"`
			CSRFToken string `json:"csrfToken"`
			Version   string `json:"lsVersion"`
		}
		if readJSON(path, &daemon) != nil || !slices.ContainsFunc(holders, func(p Process) bool { return p.PID == daemon.PID }) {
			continue
		}
		c.Version = strings.TrimPrefix(daemon.Version, "cli-")
		c.Route = Route{Executable: "agy", Records: filepath.Join(root, "brain", c.ID, ".system_generated", "messages", "*.json"),
			Env: []string{"HOME=" + h.env("HOME"), "ANTIGRAVITY_LS_ADDRESS=localhost:" + strconv.Itoa(daemon.HTTPPort), "ANTIGRAVITY_CSRF_TOKEN=" + daemon.CSRFToken}}
		probe := exec.CommandContext(ctx, "agy", "agentapi", "get-conversation-metadata", c.ID)
		probe.Env = append(os.Environ(), c.Route.Env...)
		if output, err := probe.CombinedOutput(); err != nil {
			c.set(Unknown, "the AgentAPI does not answer: "+strings.TrimSpace(string(output)))
			return
		}
		c.set(Connectable, "")
		return
	}
	c.set(Unknown, "the agy process that holds the conversation published no AgentAPI address; -p sessions and those on Linux do not publish one")
}

func runningAntigravity(ctx context.Context, h Host) ([]Process, error) {
	locks, err := files(filepath.Join(h.antigravity(), "presence"), ".lock")
	if err != nil || len(locks) == 0 {
		return nil, err
	}
	list, err := h.holders(ctx, locks...)
	begin(ctx, list)
	for i, p := range list {
		// Without the index, the process is still listed.
		rows, _ := agyIndex(ctx, filepath.Dir(h.antigravity()), agyFamily, p.ID)
		list[i].Status = agyStatus(rows, p)
	}
	return list, err
}

// agyFamily selects a conversation and its subagents, also nested ones. What a
// subagent asks is only in its own row.
const agyFamily = ` WHERE conversation_id IN (WITH RECURSIVE family(id) AS
	(VALUES (?) UNION SELECT conversation_id FROM conversation_summaries JOIN family ON parent_conversation_id = id) SELECT id FROM family)`

// agyStatus tells what the process does, by the rows of its conversation. A
// killed agy leaves them as they were. The next one that opens the conversation
// resets its row a second later, but never those of the subagents.
func agyStatus(rows []row, p Process) Status {
	own := slices.IndexFunc(rows, func(r row) bool { return r.text("conversation_id") == p.ID })
	if own < 0 || rows[own].text("status") == "" {
		return ""
	}
	waits := func(r row) bool { return r.integer("has_waiting_steps") != 0 }
	left := func(r row) bool {
		changed, _ := r["last_modified_time"].(time.Time)
		return changed.Before(p.Started)
	}
	switch r := rows[own]; {
	case r.text("status") == "CASCADE_RUN_STATUS_IDLE" && r.integer("not_fully_idle") == 0 && !waits(r):
		return Idle
	case slices.ContainsFunc(rows, func(r row) bool { return waits(r) && !left(r) }):
		return Waiting
	case left(r):
		return ""
	}
	return Working
}

// holders returns the processes that have one of the presence locks open. An agy
// that does not get the lock closes the file, and lsof cannot tell a lock from a
// file that something else reads.
func (h Host) holders(ctx context.Context, locks ...string) ([]Process, error) {
	cmd := exec.CommandContext(ctx, "lsof", append([]string{"-w", "-Fpn", "--"}, locks...)...)
	cmd.Dir = filepath.Join(h.antigravity(), "presence")
	output, err := search(cmd)
	if err != nil {
		return nil, err
	}
	var list []Process
	pid := 0
	for line := range strings.Lines(string(output)) {
		field, value := line[0], strings.TrimSpace(line[1:])
		if field == 'p' {
			pid, _ = strconv.Atoi(value)
		} else if id, ok := strings.CutSuffix(filepath.Base(value), ".lock"); ok && field == 'n' {
			list = append(list, Process{Identity: Identity{ID: id}, PID: pid})
		}
	}
	return list, nil
}

// usageAntigravity reads the last answer of the model, which agy stores with its
// own count of the context and with where it compacts.
func usageAntigravity(ctx context.Context, h Host, id string) (r reading, err error) {
	path := filepath.Join(h.antigravity(), "conversations", id+".db")
	db, err := openDatabase(path)
	if errors.Is(err, fs.ErrNotExist) {
		return r, ErrNotFound
	} else if err != nil {
		return r, err
	}
	defer db.Close()
	r = reading{UsedSource: SourceEstimate, StartSource: SourceReported, MeasuredAt: changed(path)}
	last, err := query(ctx, db, "SELECT data FROM gen_metadata ORDER BY idx DESC LIMIT 1")
	if err != nil || len(last) == 0 {
		return r, err
	}
	answer, err := wire.Parse(last[0].blob("data"))
	if err != nil {
		return r, err
	}
	request := answer.Sub(1, 9)
	count := request.Sub(10)
	r.Model, r.CompactsAt = answer.Sub(3).String(28), int(count.Uint(4))
	if r.CompactsAt > 0 {
		r.AutoCompact = AutoCompactOn // no setting turns it off
	}
	// The request names the compaction that its context begins with.
	later, err := query(ctx, db, "SELECT idx FROM steps WHERE step_type = ? AND idx > ? LIMIT 1", agyCheckpoint, int64(request.Uint(1)))
	if len(later) == 0 {
		r.Used = int(count.Uint(1))
	}
	return r, err
}

// renameAntigravity calls a private RPC of the process that has the conversation
// open. Nothing else gives a conversation another title.
func renameAntigravity(ctx context.Context, h Host, id string) (renaming, error) {
	title := func(ctx context.Context) (string, error) {
		rows, err := agyIndex(ctx, filepath.Dir(h.antigravity()), " WHERE conversation_id = ?", id)
		if err != nil {
			return "", err
		} else if len(rows) == 0 {
			return "", ErrNotFound
		}
		return rows[0].text("title"), nil
	}
	if _, err := title(ctx); err != nil {
		return renaming{}, err
	}
	c := Connection{Identity: Identity{ID: id}}
	if connectAntigravity(ctx, h, &c); c.State != Connectable {
		return renaming{}, noRoute("agy renames only a conversation that it has open: " + c.Reason)
	}
	route := map[string]string{}
	for _, variable := range c.Route.Env {
		name, value, _ := strings.Cut(variable, "=")
		route[name] = value
	}
	return renaming{title: title, live: LiveUnknown,
		ask: func(ctx context.Context, title string) (RenameOutcome, string) {
			// Without the merge, the conversation would lose its other annotations,
			// such as that it is pinned.
			body := encode(map[string]any{"cascadeIds": []string{id}, "annotations": map[string]string{"title": title}, "mergeAnnotations": true})
			request, err := http.NewRequestWithContext(ctx, http.MethodPost,
				"http://"+route["ANTIGRAVITY_LS_ADDRESS"]+"/exa.language_server_pb.LanguageServerService/UpdateConversationAnnotations", bytes.NewReader(body))
			if err != nil {
				return RenameRefused, err.Error()
			}
			request.Header.Set("Content-Type", "application/json")
			request.Header.Set("x-codeium-csrf-token", route["ANTIGRAVITY_CSRF_TOKEN"])
			response, err := http.DefaultClient.Do(request)
			if err != nil {
				return RenameUnconfirmed, err.Error()
			}
			defer response.Body.Close()
			outcome, reason := answered(response, RenameUnsupported)
			if outcome == RenameUnsupported {
				reason = "this agy does not take the private request UpdateConversationAnnotations as APK sends it: " + reason
			}
			return outcome, reason
		},
	}, nil
}
