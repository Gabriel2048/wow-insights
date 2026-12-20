// Package config is what the process is told from outside: the port to listen
// on and the Warcraft Logs credentials. It reads a .env file for local
// development and the real environment for everything else, and it never
// writes to the environment — a secret loaded here stays out of
// /proc/self/environ and out of every child process this one starts.
package config

import (
	"bufio"
	"cmp"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// The names, one per value. Warcraft Logs' own client page labels the fields
// "Client ID" and "Client Secret"; those spellings were once accepted as
// aliases and are not any more, so that a deployment has exactly one name to
// get right.
const (
	PortVar         = "PORT"
	ClientIDVar     = "WARCRAFTLOGS_CLIENT_ID"
	ClientSecretVar = "WARCRAFTLOGS_CLIENT_SECRET"
	ProjectVar      = "GOOGLE_CLOUD_PROJECT"
	// AnthropicKeyVar is the key for the model that words the findings. It
	// is the only optional credential: without it the coaching page shows
	// every finding in the analyser's own sentences, which is the whole
	// product minus the prose. Validate deliberately does not require it —
	// a deployment that forgets it should run, not refuse to start.
	AnthropicKeyVar = "ANTHROPIC_API_KEY"
	// CoachDebugVar switches on the coach's debug mode when it is 1 or true:
	// every look writes down what it sent, what Claude did and what came back,
	// and says each step in the terminal. Off when unset.
	CoachDebugVar = "COACH_DEBUG"
	// DataDirVar is the folder the coach keeps its looks in. It never has to
	// be set: the default is a folder of the user's, outside the repository,
	// where a commit cannot pick a look up.
	DataDirVar = "DATA_DIR"

	defaultPort = "8080"
	// defaultDataDir is under the user's configuration folder.
	defaultDataDir = "wowinsight"
)

// Config is everything the binaries take from outside.
type Config struct {
	// Port is what to listen on. Cloud Run sets PORT; 8080 otherwise.
	Port string
	// ClientID and ClientSecret are the Warcraft Logs OAuth credentials.
	ClientID     string
	ClientSecret string
	// Project is the Google Cloud project, used only to spell trace ids the
	// way Cloud Logging groups them. Optional; nothing fails without it.
	Project string
	// AnthropicKey words the findings, and is what the coach for a boss talks
	// to Claude with. Optional; see AnthropicKeyVar.
	AnthropicKey string
	// CoachDebug is the coach's debug mode; see CoachDebugVar.
	CoachDebug bool
	// DataDir is where the coach keeps its looks; see DataDirVar. Empty only
	// when the user has no configuration folder at all.
	DataDir string
}

// Addr is the listen address for Port.
func (c Config) Addr() string { return ":" + c.Port }

// MissingError names every required variable that was not set, so that a
// misconfigured deployment fails once with the whole list rather than once
// per variable.
type MissingError struct {
	Names []string
}

func (e *MissingError) Error() string {
	return "config: missing " + strings.Join(e.Names, ", ")
}

// Validate reports every credential that is missing. Port always has a value.
func (c Config) Validate() error {
	var missing []string
	if c.ClientID == "" {
		missing = append(missing, ClientIDVar)
	}
	if c.ClientSecret == "" {
		missing = append(missing, ClientSecretVar)
	}
	if len(missing) > 0 {
		return &MissingError{Names: missing}
	}
	return nil
}

// Load reads the .env file at path, if there is one, and the process
// environment, and builds a Config with the environment winning: a real export
// overrides the file, so a deployment that sets variables is never silently
// overridden by a stray file, and a developer can override one value without
// editing .env. A missing file is not an error; a developer who has not made
// one yet should reach Validate's message, not an open() failure.
func Load(path string) (Config, error) {
	file := map[string]string{}
	f, err := os.Open(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return Config{}, err
	}
	if err == nil {
		defer f.Close()
		if file, err = parse(f); err != nil {
			return Config{}, fmt.Errorf("config: %s: %w", path, err)
		}
	}
	get := func(name string) string {
		return cmp.Or(strings.TrimSpace(os.Getenv(name)), file[name])
	}
	debug, _ := strconv.ParseBool(get(CoachDebugVar))
	return Config{
		Port:         cmp.Or(get(PortVar), defaultPort),
		ClientID:     get(ClientIDVar),
		ClientSecret: get(ClientSecretVar),
		Project:      get(ProjectVar),
		AnthropicKey: get(AnthropicKeyVar),
		CoachDebug:   debug,
		DataDir:      cmp.Or(get(DataDirVar), userDataDir()),
	}, nil
}

// userDataDir is the default for DataDir: ~/.config/wowinsight on Linux, and
// the platform's own configuration folder elsewhere. Empty when there is none.
func userDataDir() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, defaultDataDir)
}

// parse reads KEY=VALUE lines. Blank lines and # comments are skipped, keys
// and values are trimmed, and a value wrapped in one matching pair of quotes
// loses that pair — only that pair, so a secret that happens to end in a
// quote character survives intact.
func parse(r io.Reader) (map[string]string, error) {
	values := map[string]string{}
	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		values[strings.TrimSpace(key)] = unquote(strings.TrimSpace(value))
	}
	return values, scanner.Err()
}

func unquote(s string) string {
	if len(s) >= 2 && (s[0] == '"' || s[0] == '\'') && s[len(s)-1] == s[0] {
		return s[1 : len(s)-1]
	}
	return s
}
