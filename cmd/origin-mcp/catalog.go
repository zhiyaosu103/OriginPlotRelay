package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"os"
	"os/signal"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	catalogdata "origin-mcp/catalog/data"
	"origin-mcp/pkg/catalog"
	"origin-mcp/pkg/catalogmcp"
)

func serveCatalog(args []string, output, diagnostics io.Writer) error {
	options := flag.NewFlagSet("serve-catalog", flag.ContinueOnError)
	options.SetOutput(diagnostics)
	path := options.String("catalog", "", "alternative version 1 SQLite catalog (defaults to the embedded catalog)")
	if err := options.Parse(args); err != nil {
		return err
	}
	if options.NArg() != 0 {
		return errors.New("unexpected positional argument")
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	var database *catalog.Catalog
	var err error
	if *path == "" {
		database, err = catalogdata.Open(ctx)
	} else {
		database, err = catalog.Open(ctx, *path)
	}
	if err != nil {
		return err
	}
	server := mcp.NewServer(&mcp.Implementation{Name: "origin-mcp-catalog", Version: "11.0.0"}, &mcp.ServerOptions{
		Capabilities: &mcp.ServerCapabilities{Tools: &mcp.ToolCapabilities{}, Resources: &mcp.ResourceCapabilities{}},
	})
	catalogmcp.Register(server, database, nil)
	err = server.Run(ctx, &mcp.IOTransport{Reader: os.Stdin, Writer: writer{output}})
	return errors.Join(err, database.Close())
}

type writer struct{ io.Writer }

func (writer) Close() error { return nil }
