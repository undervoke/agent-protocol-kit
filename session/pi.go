package session

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/undervoke/agent-protocol-kit/internal/host"
)

// PiReceivers is where the receiver extension registers each session it
// serves, under the Pi agent directory.
const PiReceivers = "apk/sessions"

// piReceiver is a registration of the receiver extension in message/pi.ts. Pi
// itself opens no route into a running session.
type piReceiver struct {
	Session, Socket, Version string
	PID                      int
}

// piReceivers reads the registrations whose file name starts with the prefix:
// one for each process that has a session open.
func (h Host) piReceivers(prefix string) ([]piReceiver, error) {
	dir := filepath.Join(h.dir("PI_CODING_AGENT_DIR", ".pi/agent"), filepath.FromSlash(PiReceivers))
	names, err := files(dir, ".json")
	if err != nil {
		return nil, err
	}
	var list []piReceiver
	for _, name := range names {
		if !strings.HasPrefix(name, prefix) {
			continue
		}
		var receiver piReceiver
		if err := readJSON(filepath.Join(dir, name), &receiver); errors.Is(err, fs.ErrNotExist) {
			continue
		} else if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		// Receivers up to v0.5.0 tell the session by the file name alone. Such a
		// one can run beside a later one in the same process.
		if receiver.Session == "" {
			receiver.Session = strings.TrimSuffix(name, ".json")
		}
		list = append(list, receiver)
	}
	return list, nil
}

func connectPi(ctx context.Context, h Host, c *Connection) {
	c.set(Unknown, "the session is not running or did not load the APK receiver extension")
	receivers, err := h.piReceivers(c.ID + ".")
	if err != nil {
		c.set(Unknown, err.Error())
	}
	for _, receiver := range receivers {
		if receiver.Session != c.ID {
			continue
		}
		c.Version, c.Route = receiver.Version, Route{Address: receiver.Socket}
		if c.dial(ctx, receiver.Socket); c.State == Connectable {
			return
		}
	}
}

// runningPi returns the processes whose receiver answers. The registration of a
// killed one stays behind, and another process can have its PID by now.
func runningPi(ctx context.Context, h Host) ([]Process, error) {
	receivers, err := h.piReceivers("")
	if err != nil {
		return nil, err
	}
	var list []Process
	var sockets []string
	for _, receiver := range receivers {
		if host.IsProbe(receiver.Session) {
			continue
		}
		var c Connection
		c.dial(ctx, receiver.Socket)
		if c.State == Unknown {
			return nil, fmt.Errorf("%s: %s", receiver.Session, c.Reason)
		}
		p := Process{Identity: Identity{ID: receiver.Session}, PID: receiver.PID}
		if c.State == Connectable && !slices.Contains(list, p) {
			list, sockets = append(list, p), append(sockets, receiver.Socket)
		}
	}
	// At once, because each one that a user suspended takes the whole time limit.
	var wait sync.WaitGroup
	for i, socket := range sockets {
		wait.Go(func() { list[i].Status = piStatus(ctx, socket) })
	}
	wait.Wait()
	return list, nil
}

// piStatus asks the receiver what its session is doing. An earlier one answers
// without a status.
func piStatus(ctx context.Context, socket string) Status {
	var answer struct{ Status Status }
	askPi(ctx, socket, `{"query":true,"id":""}`, &answer)
	return answer.Status
}

// askPi puts a question to a receiver. It has to be a query for a message,
// because an earlier receiver takes any other request for a message to deliver.
func askPi(ctx context.Context, socket, question string, answer any) error {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", socket)
	if err != nil {
		return err
	}
	defer conn.Close()
	deadline, _ := ctx.Deadline()
	conn.SetDeadline(deadline)
	if _, err := io.WriteString(conn, question+"\n"); err != nil {
		return err
	}
	return json.NewDecoder(conn).Decode(answer)
}

