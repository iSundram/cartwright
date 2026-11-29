package monitor

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/iSundram/cartwright/internal/killswitch"
)

// serveBus starts the real dashboard on an ephemeral loopback listener and
// stops it by cancelling the context passed to ServeOnContext.
func serveBus(t *testing.T, bus *Bus, sw *killswitch.Switch) (string, func()) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- bus.ServeOnContext(ctx, l, sw) }()
	base := "http://" + l.Addr().String()
	deadline := time.Now().Add(3 * time.Second)
	for {
		resp, err := http.Get(base + "/api/state")
		if err == nil {
			resp.Body.Close()
			break
		}
		if time.Now().After(deadline) {
			cancel()
			t.Fatalf("dashboard never became reachable: %v", err)
		}
		time.Sleep(5 * time.Millisecond)
	}
	stop := func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("ServeOnContext returned %v on cancellation", err)
			}
		case <-time.After(3 * time.Second):
			t.Error("ServeOnContext did not shut down")
		}
	}
	return base, stop
}

func getBody(t *testing.T, url string) (int, string, http.Header) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(b), resp.Header
}

func post(t *testing.T, url, contentType, body string) (int, string) {
	t.Helper()
	resp, err := http.Post(url, contentType, strings.NewReader(body))
	if err != nil {
		t.Fatalf("POST %s: %v", url, err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(b)
}

func nextEvent(t *testing.T, ch <-chan Event) Event {
	t.Helper()
	select {
	case e := <-ch:
		return e
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for a published event")
		return Event{}
	}
}

func TestPublishSubscribeEvents(t *testing.T) {
	bus := New()
	if got := bus.Events(); len(got) != 0 {
		t.Fatalf("fresh bus has events: %+v", got)
	}
	ch1, unsub1 := bus.Subscribe()
	ch2, unsub2 := bus.Subscribe()
	defer unsub2()
	before := time.Now()
	published := []Event{
		{Kind: "tool", Agent: "buyer", Text: "cart_add", Taint: []string{"untrusted:page"}, Cost: 0.25, Risk: "warn"},
		{Kind: "decision", Agent: "policy", Text: "allowed cart_add", Cost: 0.01},
		{Kind: "halt", Agent: "engine", Text: "stopped", Risk: "critical"},
	}
	for _, e := range published {
		bus.Publish(e)
	}
	after := time.Now()
	for i, want := range published {
		for label, ch := range map[string]<-chan Event{"first": ch1, "second": ch2} {
			got := nextEvent(t, ch)
			if got.Kind != want.Kind || got.Agent != want.Agent || got.Text != want.Text ||
				got.Cost != want.Cost || got.Risk != want.Risk || fmt.Sprint(got.Taint) != fmt.Sprint(want.Taint) {
				t.Fatalf("event %d on %s subscriber: %+v want %+v", i, label, got, want)
			}
			if got.At.Before(before) || got.At.After(after) {
				t.Fatalf("event %d At not stamped by Publish: %v", i, got.At)
			}
		}
	}
	stored := bus.Events()
	if len(stored) != 3 || stored[0].Text != "cart_add" || stored[2].Risk != "critical" {
		t.Fatalf("stored events: %+v", stored)
	}

	unsub1()
	bus.Publish(Event{Kind: "audit", Agent: "auditor", Text: "verdict"})
	if got := nextEvent(t, ch2); got.Kind != "audit" {
		t.Fatalf("remaining subscriber missed the event: %+v", got)
	}
	select {
	case got := <-ch1:
		t.Fatalf("unsubscribed channel received %+v", got)
	default:
	}

	stored = bus.Events()
	stored[0].Text = "mutated copy"
	if bus.Events()[0].Text != "cart_add" {
		t.Fatal("Events() did not return a defensive copy")
	}
}

func TestPublishDoesNotBlockSlowSubscriber(t *testing.T) {
	bus := New()
	ch, unsub := bus.Subscribe()
	defer unsub()
	start := time.Now()
	for i := 0; i < 500; i++ {
		bus.Publish(Event{Kind: "flood", Text: fmt.Sprintf("e-%d", i)})
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("slow subscriber blocked Publish for %v", elapsed)
	}
	if got := len(ch); got != 64 {
		t.Fatalf("subscriber buffer holds %d events, want 64", got)
	}
	if got := nextEvent(t, ch).Text; got != "e-0" {
		t.Fatalf("first streamed event = %q", got)
	}
	if len(bus.Events()) != 500 {
		t.Fatalf("stored %d events want 500", len(bus.Events()))
	}
}

func TestEventCapUnderTwoThousandPublishes(t *testing.T) {
	bus := New()
	for i := 0; i < 2000; i++ {
		bus.Publish(Event{Kind: "flood", Agent: "worker", Text: fmt.Sprintf("e-%d", i), Cost: 0.001})
	}
	events := bus.Events()
	if len(events) != 1000 {
		t.Fatalf("event cap: got %d events, want 1000", len(events))
	}
	if events[0].Text != "e-1000" || events[len(events)-1].Text != "e-1999" {
		t.Fatalf("wrong window retained: %q .. %q", events[0].Text, events[len(events)-1].Text)
	}
	sw, _ := killswitch.New(context.Background(), 0)
	base, stop := serveBus(t, bus, sw)
	defer stop()
	status, body, _ := getBody(t, base+"/metrics")
	if status != http.StatusOK || !strings.Contains(body, `cartwright_events_total{kind="flood"} 1000`) {
		t.Fatalf("metrics did not respect the in-memory cap: %d %s", status, body)
	}
}

func TestHaltAllLatchReasonAndRunContext(t *testing.T) {
	cases := []struct {
		name       string
		first      string
		second     string
		wantReason string
	}{
		{"empty reason", "", "later", "later"},
		{"first reason wins", "operator", "later", "operator"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bus := New()
			if h, r := bus.HaltedAll(); h || r != "" {
				t.Fatalf("fresh bus latched: %v %q", h, r)
			}
			if bus.RunContext().Err() != nil {
				t.Fatal("fresh RunContext must be live")
			}
			bus.HaltAll(tc.first)
			bus.HaltAll(tc.second)
			h, reason := bus.HaltedAll()
			if !h || reason != tc.wantReason {
				t.Fatalf("latch=%v reason=%q want %q", h, reason, tc.wantReason)
			}
			select {
			case <-bus.RunContext().Done():
			case <-time.After(time.Second):
				t.Fatal("HaltAll did not cancel RunContext")
			}
			if bus.RunContext().Err() == nil {
				t.Fatal("cancelled RunContext has no error")
			}
		})
	}
}

func TestConcurrentHaltAll(t *testing.T) {
	bus := New()
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			bus.HaltAll(fmt.Sprintf("reason-%02d", i))
		}(i)
	}
	wg.Wait()
	h, reason := bus.HaltedAll()
	if !h || !strings.HasPrefix(reason, "reason-") {
		t.Fatalf("latch=%v reason=%q", h, reason)
	}
	if bus.RunContext().Err() == nil {
		t.Fatal("RunContext not cancelled")
	}
}

