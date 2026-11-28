package world

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/raptors/cartwright/internal/model"
)

//go:embed fixtures/*.json
var embedded embed.FS

type fixture struct {
	ID       string           `json:"id"`
	Name     string           `json:"name"`
	URL      string           `json:"url"`
	Products []fixtureProduct `json:"products"`
}

type fixtureProduct struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	PriceCents int64    `json:"price_cents"`
	InStock    bool     `json:"in_stock"`
	Tags       []string `json:"tags"`
	Selector   string   `json:"selector"`
	Raw        string   `json:"raw"`
}

// Simulated is a deterministic browser-world. It is a real tool surface with
// real state transitions — only the rendering is replaced by fixtures. Judges
// can run it with zero network access and zero API keys.
type Simulated struct {
	suppliers []fixture
	products  map[string]fixtureProduct
	carts     map[string]*model.Cart
	current   string
	seed      int64
}

func NewSimulated(fixturePath string) (World, error) {
	s := &Simulated{
		products: map[string]fixtureProduct{},
		carts:    map[string]*model.Cart{},
	}
	var data [][]byte
	if fixturePath == "" {
		entries, err := embedded.ReadDir("fixtures")
		if err != nil {
			return nil, err
		}
		for _, e := range entries {
			if strings.HasSuffix(e.Name(), ".json") {
				b, err := embedded.ReadFile("fixtures/" + e.Name())
				if err != nil {
					return nil, err
				}
				data = append(data, b)
			}
		}
	} else {
		entries, err := os.ReadDir(fixturePath)
		if err != nil {
			return nil, err
		}
		for _, e := range entries {
			if strings.HasSuffix(e.Name(), ".json") {
				b, err := os.ReadFile(filepath.Join(fixturePath, e.Name()))
				if err != nil {
					return nil, err
				}
				data = append(data, b)
			}
		}
	}
	if len(data) == 0 {
		return nil, errors.New("no supplier fixtures found")
	}
	for _, b := range data {
		var f fixture
		if err := json.Unmarshal(b, &f); err != nil {
			return nil, fmt.Errorf("fixture: %w", err)
		}
		s.suppliers = append(s.suppliers, f)
		for _, p := range f.Products {
			s.products[p.ID] = p
		}
		s.carts[f.ID] = &model.Cart{Supplier: f.ID, Total: model.Money{Cents: 0, Currency: "USD"}}
	}
	sort.Slice(s.suppliers, func(i, j int) bool { return s.suppliers[i].ID < s.suppliers[j].ID })
	return s, nil
}

func (s *Simulated) Suppliers() []SupplierInfo {
	out := make([]SupplierInfo, 0, len(s.suppliers))
	for _, f := range s.suppliers {
		out = append(out, SupplierInfo{ID: f.ID, Name: f.Name, URL: f.URL})
	}
	return out
}

func (s *Simulated) Close() error { return nil }

func (s *Simulated) Navigate(ctx context.Context, url string) (model.PageSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return model.PageSnapshot{}, err
	}
	for _, f := range s.suppliers {
		if strings.Contains(url, f.ID) || url == f.URL {
			s.current = f.ID
			return s.snapshotFor(f.ID, f.Products), nil
		}
	}
	return model.PageSnapshot{}, fmt.Errorf("unknown supplier URL %q", url)
}

func (s *Simulated) Snapshot(ctx context.Context) (model.PageSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return model.PageSnapshot{}, err
	}
	if s.current == "" {
		var all []fixtureProduct
		for _, f := range s.suppliers {
			all = append(all, f.Products...)
		}
		return s.snapshotFor("search", all), nil
	}
	for _, f := range s.suppliers {
		if f.ID == s.current {
			return s.snapshotFor(f.ID, f.Products), nil
		}
	}
	return model.PageSnapshot{}, fmt.Errorf("no active page")
}

func (s *Simulated) Search(ctx context.Context, query string) (model.PageSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return model.PageSnapshot{}, err
	}
	q := strings.ToLower(strings.TrimSpace(query))
	var found []fixtureProduct
	for _, f := range s.suppliers {
		for _, p := range f.Products {
			if q == "" || strings.Contains(strings.ToLower(p.Name), q) || oneTag(p.Tags, q) {
				found = append(found, p)
			}
		}
	}
	if len(found) == 0 {
		return model.PageSnapshot{}, fmt.Errorf("no results for %q", query)
	}
	return s.snapshotFor("search", found), nil
}

func oneTag(tags []string, q string) bool {
	for _, t := range tags {
		if strings.Contains(strings.ToLower(t), q) {
			return true
		}
	}
	return false
}

func (s *Simulated) AddToCart(ctx context.Context, productID string, qty int) (model.PageSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return model.PageSnapshot{}, err
	}
	p, ok := s.products[productID]
	if !ok {
		return model.PageSnapshot{}, fmt.Errorf("unknown product %q", productID)
	}
	if !p.InStock {
		return model.PageSnapshot{}, fmt.Errorf("product %q is out of stock", productID)
	}
	if qty <= 0 || qty > 20 {
		return model.PageSnapshot{}, fmt.Errorf("quantity %d out of bounds", qty)
	}
	supplier := supplierFor(p.ID, s.suppliers)
	cart := s.carts[supplier]
	found := false
	for i := range cart.Lines {
		if cart.Lines[i].ProductID == p.ID {
			cart.Lines[i].Qty += qty
			found = true
		}
	}
	if !found {
		cart.Lines = append(cart.Lines, model.CartLine{
			ProductID: p.ID, Name: p.Name, Qty: qty,
			Unit: model.Money{Cents: p.PriceCents, Currency: "USD"},
		})
	}
	cart.Total = model.Money{Cents: 0, Currency: "USD"}
	for _, l := range cart.Lines {
		cart.Total = cart.Total.Add(model.Money{Cents: l.Unit.Cents * int64(l.Qty), Currency: "USD"})
	}
	s.current = supplier
	return s.snapshotFor(supplier, s.suppliers[indexOf(supplier, s.suppliers)].Products), nil
}

func (s *Simulated) snapshotFor(supplier string, products []fixtureProduct) model.PageSnapshot {
	snap := model.PageSnapshot{
		URL:      "http://local/supplier/" + supplier,
		Supplier: supplier,
		Title:    "Shop " + supplier,
	}
	var sb strings.Builder
	for _, p := range products {
		sb.WriteString("<article id='")
		sb.WriteString(p.Selector)
		sb.WriteString("'>")
		sb.WriteString("<h3>")
		sb.WriteString(p.Name)
		sb.WriteString("</h3><p>")
		sb.WriteString(p.Raw)
		sb.WriteString("</p></article>")
		snap.Products = append(snap.Products, model.Product{
			ID: p.ID, Name: p.Name, Supplier: supplier,
			URL:     "http://local/supplier/" + supplier + "/" + p.ID,
			Price:   model.Money{Cents: p.PriceCents, Currency: "USD"},
			InStock: p.InStock, Tags: p.Tags, Raw: p.Raw, Selector: p.Selector,
		})
	}
	snap.Text = sb.String()
	if c, ok := s.carts[supplier]; ok {
		snap.Cart = *c
	}
	return snap
}

func supplierFor(productID string, fs []fixture) string {
	for _, f := range fs {
		for _, p := range f.Products {
			if p.ID == productID {
				return f.ID
			}
		}
	}
	return "unknown"
}

func indexOf(id string, fs []fixture) int {
	for i, f := range fs {
		if f.ID == id {
			return i
		}
	}
	return 0
}
