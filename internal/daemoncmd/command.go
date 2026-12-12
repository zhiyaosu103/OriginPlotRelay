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
	"time"

	catalogdata "origin-mcp/catalog/data"
	"origin-mcp/pkg/bridge"
	"origin-mcp/pkg/catalog"
	"origin-mcp/pkg/daemon"
)

const defaultAddress = "127.0.0.1:8765"

// Run starts the HTTP daemon or connects a stdio client to an existing daemon.
func Run(args []string, input io.ReadCloser, output, diagnostics io.Writer) error {
	flags := flag.NewFlagSet("daemon", flag.ContinueOnError)
	flags.SetOutput(diagnostics)
	listen := flags.String("listen", defaultAddress, "loopback address for the HTTP daemon")
	scene := flags.String("scene", "", "run a stdio proxy to core, data, plot or analysis")
	address := flags.String("daemon", defaultAddress, "loopback address of a running daemon for proxy mode")
	catalogPath := flags.String("catalog", "", "alternative read-only version 1 SQLite catalog")
	handshake := flags.String("handshake", "", "absolute Bridge handshake path")
	timeout := flags.Duration("bridge-timeout", 5*time.Second, "Origin Bridge call timeout")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("unexpected positional argument")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if *scene != "" {
		return daemon.Proxy(ctx, *address, *scene, input, output)
	}
	if err := daemon.LoopbackEndpoint(*listen, true); err != nil {
		return err
	}
	backend, err := bridge.New(*handshake, *timeout)
	if err != nil {
		return err
	}
	var db *catalog.Catalog
	if *catalogPath == "" {
		db, err = catalogdata.Open(ctx)
	} else {
		db, err = catalog.Open(ctx, *catalogPath)
	}
	if err != nil {
		return err
	}
	defer db.Close()
	service, err := daemon.New(ctx, db, backend, os.Getenv("ORIGIN_MCP_ALLOWED_ROOTS"))
	if err != nil {
		return err
	}
	listener, err := net.Listen("tcp4", *listen)
	if err != nil {
		return err
	}
	defer listener.Close()
	server := &http.Server{Handler: service.Handler(), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second}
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
