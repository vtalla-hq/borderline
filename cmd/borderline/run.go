package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"google.golang.org/grpc"

	"github.com/vtalla-hq/borderline/internal/collector"
	"github.com/vtalla-hq/borderline/internal/guard"
	"github.com/vtalla-hq/borderline/internal/match"
	"github.com/vtalla-hq/borderline/internal/model"
	"github.com/vtalla-hq/borderline/internal/mtls"
	"github.com/vtalla-hq/borderline/internal/people"
	"github.com/vtalla-hq/borderline/internal/store"
)

const guardInterval = 30 * time.Second

type runOptions struct {
	namespace, kubeconfig, databaseURL string
	listen                             string
	tls                                mtls.Files
	people                             int
	peopleOut, matcher, reportOut      string
	duration, sensorTimeout, settle    time.Duration
	output                             outputOptions
	command                            []string
}

// outputOptions are shared by run and report.
type outputOptions struct {
	summaryOut, baseline string
	check                bool
}

func (o *outputOptions) add(fs *flag.FlagSet) {
	fs.StringVar(&o.summaryOut, "summary-out", "", "also write a short JSON summary here")
	fs.StringVar(&o.baseline, "baseline", "", "file listing accepted leaks")
	fs.BoolVar(&o.check, "check", false, "exit 4 on a new leak, 5 if the result is incomplete")
}

func (a app) run(ctx context.Context, args []string) (int, error) {
	var o runOptions
	fs := a.flags("run")
	fs.StringVar(&o.namespace, "namespace", "", "namespace to test (required)")
	fs.StringVar(&o.kubeconfig, "kubeconfig", "", "kubeconfig file (default: in-cluster, then the usual places)")
	fs.StringVar(&o.databaseURL, "database-url", "", "PostgreSQL URL (default $BORDERLINE_DATABASE_URL)")
	fs.StringVar(&o.listen, "listen", "127.0.0.1:7443", "collector address")
	fs.StringVar(&o.tls.Cert, "tls-cert", "", "collector certificate")
	fs.StringVar(&o.tls.Key, "tls-key", "", "collector key")
	fs.StringVar(&o.tls.CA, "tls-client-ca", "", "CA that signs the sensors' certificates")
	fs.IntVar(&o.people, "people", 5, "how many fake people, 1 to 20")
	fs.StringVar(&o.peopleOut, "people-out", "people.json", "where to write the fake people")
	fs.StringVar(&o.matcher, "matcher", match.DecoderName, "decoder, or plaintext to compare with a simple search")
	fs.DurationVar(&o.duration, "duration", 0, "how long to run without a command (0: until interrupted)")
	fs.DurationVar(&o.sensorTimeout, "sensor-timeout", 30*time.Second, "how long to wait for the sensors")
	fs.DurationVar(&o.settle, "settle", 5*time.Second, "how long to wait for late traffic")
	fs.StringVar(&o.reportOut, "report-out", "report.json", "where to write the report")
	o.output.add(fs)
	if err := parse(fs, args); err != nil {
		return 0, err
	}
	o.command = fs.Args()
	switch {
	case o.namespace == "":
		return 0, usageError{errors.New("--namespace is required")}
	case o.people < 1 || o.people > people.MaxPeople:
		return 0, usageError{fmt.Errorf("--people must be 1 to %d", people.MaxPeople)}
	case o.matcher != match.PlaintextName && o.matcher != match.DecoderName:
		return 0, usageError{fmt.Errorf("--matcher must be %s or %s", match.PlaintextName, match.DecoderName)}
	case o.duration != 0 && len(o.command) > 0:
		return 0, usageError{errors.New("--duration can't be used with a command")}
	}

	// The guard comes before the database, the socket and everything else.
	namespaces, err := a.namespaces(o.kubeconfig)
	if err != nil {
		return 0, err
	}
	pass, err := guard.Check(ctx, namespaces, o.namespace)
	if err != nil {
		return 0, err
	}

	// Find other problems before creating a run.
	baseline, err := readBaseline(o.output.baseline)
	if err != nil {
		return 0, err
	}
	if _, err := match.New(o.matcher, nil); err != nil {
		return 0, err
	}
	creds, err := mtls.Server(o.listen, o.tls)
	if err != nil {
		return 0, err
	}
	locator, err := newLocator()
	if err != nil {
		return 0, err
	}
	st, err := openStore(ctx, o.databaseURL)
	if err != nil {
		return 0, err
	}
	defer st.Close()

	file, err := st.CreateRun(ctx, pass.Namespace(), o.matcher, o.people)
	if err != nil {
		return 0, err
	}
	_, _ = fmt.Fprintf(a.stderr, "run %s in namespace %s\n", file.RunID, pass.Namespace())

	serve := func() error {
		markers, err := st.Markers(ctx, file.RunID)
		if err != nil {
			return err
		}
		matcher, err := match.New(o.matcher, markers)
		if err != nil {
			return err
		}
		server, err := collector.New(pass, file.RunID, st, matcher, locator)
		if err != nil {
			return err
		}
		if err := a.write(o.peopleOut, file.Write); err != nil {
			return err
		}
		listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", o.listen)
		if err != nil {
			return err
		}
		return a.watch(ctx, o, namespaces, pass, file.RunID, server, server.GRPC(creds), listener)
	}
	runErr := serve()

	// An interrupt ends the run, but the result must still be saved.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	status := "finished"
	if runErr != nil {
		status = "failed"
	}
	if err := st.FinishRun(ctx, file.RunID, status); err != nil {
		return 0, errors.Join(runErr, err)
	}
	report, err := st.Report(ctx, file.RunID)
	if err != nil {
		return 0, errors.Join(runErr, err)
	}
	code, err := a.output(report, o.output, baseline, o.reportOut, formats["json"])
	return code, errors.Join(runErr, err)
}

