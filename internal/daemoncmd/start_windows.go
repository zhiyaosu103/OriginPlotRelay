package daemoncmd

import (
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"

	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

func autoStarter(address string) func(context.Context) error {
	var mu sync.Mutex
	return func(ctx context.Context) error {
		mu.Lock()
		defer mu.Unlock()
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		// Another proxy or the Origin hook may already have won the bind.
		listener, err := net.Listen("tcp4", address)
		if err == nil {
			listener.Close()
			exe, err := os.Executable()
			if err != nil {
				return err
			}
			cmd := exec.Command(exe, "daemon", "--listen", address)
			cmd.Dir = filepath.Dir(exe)
			cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
			// Nil stdio prevents the daemon from keeping harness pipes open.
			if err := cmd.Start(); err != nil {
				return err
			}
			if err := cmd.Process.Release(); err != nil {
				return err
			}
		}
		dialer := net.Dialer{Timeout: 150 * time.Millisecond}
		for {
			conn, err := dialer.DialContext(ctx, "tcp4", address)
			if err == nil {
				conn.Close()
				return nil
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(50 * time.Millisecond):
			}
		}
	}
}