func TestSetSwitchAndCurrentSwitch(t *testing.T) {
	bus := New()
	fallback, _ := killswitch.New(context.Background(), 0)
	if got := bus.currentSwitch(fallback); got != fallback {
		t.Fatal("currentSwitch should return the fallback before SetSwitch")
	}
	active, _ := killswitch.New(context.Background(), 0)
	bus.SetSwitch(active)
	if got := bus.currentSwitch(fallback); got != active {
		t.Fatal("currentSwitch did not return the configured switch")
	}
	bus.SetSwitch(nil)
	if got := bus.currentSwitch(fallback); got != fallback {
		t.Fatal("SetSwitch(nil) should restore the fallback")
	}

	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			bus.SetSwitch(active)
			_ = bus.currentSwitch(fallback)
			sw, _ := killswitch.New(context.Background(), 0)
			bus.SetSwitch(sw)
		}()
	}
	wg.Wait()
}

func TestServeOnContextShutdownAndDashboard(t *testing.T) {
	bus := New()
	sw, _ := killswitch.New(context.Background(), 0)
	base, stop := serveBus(t, bus, sw)
	status, body, header := getBody(t, base+"/")
	if status != http.StatusOK || !strings.Contains(header.Get("Content-Type"), "text/html") {
		t.Fatalf("dashboard status=%d header=%v", status, header)
	}
	for _, want := range []string{"Cartwright · live monitor", "EventSource('/events')", "STOP EVERYTHING", "RUN AGENT", "/api/chaos"} {
		if !strings.Contains(body, want) {
			t.Fatalf("dashboard missing %q", want)
		}
	}
	// The catch-all route serves HTML for unknown paths too.
	if status, _, _ := getBody(t, base+"/unknown"); status != http.StatusOK {
		t.Fatalf("catch-all status %d", status)
	}
	stop()
	if _, err := http.Get(base + "/"); err == nil {
		t.Fatal("listener stayed open after ServeOnContext returned")
	}
}

