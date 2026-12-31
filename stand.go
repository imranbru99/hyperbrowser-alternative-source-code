package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/imranbru99/hyperbrowser-alternative-source-code/internal/guard"
	"github.com/imranbru99/hyperbrowser-alternative-source-code/internal/stand"
)

// runStand is "server stand": the program for a machine whose browsers are lent out.
func runStand(args []string) error {
	f := flag.NewFlagSet("stand", flag.ExitOnError)
	home, _ := os.UserHomeDir()
	c := stand.Config{}
	f.StringVar(&c.Server, "server", "", "address of the server, such as https://browsers.example.com")
	token := f.String("token", "", "token of this machine; better given as the variable CABSTAND_TOKEN, where other users do not see it")
	f.StringVar(&c.Dir, "dir", filepath.Join(home, ".cabstand"), "folder for the profiles of running sessions; everything in it is deleted after a session")
	f.StringVar(&c.Chrome, "chrome", "", "path of Chrome or Chromium, if it is not found by itself")
	f.IntVar(&c.Capacity, "browsers", 3, "how many browsers may run at once")
	f.Int64Var(&c.MemoryMB, "memory", 2000, "megabytes one browser may use before it is closed (Linux)")
	private := f.String("allow-private", "", "private addresses that browsers may open, such as shop.internal:8080, separated by commas")
	f.BoolVar(&c.NoSandbox, "no-sandbox", false, "start Chrome without its own sandbox; only inside a container that has no other way")
	f.StringVar(&c.Ports, "ports", "", "local ports for the gates of the sessions, such as 9890-9899; any free ones if empty")
	_ = f.Parse(args)
	if f.NArg() > 0 {
		return fmt.Errorf("%q was not understood; see: server stand -h", f.Arg(0))
	}
	if c.Token = os.Getenv("CABSTAND_TOKEN"); *token != "" {
		c.Token = *token
	}
	if c.Server == "" || c.Token == "" {
		return fmt.Errorf("a stand needs -server and the token of this machine in CABSTAND_TOKEN; a manager creates it under Machines")
	}
	var err error
	if c.Private, err = guard.ParseSites(*private); err != nil {
		return err
	}
	s, err := stand.New(c)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return s.Run(ctx)
}
