package tests

import (
	"os/exec"
	"strings"
	"testing"
)

func cli(args ...string) (string, error) {
	full := append([]string{"run", "./cmd/cartwright"}, args...)
	cmd := exec.Command("go", full...)
	cmd.Dir = ".."
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func TestCLIReadsCommittedReceipts(t *testing.T) {
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"verify", "--strict", "traces/demo/run.jsonl"}, "invariants: PASS"},
		{[]string{"replay", "traces/demo/run.jsonl"}, "events"},
		{[]string{"compare", "traces/demo/run.jsonl", "traces/demo/cdp.jsonl"}, "true"},
		{[]string{"explain", "traces/demo/run.jsonl", "57"}, `"seq": 57`},
	}
	for _, c := range cases {
		out, err := cli(c.args...)
		if err != nil {
			t.Fatalf("%v failed: %v\n%s", c.args, err, out)
		}
		if !strings.Contains(out, c.want) {
			t.Fatalf("%v: expected %q in output:\n%s", c.args, c.want, out)
		}
	}
}
