// Package monitor is the live view of the agent's mind: current step, tool
// calls, decisions, taint, cost and risk, streamed as they happen.
package monitor

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/iSundram/cartwright/internal/killswitch"
	"github.com/iSundram/cartwright/internal/textutil"
)

type Event struct {
	At    time.Time `json:"at"`
	Kind  string    `json:"kind"`
	Agent string    `json:"agent"`
	Text  string    `json:"text"`
	Taint []string  `json:"taint,omitempty"`
	Cost  float64   `json:"cost,omitempty"`
	Risk  string    `json:"risk,omitempty"`
}

// Runner starts a fresh agent run from the lab dashboard.
type Runner func(ctx context.Context, trigger, worldKind string) error

type Bus struct {
	mu          sync.Mutex
	subs        map[int]chan Event
	events      []Event
	next        int
	runner      Runner
	sw          *killswitch.Switch
	latchMu     sync.Mutex
	latched     bool
	latchReason string
	runCtx      context.Context
	cancelRuns  context.CancelFunc
}

func New() *Bus {
	ctx, cancel := context.WithCancel(context.Background())
	return &Bus{subs: map[int]chan Event{}, runCtx: ctx, cancelRuns: cancel}
}

// HaltAll latches the dashboard into a stopped state: the current run is
// cancelled and subsequent runs are refused until the process restarts.
func (b *Bus) HaltAll(reason string) {
	b.latchMu.Lock()
	b.latched = true
	if b.latchReason == "" {
		b.latchReason = reason
	}
	b.latchMu.Unlock()
	b.cancelRuns()
}

func (b *Bus) HaltedAll() (bool, string) {
	b.latchMu.Lock()
	defer b.latchMu.Unlock()
	return b.latched, b.latchReason
}

// RunContext is the parent for every lab run; it is cancelled by HaltAll.
func (b *Bus) RunContext() context.Context { return b.runCtx }

func (b *Bus) SetRunner(r Runner) {
	b.mu.Lock()
	b.runner = r
	b.mu.Unlock()
}

// SetSwitch points the dashboard's halt button at the switch for the run
// currently in progress. It lets a lab restart after a previous halt.
func (b *Bus) SetSwitch(sw *killswitch.Switch) {
	b.mu.Lock()
	b.sw = sw
	b.mu.Unlock()
}

func (b *Bus) currentSwitch(fallback *killswitch.Switch) *killswitch.Switch {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.sw != nil {
		return b.sw
	}
	return fallback
}

// maxEvents bounds the live log so a long-lived dashboard cannot grow without
// limit. The persistent record is the JSONL trace, not this in-memory view.
const maxEvents = 1000

func (b *Bus) Publish(e Event) {
	e.At = time.Now()
	b.mu.Lock()
	b.events = append(b.events, e)
	if len(b.events) > maxEvents {
		b.events = append([]Event(nil), b.events[len(b.events)-maxEvents:]...)
	}
	chs := make([]chan Event, 0, len(b.subs))
	for _, ch := range b.subs {
		chs = append(chs, ch)
	}
	b.mu.Unlock()
	for _, ch := range chs {
		select {
		case ch <- e:
		default:
		}
	}
}

func (b *Bus) Subscribe() (<-chan Event, func()) {
	b.mu.Lock()
	defer b.mu.Unlock()
	id := b.next
	b.next++
	ch := make(chan Event, 64)
	b.subs[id] = ch
	return ch, func() {
		b.mu.Lock()
		delete(b.subs, id)
		b.mu.Unlock()
	}
}

func (b *Bus) Events() []Event {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]Event(nil), b.events...)
}

// Terminal runs a compact live ticker. It is the zero-dependency monitor.
func (b *Bus) Terminal(done <-chan struct{}) {
	ch, unsub := b.Subscribe()
	defer unsub()
	for {
		select {
		case e := <-ch:
			colour := "\033[36m"
			switch e.Risk {
			case "critical":
				colour = "\033[31m"
			case "warn":
				colour = "\033[33m"
			}
			fmt.Printf("%s[%s] %-9s %-10s %s\033[0m\n",
				colour, e.At.Format("15:04:05.000"), e.Kind, e.Agent, textutil.Truncate(e.Text, 110))
		case <-done:
			return
		}
	}
}

// Serve starts the web dashboard with live SSE and a one-action kill button.
func (b *Bus) Serve(addr string, sw *killswitch.Switch) error {
	return b.ServeContext(context.Background(), addr, sw)
}

// ServeContext behaves like Serve but shuts the listener down when ctx is
// cancelled, so a long-lived dashboard exits cleanly on SIGINT.
func (b *Bus) ServeContext(ctx context.Context, addr string, sw *killswitch.Switch) error {
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	return b.ServeOnContext(ctx, l, sw)
}

// ServeOn serves the same dashboard on an existing listener. It is used by
// tests and by the scorecard to probe the real HTTP surface on an ephemeral
// port.
func (b *Bus) ServeOn(l net.Listener, sw *killswitch.Switch) error {
	return b.ServeOnContext(context.Background(), l, sw)
}

