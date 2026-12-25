package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

type executionMode string

const (
	modeExec     executionMode = "exec"
	modeShellPTY executionMode = "shell-pty"
)

const sessionIDAlphabet = "ABCDEFGHJKMNPRSTUVWXYZ2345689"

type sessionSpec struct {
	Connection connectionSpec `json:"connection"`
	Note       string         `json:"note,omitzero"`
	Mode       executionMode  `json:"mode"`
}

func (spec sessionSpec) validate() error {
	if spec.Mode != modeExec && spec.Mode != modeShellPTY {
		return fmt.Errorf("invalid mode %q; expected exec or shell-pty", spec.Mode)
	}
	if err := spec.Connection.validate(); err != nil {
		return err
	}
	return validatePlatformConnection(spec.Connection)
}

type session struct {
	ID string `json:"id"`
	sessionSpec
	Platform platformSessionState `json:"platform"`
	PID      int                  `json:"pid"`
}

type sessionRegistry struct {
	dir string
}

var errSessionNotFound = errors.New("session not found")

// sessionUnavailableError signals that the session exists but its underlying
// SSH transport is no longer reachable.
type sessionUnavailableError struct {
	message string
}

func (err *sessionUnavailableError) Error() string {
	return err.message
}

func newSessionRegistry() *sessionRegistry {
	return &sessionRegistry{dir: runtimeDirectory()}
}

func (registry *sessionRegistry) create(spec sessionSpec) (*session, error) {
	if err := spec.validate(); err != nil {
		return nil, err
	}
	if err := ensurePrivateDirectory(registry.dir); err != nil {
		return nil, err
	}
	unlock, err := lockRegistry(registry.dir)
	if err != nil {
		return nil, err
	}
	defer unlock()

	live, staleIDs, err := registry.scan()
	if err != nil {
		return nil, err
	}
	for _, id := range staleIDs {
		registry.removeFiles(id)
	}

	if err := checkPendingTarget(spec.Connection, live); err != nil {
		return nil, err
	}
	id := newSessionID(live)
	created := &session{
		ID:          id,
		sessionSpec: spec,
		Platform:    newPlatformSessionState(registry.dir, id),
		PID:         os.Getpid(),
	}
	if err := registry.write(created); err != nil {
		return nil, err
	}
	return created, nil
}

func (registry *sessionRegistry) resolve(id string) (*session, error) {
	id = strings.ToUpper(id)
	notFound := fmt.Errorf("%w: %s", errSessionNotFound, id)
	if !validSessionID(id) {
		return nil, notFound
	}
	if err := validatePrivateDirectory(registry.dir); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, notFound
		}
		return nil, err
	}
	session, err := registry.load(id)
	if err != nil {
		return nil, err
	}
	if session == nil || !processAlive(session.PID) {
		return nil, notFound
	}
	return session, nil
}

func (registry *sessionRegistry) removeFiles(id string) {
	// Keep the ID reserved until its platform resources have been released.
	removePlatformSessionFiles(registry.dir, id)
	_ = os.Remove(registry.statePath(id))
}

func (registry *sessionRegistry) write(session *session) error {
	data, err := json.Marshal(session)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	path := registry.statePath(session.ID)
	temporary := fmt.Sprintf("%s.tmp-%d", path, os.Getpid())
	if err := os.WriteFile(temporary, data, 0o600); err != nil {
		return err
	}
	if err := os.Rename(temporary, path); err != nil {
		_ = os.Remove(temporary)
		return err
	}
	return nil
}

func (registry *sessionRegistry) scan() (live []*session, staleIDs []string, err error) {
	if err := validatePrivateDirectory(registry.dir); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil, nil
		}
		return nil, nil, err
	}
	entries, err := os.ReadDir(registry.dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil, nil
		}
		return nil, nil, err
	}
	live = make([]*session, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		id := strings.TrimSuffix(entry.Name(), ".json")
		if !validSessionID(id) {
			continue
		}
		session, err := registry.load(id)
		if err != nil {
			return nil, nil, err
		}
		if session == nil {
			continue
		}
		if processAlive(session.PID) {
			live = append(live, session)
		} else {
			staleIDs = append(staleIDs, id)
		}
	}
	return live, staleIDs, nil
}

func (registry *sessionRegistry) load(id string) (*session, error) {
	data, err := os.ReadFile(registry.statePath(id))
	if errors.Is(err, os.ErrNotExist) {
		// The owner may have exited after the directory was read.
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var session session
	if err := json.Unmarshal(data, &session); err != nil || session.ID != id {
		return nil, nil
	}
	if err := session.validate(); err != nil {
		return nil, nil
	}
	return &session, nil
}

func (registry *sessionRegistry) list() ([]*session, error) {
	live, _, err := registry.scan()
	return live, err
}

func (registry *sessionRegistry) statePath(id string) string {
	return filepath.Join(registry.dir, id+".json")
}

func validSessionID(id string) bool {
	return len(id) == 4 && strings.Trim(id, sessionIDAlphabet) == ""
}

func newSessionID(sessions []*session) string {
	for {
		var candidate [4]byte
		for index := range candidate {
			candidate[index] = sessionIDAlphabet[rand.N(len(sessionIDAlphabet))]
		}
		id := string(candidate[:])
		if !slices.ContainsFunc(sessions, func(session *session) bool { return session.ID == id }) {
			return id
		}
	}
}
