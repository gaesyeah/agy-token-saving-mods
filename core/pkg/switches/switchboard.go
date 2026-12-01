package switches

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"sync"

	"github.com/local/agy-token-saving-mods/core/pkg/paths"
)

// Switchboard reads and atomically updates ~/.gemini/mods/switches.json.
type Switchboard struct {
	paths paths.Paths
	mu    sync.Mutex
}

func NewSwitchboard(p paths.Paths) *Switchboard {
	return &Switchboard{paths: p}
}

func (s *Switchboard) FilePath() string {
	return s.paths.SwitchesFile()
}

func (s *Switchboard) Read() (map[string]any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.readLocked()
}

func (s *Switchboard) readLocked() (map[string]any, error) {
	raw, err := os.ReadFile(s.FilePath())
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return map[string]any{}, nil
		}
		return nil, err
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	if out == nil {
		return nil, errors.New("switches.json must be a JSON object")
	}
	return out, nil
}

func (s *Switchboard) SafeRead() map[string]any {
	sw, err := s.Read()
	if err != nil {
		return map[string]any{}
	}
	return sw
}

func (s *Switchboard) Write(patch map[string]any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, err := s.readLocked()
	if err != nil {
		return err
	}
	for k, v := range patch {
		if v == nil {
			delete(cur, k)
		} else {
			cur[k] = v
		}
	}
	fp := s.FilePath()
	if err := os.MkdirAll(filepath.Dir(fp), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(cur, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp := fmt.Sprintf("%s.%d.%d.tmp", fp, os.Getpid(), rand.Int64())
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, fp)
}

func IsOff(sw map[string]any, name string) bool {
	v, ok := sw[name]
	if !ok {
		return false
	}
	b, ok := v.(bool)
	return ok && !b
}

func IsHidden(sw map[string]any, name string) bool {
	v, ok := sw[name+":hidden"]
	if !ok {
		return false
	}
	b, ok := v.(bool)
	return ok && b
}
