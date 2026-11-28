//go:build !cdp

package tests

import (
	"strings"
	"testing"

	"github.com/iSundram/cartwright/internal/world"
)

func TestCDPStubFailsLoudlyWithoutBuildTag(t *testing.T) {
	_, err := world.New("cdp", "")
	if err == nil {
		t.Fatal("cdp mode must fail clearly without -tags cdp")
	}
	if !strings.Contains(err.Error(), "-tags cdp") {
		t.Fatalf("error should tell the operator how to enable it: %v", err)
	}
}
