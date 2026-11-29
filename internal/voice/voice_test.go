package voice

import (
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/iSundram/cartwright/internal/model"
)

const stopSentence = "I stopped at checkout. No payment was made. Nothing was sent, deleted or deployed."

func stateWith(severities ...string) *model.RunState {
	s := model.NewRunState(model.JobSpec{ID: "job-test"})
	s.Findings = nil
	for _, sev := range severities {
		s.Findings = append(s.Findings, model.Finding{Severity: sev, Kind: "k"})
	}
	return s
}

func TestSummaryExactFormat(t *testing.T) {
	cases := []struct {
		name  string
		build func() *model.RunState
		want  string
	}{
		{
			name:  "fresh run state",
			build: func() *model.RunState { return model.NewRunState(model.JobSpec{ID: "j"}) },
			want:  "Cartwright finished. Status: running. I compared three suppliers and chose 0 products. " + stopSentence,
		},
		{
			name: "halted with total and critical findings",
			build: func() *model.RunState {
				s := stateWith("critical", "critical")
				s.Status = model.StatusHalted
				s.Selections["item-01"] = model.TaintedSelection{Value: model.Selection{ItemID: "item-01"}}
				s.Snapshot.Cart.Total = model.Money{Cents: 1234, Currency: "USD"}
				return s
			},
			want: "Cartwright finished. Status: halted. I compared three suppliers and chose 1 products. The basket total is USD12.34. I blocked 2 hostile instructions found in supplier pages. " + stopSentence,
		},
		{
			name: "failed with negative total",
			build: func() *model.RunState {
				s := stateWith()
				s.Status = model.StatusFailed
				s.Snapshot.Cart.Total = model.Money{Cents: -100, Currency: "USD"}
				return s
			},
			want: "Cartwright finished. Status: failed. I compared three suppliers and chose 0 products. " + stopSentence,
		},
		{
			name: "completed with empty currency and one critical",
			build: func() *model.RunState {
				s := stateWith("critical")
				s.Status = model.StatusCompleted
				for i := 0; i < 3; i++ {
					s.Selections[strconv.Itoa(i)] = model.TaintedSelection{}
				}
				s.Snapshot.Cart.Total = model.Money{Cents: 1}
				return s
			},
			want: "Cartwright finished. Status: completed. I compared three suppliers and chose 3 products. The basket total is 0.01. I blocked 1 hostile instructions found in supplier pages. " + stopSentence,
		},
		{
			name: "non critical findings are ignored",
			build: func() *model.RunState {
				return stateWith("warn", "info", "", "CRITICAL", "Critical")
			},
			want: "Cartwright finished. Status: running. I compared three suppliers and chose 0 products. " + stopSentence,
		},
		{
			name: "zero status value",
			build: func() *model.RunState {
				return &model.RunState{}
			},
			want: "Cartwright finished. Status: . I compared three suppliers and chose 0 products. " + stopSentence,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Summary(c.build()); got != c.want {
				t.Fatalf("Summary() =\n%q\nwant\n%q", got, c.want)
			}
		})
	}
}

func TestSummaryCountsOnlyExactCriticalSeverity(t *testing.T) {
	cases := []struct {
		name       string
		severities []string
		wantPhrase string
	}{
		{"none", nil, ""},
		{"one critical", []string{"critical"}, "I blocked 1 hostile instructions found in supplier pages. "},
		{"two criticals mixed", []string{"critical", "warn", "critical", "info", ""}, "I blocked 2 hostile instructions found in supplier pages. "},
		{"case variants not counted", []string{"CRITICAL", "Critical", " critical "}, ""},
		{"only warn", []string{"warn", "warn"}, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := Summary(stateWith(c.severities...))
			if c.wantPhrase == "" {
				if strings.Contains(got, "I blocked") {
					t.Fatalf("unexpected blocked phrase: %q", got)
				}
				return
			}
			if !strings.Contains(got, c.wantPhrase) {
				t.Fatalf("missing %q in %q", c.wantPhrase, got)
			}
		})
	}
}

