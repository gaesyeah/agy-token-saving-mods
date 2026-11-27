package state

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/local/agy-token-saving-mods/core/internal/paths"
)

const chatTTL = 14 * 24 * time.Hour

var unsafeRe = regexp.MustCompile(`[^a-zA-Z0-9._-]`)

// Store persists a JSON object atomically on disk.
type Store struct {
	filePath string
	mu       sync.Mutex
}

func SafeName(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		s = "default"
	}
	return unsafeRe.ReplaceAllString(s, "_")
}

func OpenModStore(p paths.Paths, modName string) *Store {
	return &Store{filePath: filepath.Join(p.StateDir, SafeName(modName)+".json")}
}

func OpenChatStore(p paths.Paths, modName, conversationID string) *Store {
	chatsDir := filepath.Join(p.StateDir, "chats")
	if rand.Intn(20) == 0 {
		go pruneOldChats(chatsDir)
	}
	if conversationID == "" {
		conversationID = "session"
	}
	return &Store{filePath: filepath.Join(chatsDir, fmt.Sprintf("%s-%s.json", SafeName(modName), SafeName(conversationID)))}
}

func (s *Store) FilePath() string { return s.filePath }

func (s *Store) readAllLocked() map[string]any {
	raw, err := os.ReadFile(s.filePath)
	if err != nil {
		return map[string]any{}
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil || out == nil {
		return map[string]any{}
	}
	return out
}

func (s *Store) writeAllLocked(m map[string]any) error {
	if err := os.MkdirAll(filepath.Dir(s.filePath), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	tmp := fmt.Sprintf("%s.%d.%d.tmp", s.filePath, os.Getpid(), rand.Int63())
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, s.filePath)
}

func (s *Store) All() map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.readAllLocked()
}

func (s *Store) Get(key string) (any, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.readAllLocked()
	v, ok := m[key]
	return v, ok
}

func (s *Store) Set(key string, val any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.readAllLocked()
	if val == nil {
		delete(m, key)
	} else {
		m[key] = val
	}
	return s.writeAllLocked(m)
}

func (s *Store) Patch(patch map[string]any) (map[string]any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.readAllLocked()
	for k, v := range patch {
		if v == nil {
			delete(m, k)
		} else {
			m[k] = v
		}
	}
	if err := s.writeAllLocked(m); err != nil {
		return nil, err
	}
	return m, nil
}

func pruneOldChats(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-chatTTL)
	for _, ent := range entries {
		if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".json") {
			continue
		}
		info, err := ent.Info()
		if err == nil && info.ModTime().Before(cutoff) {
			_ = os.Remove(filepath.Join(dir, ent.Name()))
		}
	}
}
