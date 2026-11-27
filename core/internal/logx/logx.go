package logx

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/local/agy-token-saving-mods/core/internal/paths"
)

const (
	MaxLogBytes  = 2_000_000
	KeepLogBytes = 1_000_000
)

var mu sync.Mutex

// Append writes raw text to filePath, creating parent directories.
func Append(filePath string, text string) error {
	mu.Lock()
	defer mu.Unlock()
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

// Log appends a timestamped line to LogsDir/<file> (or absolute path), rotating past 2 MB to ~1 MB. Never fails.
func Log(p paths.Paths, file string, line string) {
	target := file
	if !strings.HasPrefix(file, "/") {
		target = filepath.Join(p.LogsDir, file)
	}
	if !strings.HasSuffix(line, "\n") {
		line += "\n"
	}
	entry := fmt.Sprintf("%s %s", time.Now().UTC().Format(time.RFC3339), line)

	mu.Lock()
	defer mu.Unlock()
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
	if err != nil || st.Size() <= MaxLogBytes {
		return
	}

	rf, err := os.Open(target)
	if err != nil {
		return
	}
	start := st.Size() - KeepLogBytes
	if start < 0 {
		start = 0
	}
	buf := make([]byte, st.Size()-start)
	_, err = rf.ReadAt(buf, start)
	_ = rf.Close()
	if err != nil && err != io.EOF {
		return
	}
	if idx := bytes.IndexByte(buf, '\n'); idx >= 0 {
		buf = buf[idx+1:]
	}
	tmp := fmt.Sprintf("%s.%d.tmp", target, os.Getpid())
	if err := os.WriteFile(tmp, buf, 0o644); err == nil {
		_ = os.Rename(tmp, target)
	}
}

// Ledger appends one JSONL row to savings.jsonl.
func Ledger(p paths.Paths, row map[string]any) {
	merged := map[string]any{"at": time.Now().UTC().Format(time.RFC3339)}
	for k, v := range row {
		merged[k] = v
	}
	b, err := json.Marshal(merged)
	if err != nil {
		return
	}
	_ = Append(filepath.Join(p.LogsDir, "savings.jsonl"), string(b)+"\n")
}