// watch serves the sensors until the command, the duration or an interrupt ends the run.
func (a app) watch(ctx context.Context, o runOptions, namespaces guard.NamespaceReader, pass guard.Pass, runID string, server *collector.Server, g *grpc.Server, l net.Listener) error {
	interrupted := ctx.Done()
	// stop(err) ends the run early because of err.
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	_, _ = fmt.Fprintf(a.stderr, "collector listening on %s\n", l.Addr())
	go func() {
		if err := g.Serve(l); err != nil {
			stop(fmt.Errorf("collector: %w", err))
		}
	}()
	defer shutdown(g)
	go func() {
		if err := guard.Watch(ctx, namespaces, pass, guardInterval); err != nil {
			g.Stop() // stop reading traffic at once
			stop(err)
		}
	}()

	select {
	case <-server.Ready():
	case <-ctx.Done():
	case <-time.After(o.sensorTimeout):
		_, _ = fmt.Fprintln(a.stderr, "warning: not all sensors connected; the report will be incomplete unless they do")
	}

	if len(o.command) > 0 {
		if err := a.drive(ctx, o, runID, l.Addr().String()); err != nil {
			if cause := context.Cause(ctx); cause != nil {
				return cause
			}
			return fmt.Errorf("drive command: %w", err)
		}
	} else {
		var timeUp <-chan time.Time
		if o.duration > 0 {
			timeUp = time.After(o.duration)
		}
		select {
		case <-timeUp:
		case <-ctx.Done():
		}
	}
	select {
	case <-time.After(o.settle):
	case <-ctx.Done():
	}
	select {
	case <-interrupted:
		return nil // the normal way to end a run that has no command
	default:
		return context.Cause(ctx)
	}
}

func (a app) drive(ctx context.Context, o runOptions, runID, address string) error {
	peopleFile, err := filepath.Abs(o.peopleOut)
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, o.command[0], o.command[1:]...) //nolint:gosec // the user asked to run this
	cmd.Stdout, cmd.Stderr = a.stderr, a.stderr
	cmd.WaitDelay = 5 * time.Second
	cmd.Env = append(os.Environ(), "BORDERLINE_RUN_ID="+runID, "BORDERLINE_PEOPLE_FILE="+peopleFile, "BORDERLINE_COLLECTOR="+address)
	return cmd.Run()
}

// shutdown lets captures in progress finish, but not for ever.
func shutdown(g *grpc.Server) {
	timer := time.AfterFunc(10*time.Second, g.Stop)
	defer timer.Stop()
	g.GracefulStop()
}

func (a app) report(ctx context.Context, args []string) (int, error) {
	var o outputOptions
	fs := a.flags("report")
	runID := fs.String("run", "", "run ID (required)")
	databaseURL := fs.String("database-url", "", "PostgreSQL URL (default $BORDERLINE_DATABASE_URL)")
	format := fs.String("format", "json", "output format")
	out := fs.String("out", "", "file to write (default stdout)")
	o.add(fs)
	if err := parse(fs, args); err != nil {
		return 0, err
	}
	render, ok := formats[*format]
	switch {
	case fs.NArg() > 0:
		return 0, usageError{fmt.Errorf("unexpected argument %q", fs.Arg(0))}
	case !ok:
		return 0, usageError{fmt.Errorf("unknown format %q", *format)}
	}
	if _, _, err := people.ParseRunID(*runID); err != nil {
		return 0, usageError{fmt.Errorf("--run: %w", err)}
	}
	baseline, err := readBaseline(o.baseline)
	if err != nil {
		return 0, err
	}
	st, err := openStore(ctx, *databaseURL)
	if err != nil {
		return 0, err
	}
	defer st.Close()
	rep, err := st.Report(ctx, *runID)
	if err != nil {
		return 0, err
	}
	return a.output(rep, o, baseline, *out, render)
}

// output writes the report and summary, and picks the exit code.
func (a app) output(r model.Report, o outputOptions, b model.Baseline, path string, render func(model.Report, io.Writer) error) (int, error) {
	b.Apply(&r)
	if err := a.write(path, func(w io.Writer) error { return render(r, w) }); err != nil {
		return 0, err
	}
	s := r.Summary()
	if o.summaryOut != "" {
		if err := a.write(o.summaryOut, func(w io.Writer) error { return json.NewEncoder(w).Encode(s) }); err != nil {
			return 0, err
		}
	}
	_, _ = fmt.Fprintf(a.stderr, "%s: %d leak(s), %d new, %d unreadable\n", s.Verdict, s.Leaks, s.NewLeaks, s.Unreadable)
	switch {
	case !o.check:
		return exitOK, nil
	case s.NewLeaks > 0:
		return exitNewLeak, nil
	case len(r.IncompleteReasons) > 0:
		return exitIncomplete, nil
	}
	return exitOK, nil
}

func readBaseline(path string) (model.Baseline, error) {
	if path == "" {
		return model.Baseline{}, nil
	}
	f, err := os.Open(path) //nolint:gosec // the user names the file
	if err != nil {
		return model.Baseline{}, err
	}
	defer func() { _ = f.Close() }()
	return model.ReadBaseline(f)
}

// openStore reads the environment itself, so that -h never prints a database password.
func openStore(ctx context.Context, url string) (*store.Store, error) {
	if url == "" {
		url = os.Getenv("BORDERLINE_DATABASE_URL")
	}
	if url == "" {
		return nil, usageError{errors.New("set --database-url or BORDERLINE_DATABASE_URL")}
	}
	return store.Open(ctx, url)
}