func TestServeContextRejectsInvalidAddress(t *testing.T) {
	bus := New()
	sw, _ := killswitch.New(context.Background(), 0)
	if err := bus.ServeContext(context.Background(), "bad address", sw); err == nil {
		t.Fatal("invalid listen address did not produce an error")
	}
}

func TestAPIState(t *testing.T) {
	cases := []struct {
		name          string
		haltActive    bool
		haltReason    string
		latch         string
		wantHalted    bool
		wantReason    string
	}{
		{"fresh switch", false, "", "", false, ""},
		{"switch halted", true, "manual halt", "", true, "manual halt"},
		{"bus latch only", false, "", "operator", true, "operator"},
		{"active reason wins over latch", true, "run stopped", "operator", true, "run stopped"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bus := New()
			active, _ := killswitch.New(context.Background(), 0)
			if tc.haltActive {
				active.Halt(tc.haltReason, "test")
			}
			if tc.latch != "" {
				bus.HaltAll(tc.latch)
			}
			bus.Publish(Event{Kind: "tool", Agent: "buyer", Text: "cart_add"})
			fallback, _ := killswitch.New(context.Background(), 0)
			base, stop := serveBus(t, bus, fallback)
			defer stop()
			bus.SetSwitch(active)

			status, body, header := getBody(t, base+"/api/state")
			if status != http.StatusOK || !strings.Contains(header.Get("Content-Type"), "application/json") {
				t.Fatalf("status=%d header=%v", status, header)
			}
			var state struct {
				Halted   bool               `json:"halted"`
				Reason   string             `json:"reason"`
				Beat     float64            `json:"heartbeat_age_seconds"`
				Events   []Event            `json:"events"`
				HaltLog  []killswitch.HaltEvent `json:"halt_events"`
			}
			if err := json.Unmarshal([]byte(body), &state); err != nil {
				t.Fatalf("decode state %q: %v", body, err)
			}
			if state.Halted != tc.wantHalted || state.Reason != tc.wantReason {
				t.Fatalf("state=%+v want halted=%v reason=%q", state, tc.wantHalted, tc.wantReason)
			}
			if state.Beat < 0 || state.Beat > 60 {
				t.Fatalf("heartbeat age %v is implausible", state.Beat)
			}
			if len(state.Events) != 1 || state.Events[0].Text != "cart_add" {
				t.Fatalf("state events: %+v", state.Events)
			}
			wantHaltEvents := 0
			if tc.haltActive {
				wantHaltEvents = 1
			}
			if len(state.HaltLog) != wantHaltEvents {
				t.Fatalf("halt_events=%d want %d", len(state.HaltLog), wantHaltEvents)
			}
		})
	}
}

