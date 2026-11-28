package engine

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/iSundram/cartwright/internal/model"
)

// Checkpoint lets a long run resume after a crash without re-executing
// completed steps. Writes are atomic.
func Checkpoint(path string, s *model.RunState) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func Restore(path string) (*model.RunState, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var s model.RunState
	if err := json.Unmarshal(b, &s); err != nil {
		return nil, err
	}
	if s.Job.ID == "" {
		return nil, fmt.Errorf("invalid checkpoint: missing job id")
	}
	return &s, nil
}
