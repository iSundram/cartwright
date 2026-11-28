//go:build !cdp

package world

import (
	"errors"
)

func newCDP(string) (World, error) {
	return nil, errors.New("CDP world requires: go build -tags cdp (and CARTWRIGHT_WORLD=cdp, Chromium listening on :9222)")
}
