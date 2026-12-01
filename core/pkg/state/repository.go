package state

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/local/agy-token-saving-mods/core/pkg/paths"
)

const chatTTL = 14 * 24 * time.Hour

var unsafeRe = regexp.MustCompile(`[^a-zA-Z0-9._-]`)

// Store persists a JSON map atomically behind its own mutex.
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
	tmp := fmt.Sprintf("%s.%d.%d.tmp", s.filePath, os.Getpid(), rand.Int64())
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

// Repository manages per-mod, per-chat, and bypass state stores safely.
type Repository struct {
	paths  paths.Paths
	mu     sync.Mutex
	stores map[string]*Store
}

func NewRepository(p paths.Paths) *Repository {
	return &Repository{
		paths:  p,
		stores: map[string]*Store{},
	}
}

func (r *Repository) openLocked(filePath string) *Store {
	if st, ok := r.stores[filePath]; ok {
		return st
	}
	st := &Store{filePath: filePath}
	r.stores[filePath] = st
	return st
}

func (r *Repository) ModStore(modName string) *Store {
	fp := filepath.Join(r.paths.StateDir, SafeName(modName)+".json")
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.openLocked(fp)
}

func (r *Repository) ChatStore(modName, conversationID string) *Store {
	chatsDir := filepath.Join(r.paths.StateDir, "chats")
	if rand.IntN(20) == 0 {
		go pruneOldChats(chatsDir)
	}
	if conversationID == "" {
		conversationID = "session"
	}
	fp := filepath.Join(chatsDir, fmt.Sprintf("%s-%s.json", SafeName(modName), SafeName(conversationID)))
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.openLocked(fp)
}

func (r *Repository) BypassPath(modName, conversationID string) string {
	if modName == "" {
		modName = "mods-core"
	}
	if conversationID == "" {
		conversationID = "session"
	}
	return filepath.Join(r.paths.StateDir, "chats", fmt.Sprintf("%s-%s.bypass.json", SafeName(modName), SafeName(conversationID)))
}

func (r *Repository) SetBypass(modName, conversationID, hash string, didSwitch bool) error {
	fp := r.BypassPath(modName, conversationID)
	if err := os.MkdirAll(filepath.Dir(fp), 0o755); err != nil {
		return err
	}
	b, err := json.Marshal(map[string]any{
		"hash":      hash,
		"didSwitch": didSwitch,
		"at":        time.Now().UnixMilli(),
	})
	if err != nil {
		return err
	}
	tmp := fmt.Sprintf("%s.%d.%d.tmp", fp, os.Getpid(), rand.Int64())
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, fp)
}

func (r *Repository) ConsumeBypass(modName, conversationID, promptHash string) (bool, bool) {
	fp := r.BypassPath(modName, conversationID)
	raw, err := os.ReadFile(fp)
	if err != nil {
		return false, false
	}
	_ = os.Remove(fp)
	var data struct {
		Hash      string `json:"hash"`
		DidSwitch bool   `json:"didSwitch"`
		At        int64  `json:"at"`
	}
	if json.Unmarshal(raw, &data) != nil {
		return false, false
	}
	if data.Hash == promptHash && time.Now().UnixMilli()-data.At < 120_000 {
		return true, data.DidSwitch
	}
	return false, false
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
