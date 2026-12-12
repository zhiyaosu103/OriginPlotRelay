//go:build !windows

package gate

import "path/filepath"

func resolveExisting(path string) (string, error) {
	return filepath.EvalSymlinks(path)
}