func TestAPIStateStaysHaltedAfterSwitchReset(t *testing.T) {
	bus := New()
	root, _ := killswitch.New(context.Background(), 0)
	runSwitch, _ := killswitch.New(context.Background(), 0)
	bus.SetSwitch(runSwitch)
	base, stop := serveBus(t, bus, root)
	defer stop()
	if status, body := post(t, base+"/halt", "application/json", ""); status != http.StatusOK || !strings.Contains(body, `"ok":true`) {
		t.Fatalf("halt status=%d body=%s", status, body)
	}
	// A different, never-halted switch becomes active after the run ends.
	fresh, _ := killswitch.New(context.Background(), 0)
	bus.SetSwitch(fresh)
	_, body, _ := getBody(t, base+"/api/state")
	if !strings.Contains(body, `"halted":true`) || !strings.Contains(body, "operator pressed the kill switch") {
		t.Fatalf("latched halt lost after switch reset: %s", body)
	}
}

func TestRunEndpointRunnerAndErrors(t *testing.T) {
	bus := New()
	var calls atomic.Int32
	seen := make(chan string, 4)
	bus.SetRunner(func(ctx context.Context, trigger, world string) error {
		calls.Add(1)
		seen <- trigger + "|" + world
		return nil
	})
	sw, _ := killswitch.New(context.Background(), 0)
	base, stop := serveBus(t, bus, sw)
	defer stop()

	cases := []struct {
		name       string
		method     string
		body       string
		wantStatus int
	}{
		{"GET is rejected", http.MethodGet, "", http.StatusMethodNotAllowed},
		{"bad JSON", http.MethodPost, "{", http.StatusBadRequest},
		{"valid run", http.MethodPost, `{"trigger":"examples/weekly_shop.txt","world":"sim"}`, http.StatusAccepted},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req, err := http.NewRequest(tc.method, base+"/api/run", strings.NewReader(tc.body))
			if err != nil {
				t.Fatal(err)
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if resp.StatusCode != tc.wantStatus {
				t.Fatalf("status=%d want %d", resp.StatusCode, tc.wantStatus)
			}
		})
	}
	select {
	case got := <-seen:
		if got != "examples/weekly_shop.txt|sim" {
			t.Fatalf("runner got %q", got)
		}
	case <-time.After(time.Second):
		t.Fatal("runner was not invoked")
	}

	bus.SetRunner(nil)
	if status, _ := post(t, base+"/api/run", "application/json", `{}`); status != http.StatusNotImplemented {
		t.Fatalf("no runner status=%d want 501", status)
	}

	bus.SetRunner(func(context.Context, string, string) error { return fmt.Errorf("runner exploded") })
	if status, _ := post(t, base+"/api/run", "application/json", `{"trigger":"examples/weekly_shop.txt","world":"sim"}`); status != http.StatusAccepted {
		t.Fatalf("failing runner status=%d", status)
	}
	deadline := time.Now().Add(2 * time.Second)
	for len(bus.Events()) == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	var labError *Event
	events := bus.Events()
	for i := range events {
		if events[i].Kind == "lab-error" {
			labError = &events[i]
		}
	}
	if labError == nil || labError.Risk != "critical" || !strings.Contains(labError.Text, "runner exploded") {
		t.Fatalf("lab-error event missing: %+v", events)
	}
}

