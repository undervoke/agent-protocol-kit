// Package opencode sends requests to an OpenCode server.
package opencode

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
)

type Server struct{ URL, Password, Version string }

// Registered reads the background service that registered itself. state is the
// state directory of the user, as XDG_STATE_HOME names it.
func Registered(state string) (server Server, err error) {
	raw, err := os.ReadFile(filepath.Join(state, "opencode", "service.json"))
	if err == nil {
		err = json.Unmarshal(raw, &server)
	}
	return server, err
}

// StatusError is the status of an answer other than OK.
type StatusError int

func (e StatusError) Error() string { return fmt.Sprintf("%d %s", int(e), http.StatusText(int(e))) }

// Do sends one request. The answer can be that the server refused it.
func (s Server) Do(ctx context.Context, method, path string, body []byte) (*http.Response, error) {
	request, err := http.NewRequestWithContext(ctx, method, s.URL+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Content-Type", "application/json")
	request.SetBasicAuth("opencode", s.Password)
	return http.DefaultClient.Do(request)
}

// Get decodes the data that the server answers with.
func (s Server) Get(ctx context.Context, path string, data any) error {
	response, err := s.Do(ctx, http.MethodGet, path, nil)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("opencode answered %s with %w", path, StatusError(response.StatusCode))
	}
	return json.NewDecoder(response.Body).Decode(&struct{ Data any }{data})
}