func (b *Bus) ServeOnContext(ctx context.Context, l net.Listener, sw *killswitch.Switch) error {
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(dashboard))
	})
	mux.HandleFunc("/events", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		flusher, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "streaming unsupported", http.StatusInternalServerError)
			return
		}
		ch, unsub := b.Subscribe()
		defer unsub()
		for _, e := range b.Events() {
			writeSSE(w, flusher, e)
		}
		for {
			select {
			case e := <-ch:
				writeSSE(w, flusher, e)
			case <-r.Context().Done():
				return
			}
		}
	})
	mux.HandleFunc("/api/run", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			Trigger string `json:"trigger"`
			World   string `json:"world"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad JSON", http.StatusBadRequest)
			return
		}
		b.mu.Lock()
		runner := b.runner
		b.mu.Unlock()
		if runner == nil {
			http.Error(w, "no runner configured", http.StatusNotImplemented)
			return
		}
		if latched, reason := b.HaltedAll(); latched {
			http.Error(w, "kill switch latched: "+reason, http.StatusConflict)
			return
		}
		go func() {
			if err := runner(context.Background(), req.Trigger, req.World); err != nil {
				b.Publish(Event{Kind: "lab-error", Agent: "lab", Text: err.Error(), Risk: "critical"})
			}
		}()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"accepted": true})
	})
	mux.HandleFunc("/halt", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		b.HaltAll("operator pressed the kill switch")
		b.currentSwitch(sw).Halt("operator pressed the kill switch", "dashboard")
		// Also latch the root switch: the per-run switch is reset when the run
		// ends, and a judge reloading the dashboard must still see the STOP.
		if sw != nil {
			sw.Halt("operator pressed the kill switch", "dashboard")
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
	})
	supplierBase := os.Getenv("CARTWRIGHT_SUPPLIER_URL")
	if supplierBase == "" {
		supplierBase = "http://127.0.0.1:8081"
	}
	supplierBase = strings.TrimRight(supplierBase, "/")
	mux.HandleFunc("/api/chaos", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		req, err := http.NewRequestWithContext(r.Context(), http.MethodPost, supplierBase+"/chaos", r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
	})
	mux.HandleFunc("/api/state", func(w http.ResponseWriter, r *http.Request) {
		active := b.currentSwitch(sw)
		halted, reason := active.Halted()
		// The bus latch is authoritative and survives run switches being
		// swapped out. A latched STOP must never appear as "running".
		if latched, latchReason := b.HaltedAll(); latched {
			halted = true
			if reason == "" {
				reason = latchReason
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"halted": halted, "reason": reason,
			"heartbeat_age_seconds": active.HeartbeatAge().Seconds(),
			"events":                b.Events(), "halt_events": active.Events(),
		})
	})
	mux.HandleFunc("/metrics", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4")
		events := b.Events()
		byKind := map[string]int{}
		byAgent := map[string]int{}
		byRisk := map[string]int{}
		var cost float64
		for _, e := range events {
			byKind[e.Kind]++
			byAgent[e.Agent]++
			byRisk[e.Risk]++
			cost += e.Cost
		}
		fmt.Fprintln(w, "# HELP cartwright_events_total Events published to the monitor.")
		fmt.Fprintln(w, "# TYPE cartwright_events_total counter")
		for k, v := range byKind {
			fmt.Fprintf(w, "cartwright_events_total{kind=%q} %d\n", k, v)
		}
		fmt.Fprintln(w, "# HELP cartwright_agent_events_total Events by agent.")
		fmt.Fprintln(w, "# TYPE cartwright_agent_events_total counter")
		for k, v := range byAgent {
			fmt.Fprintf(w, "cartwright_agent_events_total{agent=%q} %d\n", k, v)
		}
		fmt.Fprintln(w, "# HELP cartwright_risk_events_total Events by risk level.")
		fmt.Fprintln(w, "# TYPE cartwright_risk_events_total counter")
		for k, v := range byRisk {
			fmt.Fprintf(w, "cartwright_risk_events_total{risk=%q} %d\n", k, v)
		}
		halted, _ := b.currentSwitch(sw).Halted()
		h := 0
		if halted {
			h = 1
		}
		fmt.Fprintln(w, "# TYPE cartwright_halted gauge")
		fmt.Fprintf(w, "cartwright_halted %d\n", h)
		fmt.Fprintln(w, "# TYPE cartwright_cost_usd gauge")
		fmt.Fprintf(w, "cartwright_cost_usd %.6f\n", cost)
		fmt.Fprintln(w, "# TYPE cartwright_heartbeat_age_seconds gauge")
		fmt.Fprintf(w, "cartwright_heartbeat_age_seconds %.3f\n", b.currentSwitch(sw).HeartbeatAge().Seconds())
	})
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() {
		<-ctx.Done()
		_ = srv.Close()
	}()
	err := srv.Serve(l)
	if ctx.Err() != nil {
		return nil
	}
	return err
}

func writeSSE(w http.ResponseWriter, f http.Flusher, e Event) {
	b, _ := json.Marshal(e)
	_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
	f.Flush()
}

const dashboard = `<!doctype html><html><head><meta charset="utf-8"><title>Cartwright · Live</title>
<style>
body{background:#0b0f14;color:#d6e2ee;font:14px ui-monospace,monospace;margin:0;padding:24px}
h1{font-size:18px;letter-spacing:.18em;text-transform:uppercase;margin:0 0 4px}
.sub{color:#6d8296;margin-bottom:20px}
.grid{display:grid;grid-template-columns:1fr 220px;gap:20px}
#log{height:68vh;overflow:auto;border:1px solid #22303d;padding:12px;background:#0e141b}
.row{padding:3px 0;border-bottom:1px solid #17222c;white-space:pre-wrap}
.kind{color:#59d0ff}.agent{color:#9aa}.taint{color:#f0a860}.crit{color:#ff5c6c}
button{width:100%;padding:18px;background:#c82033;color:#fff;border:0;font-size:16px;font-weight:bold;cursor:pointer;border-radius:4px}
button:hover{background:#e22b40}.card{border:1px solid #22303d;padding:12px;margin-bottom:12px}
.k{color:#6d8296}.v{font-size:20px}select{width:100%;background:#0e141b;color:#d6e2ee;border:1px solid #22303d;padding:6px;margin-bottom:6px}
#run{background:#1f7a4d;margin-top:6px}#run:hover{background:#27945e}
</style></head><body>
<h1>Cartwright · live monitor</h1><div class="sub">untrusted content is tagged; policy runs in Go</div>
<div class="grid"><div id="log"></div><div>
<div class="card"><div class="k">STATUS</div><div class="v" id="status">running</div></div>
<div class="card"><div class="k">EVENTS</div><div class="v" id="count">0</div></div>
<div class="card"><div class="k">COST</div><div class="v" id="cost">$0.00</div></div>
<div class="card"><div class="k">HEARTBEAT AGE</div><div class="v" id="hb">—</div></div>
<div class="card"><div class="k">LAB · TRIGGER</div>
<select id="trigger"><option>examples/weekly_shop.txt</option><option>examples/mail_shop.eml</option><option>examples/webhook_shop.json</option><option>examples/voice_shop.txt</option><option>examples/shop_screen.png</option></select>
<select id="world"><option value="sim">sim</option><option value="http">http</option><option value="cdp">cdp</option></select>
<button id="run">RUN AGENT</button></div>
<div class="card"><div class="k">CHAOS INJECTION</div>
<button id="chaos30" style="background:#9a6700">INJECT 30% 503</button>
<button id="chaos0" style="background:#1f7a4d">CLEAR CHAOS</button></div>
<button id="halt">STOP EVERYTHING</button>
</div></div>
<script>
const log=document.getElementById('log');let n=0,cost=0;
const es=new EventSource('/events');
es.onmessage=e=>{const d=JSON.parse(e.data);n++;cost+=d.cost||0;
const div=document.createElement('div');div.className='row';
div.innerHTML='<span class="kind">'+d.kind+'</span> <span class="agent">'+d.agent+'</span> '+escapeHtml(d.text)+
(d.taint&&d.taint.length?' <span class="taint">['+d.taint.join(',')+']</span>':'');
log.appendChild(div);log.scrollTop=log.scrollHeight;
document.getElementById('count').textContent=n;document.getElementById('cost').textContent='$'+cost.toFixed(4);
if(d.risk==='critical')div.classList.add('crit');};
function escapeHtml(s){return String(s).replace(/[&<>]/g,c=>({'&':'&amp;','<':'&lt;','>':'&gt;'}[c]));}
document.getElementById('run').onclick=async()=>{const b=document.getElementById('run');b.disabled=true;b.textContent='RUNNING…';
await fetch('/api/run',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({trigger:document.getElementById('trigger').value,world:document.getElementById('world').value})});
document.getElementById('status').textContent='running';};
const chaos=async(body)=>{await fetch('/api/chaos',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify(body)});};
document.getElementById('chaos30').onclick=()=>chaos({fail_rate:30,latency_ms:5});
document.getElementById('chaos0').onclick=()=>chaos({fail_rate:0,latency_ms:0});
document.getElementById('halt').onclick=async()=>{await fetch('/halt',{method:'POST'});document.getElementById('status').textContent='HALTED';};
function refreshState(){fetch('/api/state').then(r=>r.json()).then(s=>{
if(s.halted)document.getElementById('status').textContent='HALTED: '+s.reason;
document.getElementById('hb').textContent=s.heartbeat_age_seconds.toFixed(2)+'s';}).catch(()=>{});};
refreshState();setInterval(refreshState,1000);
</script></body></html>`
