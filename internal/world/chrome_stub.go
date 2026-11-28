//go:build !chrome

package world

import (
	"errors"
)

func newChrome(string) (World, error) {
	return nil, errors.New("chromium world requires: go build -tags chrome (and CARTWRIGHT_WORLD=chrome)")
}
