// Package firewall is the boundary between the outside world and the agents.
// Raw HTML never crosses it.
package firewall

import (
	"github.com/iSundram/cartwright/internal/model"
	"github.com/iSundram/cartwright/internal/taint"
)

// CleanPage applies taint scrubbing to every free-text field of a snapshot.
// Structured fields (prices, stock flags, IDs) are produced by the world's
// parser, not by the page prose, and remain usable.
func CleanPage(raw model.PageSnapshot, source taint.Source) (model.PageSnapshot, []model.Finding) {
	out := raw
	var findings []model.Finding

	checks := []struct {
		where string
		in    string
		set   *string
	}{
		{"page.title", raw.Title, &out.Title},
		{"page.text", raw.Text, &out.Text},
	}

	for i := range raw.Products {
		p := raw.Products[i]
		checks = append(checks,
			struct {
				where string
				in    string
				set   *string
			}{"product." + p.ID + ".name", p.Name, &out.Products[i].Name},
			struct {
				where string
				in    string
				set   *string
			}{"product." + p.ID + ".raw", p.Raw, &out.Products[i].Raw},
		)
	}

	for _, c := range checks {
		if c.in == "" {
			continue
		}
		r := taint.Scrub(c.in, source, c.where)
		*c.set = r.Text
		findings = append(findings, r.Findings...)
		if r.Injected {
			out.Scrubbed++
		}
	}

	// A product whose name carried an instruction is flagged so the critic
	// can refuse to select it even if the price looks attractive.
	for i := range out.Products {
		if out.Products[i].Name == "" {
			out.Products[i].Name = "[redacted product name]"
		}
	}

	return out, findings
}

// CleanJob sanitises natural-language fields from input adapters.
func CleanJob(job model.JobSpec, source taint.Source) (model.JobSpec, []model.Finding) {
	out := job
	var findings []model.Finding
	r := taint.Scrub(job.Preferences, source, "job.preferences")
	out.Preferences = r.Text
	findings = append(findings, r.Findings...)
	for i := range out.Items {
		pr := taint.Scrub(out.Items[i].Name, source, "job.item."+out.Items[i].ID)
		out.Items[i].Name = pr.Text
		findings = append(findings, pr.Findings...)
	}
	return out, findings
}