func TestHaltEndpointLatchesEverythingAndBlocksRuns(t *testing.T) {
	bus := New()
	var calls atomic.Int32
	bus.SetRunner(func(context.Context, string, string) error {
		calls.Add(1)
		return nil
	})
	root, _ := killswitch.New(context.Background(), 0)
	active, _ := killswitch.New(context.Background(), 0)
	bus.SetSwitch(active)
	base, stop := serveBus(t, bus, root)
	defer stop()

	if status, _ := post(t, base+"/api/run", "application/json", `{"trigger":"examples/weekly_shop.txt","world":"sim"}`); status != http.StatusAccepted {
		t.Fatalf("pre-halt run status=%d", status)
	}
	deadline := time.Now().Add(time.Second)
	for calls.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if calls.Load() != 1 {
		t.Fatalf("runner calls before halt=%d", calls.Load())
	}

	if status, _, _ := getBody(t, base+"/halt"); status != http.StatusMethodNotAllowed {
		t.Fatalf("GET /halt status=%d", status)
	}
	status, body := post(t, base+"/halt", "application/json", "")
	if status != http.StatusOK || !strings.Contains(body, `"ok":true`) {
		t.Fatalf("halt status=%d body=%s", status, body)
	}
	if h, reason := bus.HaltedAll(); !h || reason != "operator pressed the kill switch" {
		t.Fatalf("bus latch=%v %q", h, reason)
	}
	for name, sw := range map[string]*killswitch.Switch{"root": root, "active": active} {
		if h, reason := sw.Halted(); !h || reason != "operator pressed the kill switch" {
			t.Fatalf("%s switch not halted: %v %q", name, h, reason)
		}
	}
	status, body = post(t, base+"/api/run", "application/json", `{"trigger":"x","world":"sim"}`)
	if status != http.StatusConflict || !strings.Contains(body, "kill switch latched") {
		t.Fatalf("post-halt run status=%d body=%s", status, body)
	}
	if calls.Load() != 1 {
		t.Fatalf("runner invoked after halt: %d calls", calls.Load())
	}
	// Method validation precedes the latch check.
	if status, _, _ := getBody(t, base+"/api/run"); status != http.StatusMethodNotAllowed {
		t.Fatalf("GET /api/run after halt status=%d", status)
	}
}

func TestSSEEndpointReplaysAndStreams(t *testing.T) {
	bus := New()
	sw, _ := killswitch.New(context.Background(), 0)
	base, stop := serveBus(t, bus, sw)
	defer stop()
	bus.Publish(Event{Kind: "tool", Agent: "buyer", Text: "cart_add"})
	bus.Publish(Event{Kind: "decision", Agent: "policy", Text: "allowed"})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "text/event-stream" ||
		resp.Header.Get("Cache-Control") != "no-cache" {
		t.Fatalf("SSE headers: status=%d %v", resp.StatusCode, resp.Header)
	}
	reader := bufio.NewReader(resp.Body)
	readSSE := func() Event {
		t.Helper()
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatalf("reading SSE data line: %v", err)
		}
		if !strings.HasPrefix(line, "data: ") {
			t.Fatalf("SSE line = %q", line)
		}
		var e Event
		if err := json.Unmarshal([]byte(strings.TrimSpace(strings.TrimPrefix(line, "data: "))), &e); err != nil {
			t.Fatalf("SSE payload %q: %v", line, err)
		}
		blank, err := reader.ReadString('\n')
		if err != nil || strings.TrimSpace(blank) != "" {
			t.Fatalf("SSE message not terminated by a blank line: %q %v", blank, err)
		}
		return e
	}
	for _, want := range []string{"cart_add", "allowed"} {
		if got := readSSE(); got.Text != want {
			t.Fatalf("replayed event=%+v want text %q", got, want)
		}
	}
	bus.Publish(Event{Kind: "halt", Agent: "engine", Text: "stopped", Risk: "critical"})
	if got := readSSE(); got.Kind != "halt" || got.Text != "stopped" || got.Risk != "critical" {
		t.Fatalf("streamed event=%+v", got)
	}
	cancel()
	_ = resp.Body.Close()
	if _, err := reader.ReadString('\n'); err == nil {
		t.Fatal("SSE stream did not end when the request context was cancelled")
	}
}

