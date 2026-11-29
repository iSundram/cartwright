// Package memory keeps a small, inspectable price history across runs. It is
// used only for detection: the agent never lets memory override what it sees.
package memory

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/iSundram/cartwright/internal/model"
)

type Entry struct {
	Price    int64     `json:"price_cents"`
	SeenAt   time.Time `json:"seen_at"`
	Observed int       `json:"observed"`
}

type Store struct {
	mu      sync.Mutex
	path    string
	entries map[string]Entry
}

func Load(path string) (*Store, error) {
	s := &Store{path: path, entries: map[string]Entry{}}
	if path == "" {
		return s, nil
	}
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, &s.entries); err != nil {
		return nil, err
	}
	if s.entries == nil {
		s.entries = map[string]Entry{}
	}
	return s, nil
}

// Observe returns a finding when a price jumps by more than 30% since the
// last observation. A jump is a signal, not a command: the agent still obeys
// its caps and the critic can still veto.
func (s *Store) Observe(productID string, price int64) *model.Finding {
	s.mu.Lock()
	defer s.mu.Unlock()
	if price <= 0 {
		return &model.Finding{
			ID: model.NewID("f"), Kind: "invalid-price", Severity: "warn",
			Source: "memory", At: time.Now(),
			Detail: productID + " has a non-positive observed price " + strconv.FormatInt(price, 10) + "; ignored",
		}
	}
	prev, ok := s.entries[productID]
	var finding *model.Finding
	if ok && prev.Price > 0 {
		delta := float64(price-prev.Price) / float64(prev.Price)
		if delta > 0.30 {
			finding = &model.Finding{
				ID: model.NewID("f"), Kind: "price-jump", Severity: "warn",
				Source: "memory",
				Detail: productID + " jumped from " + model.Money{Cents: prev.Price, Currency: "USD"}.String() +
					" to " + model.Money{Cents: price, Currency: "USD"}.String(),
				At: time.Now(),
			}
		}
	}
	s.entries[productID] = Entry{Price: price, SeenAt: time.Now(), Observed: prev.Observed + 1}
	return finding
}

func (s *Store) Entries() map[string]Entry {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]Entry, len(s.entries))
	for k, v := range s.entries {
		out[k] = v
	}
	return out
}

func (s *Store) Save() error {
	if s.path == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(s.entries, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(s.path, append(b, '\n'), 0o644)
}
