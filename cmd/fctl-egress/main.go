// Command fctl-egress is fctl's egress proxy (internal/egress). fctl starts
// it in its own container for each network policy in a run; it is not meant
// to be run by hand.
//
//	fctl-egress [-config /etc/fctl-egress/config.json]   serve
//	fctl-egress health [-addr 127.0.0.1:3129]             check a running proxy
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/ringmaster217/fctl/internal/egress"
)

// ConfigPath is where fctl copies the configuration before starting the
// container.
const ConfigPath = "/etc/fctl-egress/config.json"

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	if len(args) > 0 && args[0] == "health" {
		fs := flag.NewFlagSet("health", flag.ContinueOnError)
		addr := fs.String("addr", egress.DefaultHealth, "health endpoint")
		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		st, err := egress.CheckHealth(ctx, *addr)
		if err != nil {
			fmt.Fprintln(os.Stderr, "fctl-egress:", err)
			return 1
		}
		_ = json.NewEncoder(os.Stdout).Encode(st)
		return 0
	}
	fs := flag.NewFlagSet("fctl-egress", flag.ContinueOnError)
	path := fs.String("config", ConfigPath, "configuration file")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	c, err := egress.LoadConfig(*path)
	if err != nil {
		fmt.Fprintln(os.Stderr, "fctl-egress:", err)
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	if err := egress.Serve(ctx, c, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "fctl-egress:", err)
		return 1
	}
	return 0
}
