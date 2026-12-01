package logx

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/local/agy-token-saving-mods/core/pkg/paths"
)

type Level int

const (
	LevelDebug Level = iota
	LevelInfo
	LevelWarn
	LevelError
)

func ParseLevel(s string) Level {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "debug":
		return LevelDebug
	case "warn", "warning":
		return LevelWarn
	case "error":
		return LevelError
	default:
		return LevelInfo
	}
}

func (l Level) String() string {
	switch l {
	case LevelDebug:
		return "DEBUG"
	case LevelWarn:
		return "WARN"
	case LevelError:
		return "ERROR"
	default:
		return "INFO"
	}
}

// Logger provides structured, rotated file logging and savings ledger persistence.
type Logger interface {
	Log(file string, level Level, msg string)
	Debug(file, msg string)
	Info(file, msg string)
	Warn(file, msg string)
	Error(file, msg string)
	Append(filePath, text string) error
	Ledger(row map[string]any) error
	ReadTail(file string, maxLines int) ([]string, error)
}

// StructuredLogger writes level-filtered, timestamped entries with instance-safe locking and rotation.
type StructuredLogger struct {
	paths     paths.Paths
	minLevel  Level
	maxBytes  int64
	keepBytes int64
	mu        sync.Mutex
}

func NewStructuredLogger(p paths.Paths, levelStr string, maxBytes, keepBytes int64) *StructuredLogger {
	if maxBytes <= 0 {
		maxBytes = 2_000_000
	}
	if keepBytes <= 0 || keepBytes >= maxBytes {
		keepBytes = maxBytes / 2
	}
	return &StructuredLogger{
		paths:     p,
		minLevel:  ParseLevel(levelStr),
		maxBytes:  maxBytes,
		keepBytes: keepBytes,
	}
}

func (l *StructuredLogger) SetMinLevel(lvl Level) {
	l.mu.Lock()
	l.minLevel = lvl
	l.mu.Unlock()
}

func (l *StructuredLogger) Debug(file, msg string) { l.Log(file, LevelDebug, msg) }
func (l *StructuredLogger) Info(file, msg string)  { l.Log(file, LevelInfo, msg) }
func (l *StructuredLogger) Warn(file, msg string)  { l.Log(file, LevelWarn, msg) }
func (l *StructuredLogger) Error(file, msg string) { l.Log(file, LevelError, msg) }

func (l *StructuredLogger) Log(file string, level Level, msg string) {
	l.mu.Lock()
	min := l.minLevel
	l.mu.Unlock()
	if level < min {
		return
	}

	target := l.paths.LogFile(file)
	clean := strings.TrimRight(msg, "\r\n")
	entry := fmt.Sprintf("%s [%s] %s\n", time.Now().UTC().Format(time.RFC3339), level.String(), clean)

	l.mu.Lock()
	defer l.mu.Unlock()
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return
	}
	f, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return
	}
	_, _ = io.WriteString(f, entry)
	st, err := f.Stat()
	_ = f.Close()
	if err != nil || st.Size() <= l.maxBytes {
		return
	}

	l.rotateLocked(target, st.Size())
}

func (l *StructuredLogger) rotateLocked(target string, size int64) {
	rf, err := os.Open(target)
	if err != nil {
		return
	}
	start := size - l.keepBytes
	if start < 0 {
		start = 0
	}
	buf := make([]byte, size-start)
	_, err = rf.ReadAt(buf, start)
	_ = rf.Close()
	if err != nil && err != io.EOF {
		return
	}
	if idx := bytes.IndexByte(buf, '\n'); idx >= 0 {
		buf = buf[idx+1:]
	}
	tmp := fmt.Sprintf("%s.%d.%d.tmp", target, os.Getpid(), rand.Int64())
	if err := os.WriteFile(tmp, buf, 0o644); err == nil {
		_ = os.Rename(tmp, target)
	}
}

func (l *StructuredLogger) Append(filePath, text string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := os.MkdirAll(filepath.Dir(filePath), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(filePath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = io.WriteString(f, text)
	return err
}

func (l *StructuredLogger) Ledger(row map[string]any) error {
	merged := map[string]any{"at": time.Now().UTC().Format(time.RFC3339)}
	for k, v := range row {
		merged[k] = v
	}
	b, err := json.Marshal(merged)
	if err != nil {
		return err
	}
	return l.Append(l.paths.LedgerFile(), string(b)+"\n")
}

func (l *StructuredLogger) ReadTail(file string, maxLines int) ([]string, error) {
	if maxLines <= 0 {
		maxLines = 50
	}
	target := l.paths.LogFile(file)
	raw, err := os.ReadFile(target)
	if err != nil {
		return nil, err
	}
	all := strings.Split(strings.TrimRight(string(raw), "\r\n"), "\n")
	if len(all) == 1 && all[0] == "" {
		return []string{}, nil
	}
	if len(all) > maxLines {
		all = all[len(all)-maxLines:]
	}
	return all, nil
}
