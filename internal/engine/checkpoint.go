package engine

import (
	"bytes"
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

func numericInt(v any) (int64, bool) {
	switch n := v.(type) {
	case int:
		return int64(n), true
	case int64:
		return n, true
	case float64:
		return int64(n), true
	case json.Number:
		i, err := n.Int64()
		return i, err == nil
	}
	return 0, false
}

func Restore(path string) (*model.RunState, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var s model.RunState
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	if err := dec.Decode(&s); err != nil {
		return nil, err
	}
	if s.Job.ID == "" {
		return nil, fmt.Errorf("invalid checkpoint: missing job id")
	}
	// A checkpoint is trusted input from disk. Validate its write actions
	// before allowing them to drive a resumed world.
	for _, action := range append(append([]model.Action{}, s.Executed...), s.Plan...) {
		if action.Kind != model.ActCartAdd {
			continue
		}
		qty, qtyOK := numericInt(action.Args["qty"])
		unit, unitOK := numericInt(action.Args["unit_cents"])
		if !qtyOK || !unitOK || qty <= 0 || qty > 20 || unit <= 0 {
			return nil, fmt.Errorf("invalid checkpoint: malformed cart_add action")
		}
	}
	return &s, nil
}
