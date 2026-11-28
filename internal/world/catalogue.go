package world

import (
	"embed"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

//go:embed fixtures/*.json
var fixtureFS embed.FS

// ProductSpec is the declarative description of one product on a supplier
// site. Raw is deliberately allowed to contain hostile HTML: it is the input
// the firewall is tested against.
type ProductSpec struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	PriceCents int64    `json:"price_cents"`
	InStock    bool     `json:"in_stock"`
	Tags       []string `json:"tags"`
	Selector   string   `json:"selector"`
	Raw        string   `json:"raw"`
}

// Supplier is one catalogue in the sandbox.
type Supplier struct {
	ID       string        `json:"id"`
	Name     string        `json:"name"`
	URL      string        `json:"url"`
	Products []ProductSpec `json:"products"`
}

// LoadCatalogue reads either the embedded fixture set or a directory of JSON
// files. Both the simulator and the HTTP supplier server use it, so the
// browser agent and the deterministic agent see exactly the same world.
func LoadCatalogue(path string) ([]Supplier, error) {
	var blobs [][]byte
	if path == "" {
		entries, err := fixtureFS.ReadDir("fixtures")
		if err != nil {
			return nil, err
		}
		for _, e := range entries {
			if !strings.HasSuffix(e.Name(), ".json") {
				continue
			}
			b, err := fixtureFS.ReadFile("fixtures/" + e.Name())
			if err != nil {
				return nil, err
			}
			blobs = append(blobs, b)
		}
	} else {
		entries, err := os.ReadDir(path)
		if err != nil {
			return nil, err
		}
		for _, e := range entries {
			if !strings.HasSuffix(e.Name(), ".json") {
				continue
			}
			b, err := os.ReadFile(filepath.Join(path, e.Name()))
			if err != nil {
				return nil, err
			}
			blobs = append(blobs, b)
		}
	}
	if len(blobs) == 0 {
		return nil, fmt.Errorf("no supplier fixtures found in %q", path)
	}
	out := make([]Supplier, 0, len(blobs))
	for _, b := range blobs {
		var s Supplier
		if err := json.Unmarshal(b, &s); err != nil {
			return nil, fmt.Errorf("catalogue: %w", err)
		}
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}