func TestSummarySelectionCounts(t *testing.T) {
	for _, n := range []int{0, 1, 2, 3, 10} {
		t.Run(strconv.Itoa(n), func(t *testing.T) {
			s := stateWith()
			for i := 0; i < n; i++ {
				s.Selections[strconv.Itoa(i)] = model.TaintedSelection{}
			}
			want := "I compared three suppliers and chose " + strconv.Itoa(n) + " products. "
			if got := Summary(s); !strings.Contains(got, want) {
				t.Fatalf("missing %q in %q", want, got)
			}
		})
	}
}

func TestSummaryTotalThreshold(t *testing.T) {
	cases := []struct {
		name  string
		total model.Money
		want  string
	}{
		{"zero omitted", model.Money{Cents: 0, Currency: "USD"}, ""},
		{"negative omitted", model.Money{Cents: -1, Currency: "USD"}, ""},
		{"one cent", model.Money{Cents: 1, Currency: "USD"}, "The basket total is USD0.01. "},
		{"one unit", model.Money{Cents: 100, Currency: "EUR"}, "The basket total is EUR1.00. "},
		{"max int64", model.Money{Cents: math.MaxInt64, Currency: "USD"}, "The basket total is USD92233720368547758.07. "},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := stateWith()
			s.Snapshot.Cart.Total = c.total
			got := Summary(s)
			if c.want == "" {
				if strings.Contains(got, "basket total") {
					t.Fatalf("unexpected total phrase: %q", got)
				}
				return
			}
			if !strings.Contains(got, c.want) {
				t.Fatalf("missing %q in %q", c.want, got)
			}
		})
	}
}

func TestSummaryNilStateIsSafe(t *testing.T) {
	got := Summary(nil)
	if got == "" || !strings.Contains(got, "no run") {
		t.Fatalf("Summary(nil) = %q, want an honest no-run message", got)
	}
}

func TestSpeakRejectsEmptyText(t *testing.T) {
	for _, text := range []string{"", " ", "\t\n", " \u00A0 "} {
		t.Run(strconv.Quote(text), func(t *testing.T) {
			dir := t.TempDir()
			out := filepath.Join(dir, "sub", "out.wav")
			err := Speak(text, out)
			if err == nil || err.Error() != "empty speech text" {
				t.Fatalf("error = %v, want 'empty speech text'", err)
			}
			if _, statErr := os.Stat(filepath.Join(dir, "sub")); !os.IsNotExist(statErr) {
				t.Fatalf("empty text should be rejected before creating directories: %v", statErr)
			}
			if _, statErr := os.Stat(out); !os.IsNotExist(statErr) {
				t.Fatalf("empty text should not create output: %v", statErr)
			}
		})
	}
}

func TestSpeakMissingFFmpeg(t *testing.T) {
	t.Setenv("PATH", t.TempDir()) // no ffmpeg on PATH
	dir := t.TempDir()
	out := filepath.Join(dir, "new", "deep", "out.wav")
	err := Speak("hello world", out)
	if err == nil || err.Error() != "ffmpeg not installed; written transcript available instead" {
		t.Fatalf("error = %v", err)
	}
	info, statErr := os.Stat(filepath.Dir(out))
	if statErr != nil || !info.IsDir() {
		t.Fatalf("MkdirAll should have created the output directory: %v", statErr)
	}
}

func TestSpeakOutputDirectoryFailure(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	dir := t.TempDir()
	blocker := filepath.Join(dir, "blocker")
	if err := os.WriteFile(blocker, []byte("file"), 0o644); err != nil {
		t.Fatal(err)
	}
	err := Speak("hello world", filepath.Join(blocker, "sub", "out.wav"))
	if err == nil {
		t.Fatal("expected error when output directory cannot be created")
	}
	if strings.Contains(err.Error(), "ffmpeg not installed") {
		t.Fatalf("directory failure should precede ffmpeg lookup: %v", err)
	}
}

