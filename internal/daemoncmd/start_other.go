//go:build !windows

package daemoncmd

import "errors"

func watchOrigin(func()) error { return errors.New("the daemon requires Origin on Windows") }
