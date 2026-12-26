// Command borderline plants fake customers in a test application and reports which of
// their details left the cluster. Use it only on systems you control.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/vtalla-hq/borderline/internal/guard"
	"github.com/vtalla-hq/borderline/internal/people"
)

// Exit codes, as listed in docs/CONTRACT.md.
const (
	exitOK         = 0
	exitError      = 1
	exitUsage      = 2
	exitRefused    = 3
	exitNewLeak    = 4
	exitIncomplete = 5
)

const usage = `Borderline plants fake customers in a test app and reports what leaves the cluster.

It reads decrypted traffic. Use it only on systems you control.

  borderline run     run a test (needs a namespace labelled ` + guard.Label + `=true)
  borderline report  print the report of an earlier run
  borderline people  generate fake people without running a test

Run any command with -h for its flags.
`

// app holds what tests replace.
type app struct {
	stdout, stderr io.Writer
	namespaces     func(kubeconfig string) (guard.NamespaceReader, error)
}

// usageError marks mistakes in the command line.
type usageError struct{ error }

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	// After one interrupt, go back to the default so another one ends the program at once.
	context.AfterFunc(ctx, stop)
	a := app{os.Stdout, os.Stderr, guard.FromKubeconfig}
	os.Exit(a.main(ctx, os.Args[1:]))
}

func (a app) main(ctx context.Context, args []string) int {
	if len(args) == 0 {
		_, _ = fmt.Fprint(a.stderr, usage)
		return exitUsage
	}
	commands := map[string]func(context.Context, []string) (int, error){
		"run": a.run, "report": a.report, "people": a.people,
	}
	command, ok := commands[args[0]]
	if !ok {
		if args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
			_, _ = fmt.Fprint(a.stdout, usage)
			return exitOK
		}
		_, _ = fmt.Fprintf(a.stderr, "unknown command %q\n\n%s", args[0], usage)
		return exitUsage
	}
	code, err := command(ctx, args[1:])
	var bad usageError
	switch {
	case err == nil:
		return code
	case errors.Is(err, flag.ErrHelp):
		return exitOK
	case errors.Is(err, guard.ErrRefused):
		code = exitRefused
	case errors.As(err, &bad):
		code = exitUsage
	default:
		code = exitError
	}
	_, _ = fmt.Fprintln(a.stderr, "borderline:", err)
	return code
}

func (a app) flags(name string) *flag.FlagSet {
	fs := flag.NewFlagSet("borderline "+name, flag.ContinueOnError)
	fs.SetOutput(a.stderr)
	return fs
}

func parse(fs *flag.FlagSet, args []string) error {
	err := fs.Parse(args)
	if err != nil && !errors.Is(err, flag.ErrHelp) {
		return usageError{err}
	}
	return err
}

func (a app) people(_ context.Context, args []string) (int, error) {
	fs := a.flags("people")
	count := fs.Int("count", 5, "how many people, 1 to 20")
	runID := fs.String("run-id", "", "run ID, such as r042-9f3ac1d2 (random if empty)")
	out := fs.String("out", "", "file to write (default stdout)")
	if err := parse(fs, args); err != nil {
		return 0, err
	}
	if fs.NArg() > 0 {
		return 0, usageError{fmt.Errorf("unexpected argument %q", fs.Arg(0))}
	}
	if *runID == "" {
		id, err := people.RandomRunID()
		if err != nil {
			return 0, err
		}
		*runID = id
	}
	f, err := people.Generate(*runID, *count)
	if err != nil {
		return 0, usageError{err}
	}
	return exitOK, a.write(*out, f.Write)
}

// write sends output to a file, or to stdout if path is empty.
func (a app) write(path string, to func(io.Writer) error) (err error) {
	if path == "" {
		return to(a.stdout)
	}
	f, err := os.Create(path) //nolint:gosec // the user names the file
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	return to(f)
}
