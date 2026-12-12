//go:build !windows

package main

import (
	"errors"
	"io"
)

func manageRegisteredApps(_ string, _ string, _ [2]string, _ bool, _ io.Writer) error {
	return errors.New("Origin App registration requires Windows")
}
