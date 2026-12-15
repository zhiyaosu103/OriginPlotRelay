//go:build !windows

package daemoncmd

import (
	"context"
	"errors"
)

func autoStarter(string) func(context.Context) error {
	return func(context.Context) error { return errors.New("automatic daemon startup requires Windows") }
}
