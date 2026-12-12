package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"

	"origin-mcp/pkg/catalog"
)

func main() {
	root := flag.String("root", ".", "repository root containing catalog sources")
	output := flag.String("output", "catalog/data/origin-2027.sqlite", "new SQLite output file")
	flag.Parse()
	if flag.NArg() != 0 {
		flag.Usage()
		os.Exit(2)
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	if err := catalog.BuildFromSources(ctx, *root, *output); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Println(*output)
}
