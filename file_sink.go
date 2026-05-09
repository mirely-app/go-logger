package logger

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"go.uber.org/zap/zapcore"
)

const (
	prettyLogExt     = ".log"
	jsonLogExt       = ".jsonl"
	latestPrettyName = "latest.log"
	latestJSONName   = "latest.jsonl"
	sessionLogName   = "sessions.jsonl"
)

type runLogFiles struct {
	prettyWS zapcore.WriteSyncer
	jsonWS   zapcore.WriteSyncer
	closers  []io.Closer
}

type logSessionEvent struct {
	Type       string     `json:"type"`
	ID         string     `json:"id"`
	At         time.Time  `json:"at"`
	StartedAt  time.Time  `json:"started_at,omitempty"`
	EndedAt    *time.Time `json:"ended_at,omitempty"`
	PrettyFile string     `json:"pretty_file,omitempty"`
	JSONFile   string     `json:"json_file,omitempty"`
}

type sessionCloser struct {
	dir  string
	id   string
	once bool
}

// openRunLogFiles creates daily numbered text/json log files and updates latest symlinks.
func openRunLogFiles(logDir string) (*runLogFiles, error) {
	dir, err := filepath.Abs(logDir)
	if err != nil {
		return nil, fmt.Errorf("resolve absolute log path %q: %w", logDir, err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}

	now := time.Now().In(time.Local)
	date := now.Format("2006-01-02")
	runNum, err := nextRunNumber(dir, date)
	if err != nil {
		return nil, err
	}

	prettyName := fmt.Sprintf("%s_(%d)%s", date, runNum, prettyLogExt)
	jsonName := fmt.Sprintf("%s_(%d)%s", date, runNum, jsonLogExt)

	prettyFile, err := openAppendFile(filepath.Join(dir, prettyName))
	if err != nil {
		return nil, err
	}

	jsonFile, err := openAppendFile(filepath.Join(dir, jsonName))
	if err != nil {
		_ = prettyFile.Close()
		return nil, err
	}

	if err := updateLatestLink(dir, latestPrettyName, prettyName); err != nil {
		_ = jsonFile.Close()
		_ = prettyFile.Close()
		return nil, err
	}
	if err := updateLatestLink(dir, latestJSONName, jsonName); err != nil {
		_ = jsonFile.Close()
		_ = prettyFile.Close()
		return nil, err
	}

	sessionID := fmt.Sprintf("%s_%d_%d", date, runNum, now.UnixNano())
	if err := appendSessionEvent(dir, logSessionEvent{
		Type:       "start",
		ID:         sessionID,
		At:         now,
		StartedAt:  now,
		PrettyFile: prettyName,
		JSONFile:   jsonName,
	}); err != nil {
		_ = jsonFile.Close()
		_ = prettyFile.Close()
		return nil, err
	}

	return &runLogFiles{
		prettyWS: zapcore.AddSync(prettyFile),
		jsonWS:   zapcore.AddSync(jsonFile),
		closers:  []io.Closer{prettyFile, jsonFile, &sessionCloser{dir: dir, id: sessionID}},
	}, nil
}

func openAppendFile(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
}

func updateLatestLink(dir, latestName, targetName string) error {
	latestPath := filepath.Join(dir, latestName)
	if err := os.Remove(latestPath); err != nil && !os.IsNotExist(err) {
		return err
	}
	if err := os.Symlink(targetName, latestPath); err == nil {
		return nil
	}
	return os.Link(filepath.Join(dir, targetName), latestPath)
}

func appendSessionEvent(dir string, event logSessionEvent) error {
	f, err := openAppendFile(filepath.Join(dir, sessionLogName))
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()

	enc := json.NewEncoder(f)
	return enc.Encode(event)
}

func (c *sessionCloser) Close() error {
	if c.once {
		return nil
	}
	c.once = true

	now := time.Now().In(time.Local)
	return appendSessionEvent(c.dir, logSessionEvent{
		Type:    "end",
		ID:      c.id,
		At:      now,
		EndedAt: &now,
	})
}

func nextRunNumber(dir, date string) (int, error) {
	prefix := date + "_("
	suffix := ")" + prettyLogExt

	entries, err := os.ReadDir(dir)
	if err != nil {
		return 1, err
	}

	maxRun := 0
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}

		name := entry.Name()
		if !strings.HasPrefix(name, prefix) || !strings.HasSuffix(name, suffix) {
			continue
		}

		rawNum := strings.TrimSuffix(strings.TrimPrefix(name, prefix), suffix)
		n, convErr := strconv.Atoi(rawNum)
		if convErr != nil {
			continue
		}
		if n > maxRun {
			maxRun = n
		}
	}

	return maxRun + 1, nil
}
