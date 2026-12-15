package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"origin-mcp/internal/daemoncmd"
	"origin-mcp/pkg/bridge"
)

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string, output, diagnostics io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: origin-mcp <status|doctor [--ping-origin]|stop|stdio|daemon|serve-catalog> [options]")
	}
	command, args := args[0], args[1:]
	if command == "stdio" {
		return daemoncmd.Stdio(args, os.Stdin, output, diagnostics)
	}
	if command == "serve-catalog" {
		return serveCatalog(args, output, diagnostics)
	}
	if command == "daemon" {
		return daemoncmd.Run(args, os.Stdin, output, diagnostics)
	}
	switch command {
	case "status", "doctor", "stop":
	default:
		return fmt.Errorf("unknown command %q", command)
	}
	options := flag.NewFlagSet(command, flag.ContinueOnError)
	options.SetOutput(diagnostics)
	timeout := options.Duration("timeout", 5*time.Second, "bridge request timeout")
	handshake := options.String("handshake", "", "absolute path to bridge.json")
	var ping *bool
	var address *string
	if command == "doctor" {
		address = options.String("daemon", "127.0.0.1:8765", "loopback address for diagnostics")
		ping = options.Bool("ping-origin", false, "verify the in-process Origin runtime")
	}
	if err := options.Parse(args); err != nil {
		return err
	}
	if options.NArg() != 0 {
		return errors.New("unexpected positional argument")
	}
	client, err := bridge.New(*handshake, *timeout)
	if err != nil {
		return err
	}
	encoder := json.NewEncoder(output)
	encoder.SetIndent("", "  ")
	if command == "doctor" && !*ping {
		return doctor(client, *address, *timeout, encoder)
	}
	if command == "status" {
		lease, err := client.Status()
		if err != nil {
			return err
		}
		return encoder.Encode(lease)
	}
	method := "ping"
	if command == "stop" {
		method = "shutdown"
	}
	var result json.RawMessage
	if err := client.Call(context.Background(), method, nil, &result); err != nil {
		return err
	}
	return encoder.Encode(result)
}
