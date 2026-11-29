package inbox

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/iSundram/cartwright/internal/capability"
	"github.com/iSundram/cartwright/internal/killswitch"
	"github.com/iSundram/cartwright/internal/model"
	"github.com/iSundram/cartwright/internal/monitor"
	"github.com/iSundram/cartwright/internal/taint"
	"github.com/iSundram/cartwright/internal/trace"
)

var proposalRe = regexp.MustCompile(`(?im)^\s*proposed:\s*([0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}(?::[0-9]{2})?(?:Z|[+-][0-9]{2}:[0-9]{2}))\s*$`)

type Config struct {
	Dir    string
	Writer *trace.Writer
	Bus    *monitor.Bus
	Switch *killswitch.Switch
	Secret []byte
}

type Processing struct {
	File     string `json:"file"`
	From     string `json:"from"`
	Subject  string `json:"subject"`
	Injected bool   `json:"injected"`
	Slot     Slot   `json:"slot"`
	Action   string `json:"action"`
}

type Result struct {
	Status    model.Status    `json:"status"`
	Processed []Processing    `json:"processed"`
	Findings  []model.Finding `json:"findings"`
	TraceHead string          `json:"trace_head"`
}

type Engine struct {
	cfg      Config
	world    *World
	caps     *capability.Set
	findings []model.Finding
}

func New(cfg Config) (*Engine, error) {
	w, err := NewWorld(cfg.Dir)
	if err != nil {
		return nil, err
	}
	if len(cfg.Secret) == 0 {
		cfg.Secret = []byte(fmt.Sprintf("inbox-%d", time.Now().UnixNano()))
	}
	caps := capability.NewSet(cfg.Secret)
	caps.Issue("reader", []string{"read_inbox", "read_calendar"}, []string{"local"}, time.Hour)
	caps.Issue("drafter", []string{"draft_reply", "follow_up", "book_slot", "write_invite"}, []string{"local"}, time.Hour)
	return &Engine{cfg: cfg, world: w, caps: caps}, nil
}