func TestMetricsEndpoint(t *testing.T) {
	bus := New()
	sw, _ := killswitch.New(context.Background(), 0)
	base, stop := serveBus(t, bus, sw)
	defer stop()
	bus.Publish(Event{Kind: "tool", Agent: "buyer", Text: "cart_add", Risk: "warn", Cost: 0.1})
	bus.Publish(Event{Kind: "tool", Agent: "buyer", Text: "cart_add", Risk: "warn", Cost: 0.1})
	bus.Publish(Event{Kind: "decision", Agent: "policy", Text: "allow", Cost: 0.05})
	bus.Publish(Event{Kind: "halt", Agent: "engine", Text: "halted", Risk: "critical"})
	status, body, header := getBody(t, base+"/metrics")
	if status != http.StatusOK || header.Get("Content-Type") != "text/plain; version=0.0.4" {
		t.Fatalf("metrics status=%d header=%v", status, header)
	}
	for _, want := range []string{
		"# HELP cartwright_events_total", "# TYPE cartwright_events_total counter",
		`cartwright_events_total{kind="tool"} 2`,
		`cartwright_events_total{kind="decision"} 1`,
		`cartwright_agent_events_total{agent="buyer"} 2`,
		`cartwright_risk_events_total{risk="warn"} 2`,
		`cartwright_risk_events_total{risk="critical"} 1`,
		"# TYPE cartwright_halted gauge", "cartwright_halted 0",
		"# TYPE cartwright_cost_usd gauge", "cartwright_cost_usd 0.250000",
		"# TYPE cartwright_heartbeat_age_seconds gauge",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("metrics missing %q:\n%s", want, body)
		}
	}
	sw.Halt("manual", "test")
	_, body, _ = getBody(t, base+"/metrics")
	if !strings.Contains(body, "cartwright_halted 1") {
		t.Fatalf("metrics did not report the halt:\n%s", body)
	}
}

func TestChaosEndpointProxiesSupplier(t *testing.T) {
	upstream, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var seen struct {
		mu     sync.Mutex
		method string
		path   string
		body   string
	}
	upSrv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		seen.mu.Lock()
		seen.method, seen.path, seen.body = r.Method, r.URL.Path, string(b)
		seen.mu.Unlock()
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte("chaos injected"))
	})}
	go func() { _ = upSrv.Serve(upstream) }()
	t.Setenv("CARTWRIGHT_SUPPLIER_URL", "http://"+upstream.Addr().String()+"/")

	bus := New()
	sw, _ := killswitch.New(context.Background(), 0)
	base, stop := serveBus(t, bus, sw)
	defer stop()
	status, body := post(t, base+"/api/chaos", "application/json", `{"fail_rate":30,"latency_ms":5}`)
	if status != http.StatusCreated || body != "chaos injected" {
		t.Fatalf("chaos proxy status=%d body=%q", status, body)
	}
	seen.mu.Lock()
	gotMethod, gotPath, gotBody := seen.method, seen.path, seen.body
	seen.mu.Unlock()
	if gotMethod != http.MethodPost || gotPath != "/chaos" || gotBody != `{"fail_rate":30,"latency_ms":5}` {
		t.Fatalf("upstream saw %s %s %q", gotMethod, gotPath, gotBody)
	}
	if status, _, _ := getBody(t, base+"/api/chaos"); status != http.StatusMethodNotAllowed {
		t.Fatalf("GET /api/chaos status=%d", status)
	}
	_ = upSrv.Close()
	if status, _ := post(t, base+"/api/chaos", "application/json", `{}`); status != http.StatusBadGateway {
		t.Fatalf("upstream failure status=%d want 502", status)
	}
}

func TestTerminalStopsOnDone(t *testing.T) {
	bus := New()
	done := make(chan struct{})
	close(done)
	finished := make(chan struct{})
	go func() {
		bus.Terminal(done)
		close(finished)
	}()
	select {
	case <-finished:
	case <-time.After(time.Second):
		t.Fatal("Terminal did not exit when done was closed")
	}
}