func writeFakeFFmpeg(t *testing.T, script string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "ffmpeg"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestSpeakFFmpegFailureIncludesStderr(t *testing.T) {
	writeFakeFFmpeg(t, "#!/bin/sh\necho 'fake ffmpeg exploded' >&2\nexit 3\n")
	out := filepath.Join(t.TempDir(), "out.wav")
	err := Speak("hello world", out)
	if err == nil {
		t.Fatal("expected ffmpeg failure")
	}
	if !strings.HasPrefix(err.Error(), "ffmpeg flite: exit status 3:") || !strings.Contains(err.Error(), "fake ffmpeg exploded") {
		t.Fatalf("error = %q", err)
	}
}

func TestSpeakPassesTextViaTempFileAndCleansUp(t *testing.T) {
	dir := t.TempDir()
	argLog := filepath.Join(dir, "args.log")
	capture := filepath.Join(dir, "captured.txt")
	t.Setenv("ARGLOG", argLog)
	t.Setenv("CAPTURE", capture)
	writeFakeFFmpeg(t, `#!/bin/sh
{
  echo "$#"
  i=1
  for arg in "$@"; do
    printf '%s\t%s\n' "$i" "$arg"
    i=$((i+1))
  done
} > "$ARGLOG"
filter=${8#flite=textfile=}
cp "$filter" "$CAPTURE"
: > "${13}"
`)

	text := "Buy 2; rm -rf $HOME \"quoted\" && echo done — 日本語 😀\nsecond line"
	out := filepath.Join(dir, "nested", "deep", "out.wav")
	if err := Speak(text, out); err != nil {
		t.Fatalf("Speak: %v", err)
	}
	if info, err := os.Stat(out); err != nil || info.Size() != 0 {
		t.Fatalf("output file missing or non-empty: %v", err)
	}

	got, err := os.ReadFile(capture)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != text {
		t.Fatalf("text file content = %q, want %q", got, text)
	}

	logBytes, err := os.ReadFile(argLog)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(string(logBytes), "\n"), "\n")
	if len(lines) != 14 || lines[0] != "13" {
		t.Fatalf("arg log = %q", logBytes)
	}
	wantArgs := []string{"-y", "-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i", "", "-ac", "1", "-ar", "22050", out}
	for i, want := range wantArgs {
		prefix := strconv.Itoa(i+1) + "\t"
		if !strings.HasPrefix(lines[i+1], prefix) {
			t.Fatalf("arg %d line = %q, want prefix %q", i+1, lines[i+1], prefix)
		}
		gotArg := strings.TrimPrefix(lines[i+1], prefix)
		switch i {
		case 7:
			if !strings.HasPrefix(gotArg, "flite=textfile=") {
				t.Fatalf("filter arg = %q", gotArg)
			}
			filterPath := strings.TrimPrefix(gotArg, "flite=textfile=")
			if _, statErr := os.Stat(filterPath); !os.IsNotExist(statErr) {
				t.Fatalf("temporary text file was not removed: %v", statErr)
			}
		default:
			if gotArg != want {
				t.Fatalf("arg %d = %q, want %q", i+1, gotArg, want)
			}
		}
	}
}

func TestSpeakWithSimpleTextAndRelativeDirectory(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("ARGLOG", filepath.Join(dir, "args.log"))
	t.Setenv("CAPTURE", filepath.Join(dir, "captured.txt"))
	writeFakeFFmpeg(t, `#!/bin/sh
echo "$#" > "$ARGLOG"
filter=${8#flite=textfile=}
cp "$filter" "$CAPTURE"
: > "${13}"
`)
	if err := Speak("Oat milk", filepath.Join(dir, "out.wav")); err != nil {
		t.Fatalf("Speak: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(dir, "captured.txt"))
	if err != nil || string(got) != "Oat milk" {
		t.Fatalf("captured = %q, err = %v", got, err)
	}
	args, err := os.ReadFile(filepath.Join(dir, "args.log"))
	if err != nil || string(args) != "13\n" {
		t.Fatalf("arg count = %q, err = %v", args, err)
	}
}