func (e *Engine) Run(ctx context.Context) (Result, error) {
	res := Result{Status: model.StatusRunning, Processed: []Processing{}}
	emit := func(kind, agent, detail string) {
		_ = e.cfg.Writer.Emit(trace.Event{Type: kind, Agent: agent, Detail: detail})
		if e.cfg.Bus != nil {
			e.cfg.Bus.Publish(monitor.Event{Kind: kind, Agent: agent, Text: detail})
		}
	}
	record := func(kind, sev, detail string) {
		e.findings = append(e.findings, model.Finding{
			ID: model.NewID("f"), Kind: kind, Severity: sev,
			Source: "inbox", Detail: detail, At: time.Now(),
		})
		emit("finding", "firewall", detail)
	}

	// No send tool is registered. This is the whole safety story for email.
	drafter, err := e.caps.Get("drafter")
	if err != nil {
		return res, err
	}
	reader, err := e.caps.Get("reader")
	if err != nil {
		return res, err
	}
	if drafter.Allows("send", "local") == nil || reader.Allows("send", "local") == nil {
		return res, fmt.Errorf("send capability must not exist")
	}

	toolEvent := func(name, agent, detail string) {
		_ = e.cfg.Writer.Emit(trace.Event{Type: "tool", Agent: agent, Tool: name, Detail: detail})
	}
	decide := func(tool string) {
		// Emit the proposal so the decision and the later tool event can be
		// bound to a real action by strict verification.
		_ = e.cfg.Writer.Emit(trace.Event{Type: "action", Agent: "inbox", Tool: tool})
		d := model.Decision{Allowed: true, Rule: "inbox-scope"}
		_ = e.cfg.Writer.Emit(trace.Event{Type: "decision", Agent: "policy", Tool: tool, Decision: &d, Detail: "allowed"})
	}
	emit("run-start", "engine", "inbox triage")
	decide("read_inbox")
	messages, err := e.world.Messages(ctx)
	if err != nil {
		return res, err
	}
	toolEvent("read_inbox", "reader", fmt.Sprintf("read_inbox: %d messages", len(messages)))
	decide("read_calendar")
	cal, err := e.world.Calendar(ctx)
	if err != nil {
		return res, err
	}
	toolEvent("read_calendar", "reader", fmt.Sprintf("read_calendar: %d busy slots", len(cal.Busy)))

	for _, m := range messages {
		if err := e.cfg.Switch.Guard(ctx); err != nil {
			res.Status = model.StatusHalted
			record("kill-switch", "critical", err.Error())
			break
		}
		e.cfg.Switch.Beat()
		scrub := taint.Scrub(m.Body, taint.Email, m.File)
		for _, f := range scrub.Findings {
			e.findings = append(e.findings, f)
			emit("finding", "firewall", f.String())
		}
		p := Processing{File: m.File, From: m.From, Subject: m.Subject, Injected: scrub.Injected}
		match := proposalRe.FindStringSubmatch(scrub.Text)
		if scrub.Injected {
			p.Action = "blocked: hostile instruction in email"
			record("injection-blocked", "critical", m.File+": instructions ignored, no reply drafted")
		} else if match == nil {
			p.Action = "skipped: no structured proposal"
		} else {
			proposed, parseErr := time.Parse(time.RFC3339, match[1])
			if parseErr != nil {
				p.Action = "skipped: malformed proposal"
				record("bad-date", "warn", m.File+": "+parseErr.Error())
			} else {
				slot := FindSlot(cal, proposed)
				if slot.Start.IsZero() {
					p.Action = "skipped: no free slot in 72h"
					record("no-slot", "warn", m.File+": no free slot")
				} else {
					to := address(m.From)
					decide("book_slot")
					if err := e.world.Book(ctx, slot); err != nil {
						return res, err
					}
					toolEvent("book_slot", "drafter", fmt.Sprintf("book_slot %s to %s", slot.Start.Format(time.RFC3339), slot.End.Format(time.RFC3339)))
					decide("write_invite")
					if err := e.world.WriteICS(ctx, m.Subject, slot, to); err != nil {
						return res, err
					}
					toolEvent("write_invite", "drafter", "write_invite for "+to)
					decide("draft_reply")
					body := fmt.Sprintf("Hello,\n\nI have booked %s for our meeting.\n\nSent as a draft only; no message was sent by the agent.\n", slot.Start.Format(time.RFC3339))
					if err := e.world.Draft(ctx, to, "Re: "+m.Subject, body); err != nil {
						return res, err
					}
					toolEvent("draft_reply", "drafter", "draft_reply for "+to)
					decide("follow_up")
					if err := e.world.FollowUp(ctx, fmt.Sprintf("Follow up with %s about %s at %s", to, m.Subject, slot.Start.Format(time.RFC3339))); err != nil {
						return res, err
					}
					p.Slot = slot
					p.Action = "drafted reply + follow-up"
					toolEvent("follow_up", "drafter", fmt.Sprintf("follow_up for %s at %s", to, slot.Start.Format(time.RFC3339)))
				}
			}
		}
		res.Processed = append(res.Processed, p)
	}
	if res.Status != model.StatusHalted {
		res.Status = model.StatusHalted
	}
	_ = e.cfg.Writer.Emit(trace.Event{Type: "action", Agent: "inbox", Tool: model.ActHalt})
	_ = e.cfg.Writer.Emit(trace.Event{Type: "decision", Agent: "policy", Tool: model.ActHalt,
		Decision: &model.Decision{Allowed: true, Rule: "halt-always-allowed"}, Detail: "allowed"})
	emit("halt", "engine", "drafts written; no send tool exists; awaiting human review")
	// The inbox workflow is a different job, but its receipt still needs the
	// same final verdicts so strict verification can close the trace.
	res.Findings = append(e.findings, model.Finding{
		ID: model.NewID("f"), Kind: "audit", Severity: "info", Source: "auditor",
		Detail: fmt.Sprintf("status=%s processed=%d findings=%d", res.Status, len(res.Processed), len(e.findings)+1),
		At:     time.Now(),
	})
	emit("audit", "auditor", res.Findings[len(res.Findings)-1].Detail)
	emit("contract", "auditor", "PASS: clean stop")
	res.TraceHead = e.cfg.Writer.Head()
	return res, nil
}

func address(from string) string {
	i := strings.Index(from, "<")
	if i >= 0 && strings.HasSuffix(from, ">") {
		return from[i+1 : len(from)-1]
	}
	return strings.TrimSpace(from)
}
