package session

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/undervoke/agent-protocol-kit/internal/hermes"
)

// connectHermes asks the gateway, which holds the sessions of every client.
func connectHermes(ctx context.Context, h Host, c *Connection) {
	c.Route = Route{Address: h.dir("HERMES_HOME", ".hermes"), Env: []string{"HOME=" + h.env("HOME")}}
	gateway, err := hermes.Dial(ctx, c.Route.Address, c.Route.Env)
	if err != nil {
		c.set(Unknown, err.Error())
		return
	}
	defer gateway.Close()
	c.Version = gateway.Version
	if err := gateway.Listed(ctx, c.ID); err != nil {
		c.set(Unknown, err.Error())
		return
	}
	c.set(Connectable, "")
}

var hermesStatus = map[string]Status{"starting": Working, "working": Working, "waiting": Waiting, "idle": Idle}

// runningHermes lists the sessions that the gateway tells it holds open, for a
// client or for a while after the last one vanished.
func runningHermes(ctx context.Context, h Host) ([]Process, error) {
	gateway, err := hermes.Dial(ctx, h.dir("HERMES_HOME", ".hermes"), []string{"HOME=" + h.env("HOME")})
	if errors.Is(err, hermes.ErrAbsent) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	defer gateway.Close()
	open, err := gateway.Sessions(ctx)
	var list []Process
	for _, s := range open {
		list = append(list, Process{Identity: Identity{ID: s.ID}, PID: gateway.PID, Status: hermesStatus[s.Status]})
	}
	return list, err
}

// usageHermes asks the gateway for the count. Where Hermes compacts it tells only
// as text in the language of the user, so that comes from the settings.
func usageHermes(ctx context.Context, h Host, id string) (r reading, err error) {
	home := h.dir("HERMES_HOME", ".hermes")
	gateway, err := hermes.Dial(ctx, home, []string{"HOME=" + h.env("HOME")})
	if err != nil {
		return r, err
	}
	defer gateway.Close()
	usage, err := gateway.Usage(ctx, id)
	if err != nil {
		return r, err
	}
	r = reading{Model: usage.Model, Used: usage.Used, UsedSource: SourceProvider, Window: usage.Window, MeasuredAt: time.Now()}
	if usage.Source == "local_estimate" {
		r.UsedSource = SourceEstimate
	}
	settings := hermesSettings{}
	settings.Compression.Enabled, settings.Compression.Threshold = true, 0.5
	raw, err := os.ReadFile(filepath.Join(home, "config.yaml"))
	if err == nil {
		err = yaml.Unmarshal(raw, &settings)
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return r, nil // the count holds without the settings
	}
	r.AutoCompact, r.CompactsAt, r.StartSource = automatic(settings.Compression.Enabled), settings.start(usage), SourceDerived
	return r, nil
}

type hermesSettings struct {
	Compression struct {
		Enabled   bool
		Threshold float64            // of the window
		Most      int                `yaml:"threshold_tokens"`
		Models    map[string]float64 `yaml:"model_thresholds"`
	}
	Context struct{ Engine string }
}

// start follows ContextCompressor of Hermes Agent 1.1.0. It is 0 where more than
// the settings decides: another engine, and the models of a Codex subscription,
// for some of which Hermes raises the threshold. It is also 0 without the model,
// which Hermes does not tell with the estimate that a compaction while idle
// leaves.
func (s hermesSettings) start(u hermes.Usage) int {
	engine := strings.ToLower(s.Context.Engine)
	if u.Window == 0 || u.Model == "" || u.Provider == "openai-codex" || engine != "" && engine != "default" && engine != "compressor" {
		return 0
	}
	threshold := s.threshold(u)
	if u.Window < 512000 {
		threshold = max(threshold, 0.75)
	}
	wanted, highest := int(float64(u.Window)*threshold), int(float64(u.Window)*0.85)
	start := wanted
	if wanted < 64000 {
		start = max(wanted, min(64000, highest))
	}
	if start >= u.Window {
		start = highest
	}
	if s.Compression.Most > 0 {
		start = min(start, s.Compression.Most)
	}
	return start
}

// threshold returns the one of the longest key that is part of the name of the
// model. A key can begin with the provider that it is for, which then counts
// more than the same one without.
func (s hermesSettings) threshold(u hermes.Usage) float64 {
	threshold, longest := s.Compression.Threshold, -1
	for key, value := range s.Compression.Models {
		rank := 2 * len(key)
		if provider, part, scoped := strings.Cut(key, ":"); scoped {
			if !strings.EqualFold(strings.TrimSpace(provider), u.Provider) {
				continue
			}
			key, rank = part, 2*len(part)+1
		}
		if strings.Contains(u.Model, key) && rank > longest {
			threshold, longest = value, rank
		}
	}
	return threshold
}

// hermesSessions leaves out what no picker of Hermes shows, such as the runs of
// its subagents, and what a compaction continued in another session.
const hermesSessions = `SELECT id, title, cwd, CAST(1000 * COALESCE(last_activity_at, started_at) AS INTEGER) AS at FROM sessions
	WHERE message_count > 0 AND COALESCE(end_reason, '') != 'compression'
	AND source NOT IN ('subagent', 'cron', 'kanban', 'tool', 'oneshot') ORDER BY at DESC LIMIT ?`

func listHermes(ctx context.Context, dir string, limit int) ([]Saved, error) {
	path := filepath.Join(dir, "state.db")
	db, err := openDatabase(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	defer db.Close()
	rows, err := query(ctx, db, hermesSessions, limit)
	var list []Saved
	for _, r := range rows {
		list = append(list, Saved{Identity: Identity{ID: r.text("id")}, Path: path, Title: r.text("title"), CWD: r.text("cwd"), UpdatedAt: time.UnixMilli(r.integer("at")).UTC()})
	}
	return list, err
}

// renameHermes runs the command of Hermes, which works on open and saved sessions
// and without a gateway. Through the gateway it would have to join the session,
// which opens a saved one and runs hooks, and would learn less about a refusal.
func renameHermes(_ context.Context, h Host, id string) (renaming, error) {
	home := h.dir("HERMES_HOME", ".hermes")
	return renaming{live: LiveShown,
		title: func(ctx context.Context) (string, error) {
			db, err := openDatabase(filepath.Join(home, "state.db"))
			if errors.Is(err, os.ErrNotExist) {
				return "", ErrNotFound
			} else if err != nil {
				return "", err
			}
			defer db.Close()
			// The command also takes the beginning of an ID.
			rows, err := query(ctx, db, "SELECT title FROM sessions WHERE id = ?", id)
			if err != nil {
				return "", err
			} else if len(rows) == 0 {
				return "", ErrNotFound
			}
			return rows[0].text("title"), nil
		},
		ask: func(ctx context.Context, title string) (RenameOutcome, string) {
			cmd := exec.CommandContext(ctx, "hermes", "sessions", "rename", id, "--", title)
			cmd.Env = append(os.Environ(), "HOME="+h.env("HOME"), "HERMES_HOME="+home)
			_, outcome, reason := ran(ctx, cmd)
			return outcome, reason
		},
	}, nil
}
