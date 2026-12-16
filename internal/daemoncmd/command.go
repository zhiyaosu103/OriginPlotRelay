package daemoncmd

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"time"

	catalogdata "origin-mcp/catalog/data"
	"origin-mcp/pkg/bridge"
	"origin-mcp/pkg/daemon"
)

const defaultAddress = "127.0.0.1:8765"

// Stdio serves one MCP session even while Origin is closed.
func Stdio(args []string, input io.ReadCloser, output, diagnostics io.Writer) error {
	flags := flag.NewFlagSet("stdio", flag.ContinueOnError)
	flags.SetOutput(diagnostics)
	scene := flags.String("scene", "plot", "core, data, plot or analysis")
	var root string
	flags.Func("workspace-root", "preauthorize one absolute local directory for this session", func(path string) error {
		if root != "" || path == "" || strings.ContainsAny(path, string(os.PathListSeparator)+`"`) {
			return errors.New("provide exactly one unquoted directory")
		}
		root = path
		return nil
	})
	address := flags.String("daemon", defaultAddress, "loopback daemon address")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("unexpected positional argument")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	db, err := catalogdata.Open(ctx)
	if err != nil {
		return err
	}
	defer db.Close()
	backend, err := bridge.New("", 30*time.Second)
	if err != nil {
		return err
	}
	service, err := daemon.New(ctx, db, backend, root)
	if err != nil {
		return err
	}
	return service.Stdio(ctx, *address, *scene, input, output)
}

// Run starts the HTTP daemon.
func Run(args []string, input io.ReadCloser, output, diagnostics io.Writer) error {
	flags := flag.NewFlagSet("daemon", flag.ContinueOnError)
	flags.SetOutput(diagnostics)
	listen := flags.String("listen", defaultAddress, "loopback address for the HTTP daemon")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("unexpected positional argument")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := daemon.LoopbackEndpoint(*listen, true); err != nil {
		return err
	}
	if err := watchOrigin(stop); err != nil {
		return err
	}
	listener, err := net.Listen("tcp4", *listen)
	if err != nil {
		return err
	}
	defer listener.Close()
	server := &http.Server{Handler: daemon.Coordinator(), ReadHeaderTimeout: 5 * time.Second}
	fmt.Fprintln(diagnostics, "Origin MCP listening on http://"+listener.Addr().String())
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdown); err != nil {
			_ = server.Close()
		}
		return nil
	}
}
