// Command ailang compiles projects described in markdown.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/CatalinDabuleanu/ai-language/internal/cli"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	os.Exit(cli.Run(ctx, os.Args[1:], os.Getenv, os.Stdout, os.Stderr))
}
