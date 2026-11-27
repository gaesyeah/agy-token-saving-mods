package switches

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/local/agy-token-saving-mods/core/internal/paths"
)

func FilePath(p paths.Paths) string {
	return filepath.Join(p.ModsDir, "switches.json")
}

// Read returns switches.json, or an empty map when absent. Returns an error if unreadable or invalid JSON.
func Read(p paths.Paths) (map[string]any, error) {
	raw, err := os.ReadFile(FilePath(p))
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

// SafeRead returns switches.json or an empty map on any failure.
func SafeRead(p paths.Paths) map[string]any {
	sw, err := Read(p)
	if err != nil {
		return map[string]any{}
	}
	return sw
}

// Write atomically merges keys into switches.json; nil values remove keys.
func Write(p paths.Paths, patch map[string]any) error {
	cur, err := Read(p)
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
	fp := FilePath(p)
	if err := os.MkdirAll(filepath.Dir(fp), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(cur, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp := fmt.Sprintf("%s.%d.tmp", fp, os.Getpid())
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
