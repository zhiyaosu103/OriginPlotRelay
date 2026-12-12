//go:build !windows

package daemon

func confirmLocal(string) bool { return false }
