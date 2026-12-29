package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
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