// usagePi asks the receivers that have the session open until one answers.
func usagePi(ctx context.Context, h Host, id string) (reading, error) {
	receivers, err := h.piReceivers(id + ".")
	if err != nil {
		return reading{}, err
	}
	err = missingAdapter("the session is not running or did not load message.PiReceiver")
	for _, receiver := range receivers {
		var answer struct {
			Usage *struct {
				Model                    string
				Used, Window, CompactsAt int
				AutoCompact              bool
			}
			Error string
		}
		if receiver.Session != id {
			continue
		}
		if err = askPi(ctx, receiver.Socket, `{"query":true,"id":"","usage":true}`, &answer); err != nil {
			continue
		}
		switch u := answer.Usage; {
		case u != nil:
			return reading{Model: u.Model, Used: u.Used, UsedSource: SourceProvider, Window: u.Window, CompactsAt: u.CompactsAt, StartSource: SourceReported,
				AutoCompact: automatic(u.AutoCompact), MeasuredAt: time.Now()}, nil
		case answer.Error != "":
			err = errors.New(answer.Error)
		default:
			err = missingAdapter("the installed receiver extension predates context usage; install the current message.PiReceiver")
		}
	}
	return reading{}, err
}

// renamePi asks the receivers of an open session. A session that none has open
// is renamed by a Pi of its own.
func renamePi(ctx context.Context, h Host, id string) (renaming, error) {
	receivers, err := h.piReceivers(id + ".")
	if err != nil {
		return renaming{}, err
	}
	var sockets []string
	for _, receiver := range receivers {
		var c Connection
		if receiver.Session != id {
			continue
		}
		switch c.dial(ctx, receiver.Socket); c.State {
		case Connectable:
			sockets = append(sockets, receiver.Socket)
		case Unknown:
			return renaming{}, noRoute("the receiver of the session does not answer: " + c.Reason)
		}
	}
	store, err := h.Store(Pi)
	if err != nil {
		return renaming{}, err
	}
	if len(sockets) > 0 {
		return renamePiOpen(store.Dir, id, sockets), nil
	}
	return renamePiSaved(ctx, h, store.Dir, id)
}

func renamePiSaved(ctx context.Context, h Host, dir, id string) (renaming, error) {
	saved, err := readPi(ctx, dir, id, "")
	if err != nil {
		return renaming{}, err
	}
	if _, err := os.Stat(saved.CWD); err != nil {
		return renaming{}, noRoute("Pi opens a saved session only in its directory: " + err.Error())
	}
	return renaming{live: LiveUnknown,
		title: func(ctx context.Context) (string, error) {
			t, err := readPi(ctx, dir, id, saved.Path)
			if err != nil {
				return "", err
			}
			return t.Title, nil
		},
		ask: func(ctx context.Context, title string) (RenameOutcome, string) {
			cmd := exec.CommandContext(ctx, "pi", "--mode", "rpc", "--session", saved.Path, "--offline", "--no-approve", "--no-extensions",
				"--no-mcp", "--no-skills", "--no-prompt-templates", "--no-themes", "--no-context-files")
			cmd.Dir = saved.CWD
			cmd.Env = append(os.Environ(), "HOME="+h.env("HOME"), "PI_CODING_AGENT_DIR="+h.dir("PI_CODING_AGENT_DIR", ".pi/agent"))
			cmd.Stdin = bytes.NewReader(append(encode(map[string]string{"type": "set_session_name", "name": title}), '\n'))
			output, outcome, reason := ran(ctx, cmd)
			if outcome == RenameDone && !bytes.Contains(output, []byte(`"command":"set_session_name","success":true`)) {
				return RenameRefused, strings.TrimSpace(string(output))
			}
			return outcome, reason
		},
	}, nil
}

// renamePiOpen asks every process that has the session open, because each keeps
// a title of its own. Pi saves none before the first answer of the model.
func renamePiOpen(dir, id string, sockets []string) renaming {
	var told string
	return renaming{live: LiveShown,
		title: func(ctx context.Context) (string, error) {
			t, err := readPi(ctx, dir, id, "")
			if told != "" || errors.Is(err, ErrNotFound) {
				return told, nil
			} else if err != nil {
				return "", err
			}
			return t.Title, nil
		},
		ask: func(ctx context.Context, title string) (RenameOutcome, string) {
			question := string(encode(map[string]any{"query": true, "id": "", "rename": title}))
			for _, socket := range sockets {
				var answer struct{ Title, Error string }
				switch err := askPi(ctx, socket, question, &answer); {
				case err != nil:
					return RenameUnconfirmed, err.Error()
				case answer.Error != "":
					return RenameRefused, answer.Error
				case answer.Title == "":
					return RenameUnsupported, "the installed receiver extension predates renaming; install the current message.PiReceiver"
				}
				told = answer.Title
			}
			return RenameDone, ""
		},
	}
}
