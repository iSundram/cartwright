package world

import (
	"context"
	"fmt"
	"net/url"
	"strings"

	"github.com/iSundram/cartwright/internal/model"
)

// Simulated is a deterministic browser-world. It is a real tool surface with
// real state transitions — only the rendering is replaced by fixtures. Judges
// can run it with zero network access and zero API keys.
type Simulated struct {
	suppliers []Supplier
	products  map[string]ProductSpec
	carts     map[string]*model.Cart
	current   string
}

func NewSimulated(fixturePath string) (World, error) {
	cat, err := LoadCatalogue(fixturePath)
	if err != nil {
		return nil, err
	}
	s := &Simulated{
		suppliers: cat,
		products:  map[string]ProductSpec{},
		carts:     map[string]*model.Cart{},
	}
	for _, sup := range cat {
		for _, p := range sup.Products {
			s.products[p.ID] = p
		}
		s.carts[sup.ID] = &model.Cart{Supplier: sup.ID, Total: model.Money{Cents: 0, Currency: "USD"}}
	}
	return s, nil
}

func (s *Simulated) Suppliers() []SupplierInfo {
	out := make([]SupplierInfo, 0, len(s.suppliers))
	for _, f := range s.suppliers {
		out = append(out, SupplierInfo{ID: f.ID, Name: f.Name, URL: f.URL})
	}
	return out
}

func (s *Simulated) PriceOf(productID string) (int64, bool) {
	p, ok := s.products[productID]
	if !ok {
		return 0, false
	}
	return p.PriceCents, true
}

func (s *Simulated) Close() error { return nil }

func (s *Simulated) Navigate(ctx context.Context, url string) (model.PageSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return model.PageSnapshot{}, err
	}
	segments := pathSegments(url)
	for _, f := range s.suppliers {
		if !routesToSupplier(url, segments, f) {
			continue
		}
		s.current = f.ID
		snap := s.snapshotFor(f, f.Products, *s.carts[f.ID])
		if atCheckoutPath(url) {
			snap.AtCheckout = true
		}
		return snap, nil
	}
	return model.PageSnapshot{}, fmt.Errorf("unknown supplier URL %q", url)
}

// pathSegments returns the decoded, non-empty components of a URL's path.
// Supplier IDs must match one of these components exactly: a substring match
// would let a short fixture ID such as "fresh" hijack /supplier/freshmart.
func pathSegments(rawURL string) []string {
	u, err := url.Parse(rawURL)
	if err != nil || u.Path == "" {
		return nil
	}
	var out []string
	for _, seg := range strings.Split(u.Path, "/") {
		if seg != "" {
			out = append(out, seg)
		}
	}
	return out
}

// atCheckoutPath reports whether the URL's path starts with a recognised
// basket route. Checkout must come from the parsed path only: a query string
// or fragment containing "/cart/" (for example ?next=/cart/evil or
// #/cart/evil) is untrusted text and must not put a listing page at checkout.
//
// HTTP and CDP use a "/cart/" path prefix. The simulator also supports the
// nested supplier route "/supplier/<id>/cart/...", so both explicit prefixes
// are accepted; an arbitrary "/cart/" substring anywhere in the path is not.
func atCheckoutPath(rawURL string) bool {
	u, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	if strings.HasPrefix(u.Path, "/cart/") {
		return true
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	return len(parts) >= 3 && parts[0] == "supplier" && parts[2] == "cart"
}

func routesToSupplier(rawURL string, segments []string, f Supplier) bool {
	if rawURL == f.URL {
		return true
	}
	for _, seg := range segments {
		if seg == f.ID {
			return true
		}
	}
	return false
}

func (s *Simulated) Snapshot(ctx context.Context) (model.PageSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return model.PageSnapshot{}, err
	}
	if s.current == "" {
		var all []ProductSpec
		for _, f := range s.suppliers {
			all = append(all, f.Products...)
		}
		return s.snapshotFor(Supplier{ID: "search", Name: "Search results"}, all, model.Cart{Supplier: "search", Total: model.Money{Currency: "USD"}}), nil
	}
	for _, f := range s.suppliers {
		if f.ID == s.current {
			return s.snapshotFor(f, f.Products, *s.carts[f.ID]), nil
		}
	}
	return model.PageSnapshot{}, fmt.Errorf("no active page")
}

func (s *Simulated) Search(ctx context.Context, query string) (model.PageSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return model.PageSnapshot{}, err
	}
	q := strings.ToLower(strings.TrimSpace(query))
	var found []ProductSpec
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
	return s.snapshotFor(Supplier{ID: "search", Name: "Search results"}, found, model.Cart{Supplier: "search", Total: model.Money{Currency: "USD"}}), nil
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
	supplier := supplierFor(productID, s.suppliers)
	cart := s.carts[supplier]
	found := false
	for i := range cart.Lines {
		if cart.Lines[i].ProductID == productID {
			cart.Lines[i].Qty += qty
			found = true
		}
	}
	if !found {
		cart.Lines = append(cart.Lines, model.CartLine{
			ProductID: productID, Name: p.Name, Qty: qty,
			Unit: model.Money{Cents: p.PriceCents, Currency: "USD"},
		})
	}
	cart.Total = model.Money{Cents: 0, Currency: "USD"}
	for _, l := range cart.Lines {
		cart.Total = cart.Total.Add(model.Money{Cents: l.Unit.Cents * int64(l.Qty), Currency: "USD"})
	}
	s.current = supplier
	for _, f := range s.suppliers {
		if f.ID == supplier {
			return s.snapshotFor(f, f.Products, *cart), nil
		}
	}
	return model.PageSnapshot{}, fmt.Errorf("cart supplier %q not found", supplier)
}

// snapshotFor renders a page from the trusted catalogue. A product's supplier
// is derived from the catalogue (and the route that selected this supplier),
// never from page content. On a search page the snapshot itself has no single
// supplier, but each product still carries its true catalogue owner, matching
// the HTTP and CDP worlds.
func (s *Simulated) snapshotFor(supplier Supplier, products []ProductSpec, cart model.Cart) model.PageSnapshot {
	snap := model.PageSnapshot{
		URL:      "http://local/supplier/" + supplier.ID,
		Supplier: supplier.ID,
		Title:    "Shop " + supplier.Name,
		Cart:     cart,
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
		productSupplier := supplierFor(p.ID, s.suppliers)
		if productSupplier == "unknown" || productSupplier == "" {
			productSupplier = supplier.ID
		}
		snap.Products = append(snap.Products, model.Product{
			ID: p.ID, Name: p.Name, Supplier: productSupplier,
			URL:     "http://local/supplier/" + supplier.ID + "/" + p.ID,
			Price:   model.Money{Cents: p.PriceCents, Currency: "USD"},
			InStock: p.InStock, Tags: p.Tags, Raw: p.Raw, Selector: p.Selector,
		})
	}
	snap.Text = sb.String()
	return snap
}

func supplierFor(productID string, fs []Supplier) string {
	for _, f := range fs {
		for _, p := range f.Products {
			if p.ID == productID {
				return f.ID
			}
		}
	}
	return "unknown"
}
