package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/nats-io/nats.go"

	"github.com/efi0ng/agent-factory-tooling/internal/needsyou"
	"github.com/efi0ng/agent-factory-tooling/internal/needsyou/local"
	"github.com/efi0ng/agent-factory-tooling/internal/needsyou/relay"
	"github.com/efi0ng/agent-factory-tooling/internal/pool/client"
)

// callTimeout bounds one call to the service, so a service out of reach never holds a run.
const callTimeout = 15 * time.Second

// lazyBus reaches the service when a call needs it and again after it was lost, so watch outlives a broker restart.
type lazyBus struct {
	cfg  local.Config
	cred string
	// relayed, when set, is the service as a pod's work user reaches it: through root's relay, never with a login of its own.
	relayed *relay.Conn
	mu      sync.Mutex
	conn    *nats.Conn
}

func (b *lazyBus) client() (needsyou.Client, error) {
	if b.relayed != nil {
		return needsyou.Client{Conn: b.relayed, Kind: b.cfg.Kind(), Name: b.cfg.Name()}, nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.conn == nil || b.conn.IsClosed() {
		conn, err := client.Connect(b.cfg.Broker.URL, b.cred, "needs-you")
		if err != nil {
			return needsyou.Client{}, fmt.Errorf("the broker could not be reached: %w", err)
		}
		b.conn = conn
	}
	return needsyou.Client{Conn: b.conn, Kind: b.cfg.Kind(), Name: b.cfg.Name()}, nil
}

func (b *lazyBus) Close() {
	if b.conn != nil {
		b.conn.Close()
	}
}

func call[T any](ctx context.Context, b *lazyBus, f func(context.Context, needsyou.Client) (T, error)) (T, error) {
	c, err := b.client()
	if err != nil {
		var zero T
		return zero, err
	}
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	return f(ctx, c)
}

func (b *lazyBus) Put(ctx context.Context, q []needsyou.Question) (needsyou.Reply, error) {
	return call(ctx, b, func(ctx context.Context, c needsyou.Client) (needsyou.Reply, error) { return c.Put(ctx, q) })
}

func (b *lazyBus) Collect(ctx context.Context) ([]needsyou.Answer, error) {
	return call(ctx, b, func(ctx context.Context, c needsyou.Client) ([]needsyou.Answer, error) { return c.Collect(ctx) })
}

func (b *lazyBus) Confirm(ctx context.Context, id string, delivered bool, reason string) error {
	_, err := call(ctx, b, func(ctx context.Context, c needsyou.Client) (struct{}, error) {
		return struct{}{}, c.Confirm(ctx, id, delivered, reason)
	})
	return err
}

func (b *lazyBus) List(ctx context.Context) ([]needsyou.SourceView, error) {
	return call(ctx, b, func(ctx context.Context, c needsyou.Client) ([]needsyou.SourceView, error) { return c.List(ctx) })
}

// stdin is where `sync --bus-stdio` reads the relay's replies (a test replaces it).
var stdin io.Reader = os.Stdin

// computer is what the four commands share: the file's settings and the service.
type computer struct {
	cfg         local.Config
	store       local.Store
	bus         *lazyBus
	path, creds string // the file and the login as given, for the watcher started from here
}

func openComputer(flags *flag.FlagSet, args []string) (*computer, error) {
	config := flags.String("config", "", "this computer's needs-you file")
	credentials := flags.String("credentials", "", "the broker login (default: broker.credentials_file)")
	if err := flags.Parse(args); err != nil {
		return nil, usageError(err.Error())
	}
	if *config == "" {
		return nil, usageError("--config is needed")
	}
	cfg, err := local.LoadComputerConfig(*config)
	if err != nil {
		return nil, err
	}
	if *credentials == "" {
		*credentials = cfg.Broker.CredentialsFile
	}
	return &computer{cfg: cfg, store: local.Store{Dir: cfg.StateDir}, bus: &lazyBus{cfg: cfg, cred: *credentials}, path: *config, creds: *credentials}, nil
}

func splitOnly(only string) []string {
	if only == "" {
		return nil
	}
	return strings.Split(only, ",")
}

func (c *computer) syncer(only []string, log *slog.Logger) *local.Syncer {
	run := local.ExecRunner{}
	return &local.Syncer{Source: c.cfg.Source, Store: c.store, Bus: c.bus, HC: local.HCCommand{Run: run}, Readers: local.Readers(run),
		Run: run, PRs: c.cfg.PRs, Only: only, Log: log}
}

func printJSON(out io.Writer, v any) error { return json.NewEncoder(out).Encode(v) }

func syncCommand(ctx context.Context, args []string, out, errs io.Writer) error {
	flags := flag.NewFlagSet("sync", flag.ContinueOnError)
	flags.SetOutput(errs)
	only := flags.String("only", "", "limit it to these terminals (addresses or names), comma-separated")
	busStdio := flags.Bool("bus-stdio", false, "a pod: send the requests as lines on the output and read the replies from the input, for `cistore needs-you` to forward; no list is printed")
	c, err := openComputer(flags, args)
	if err != nil {
		return err
	}
	defer c.bus.Close()
	if *busStdio {
		c.bus.relayed = relay.New(stdin, out)
		out = io.Discard // the output is the relay's
	}
	s := c.syncer(splitOnly(*only), slog.New(slog.NewTextHandler(errs, nil)))
	merged, deliver, err := s.Sync(ctx)
	if err != nil {
		return err
	}
	if err := printJSON(out, merged); err != nil {
		return err
	}
	if deliver != nil {
		deliver(ctx) // the list is out; the typing may wait for the owner's draft
	}
	return nil
}

func listCommand(ctx context.Context, args []string, out, errs io.Writer) error {
	c, err := openComputer(flag.NewFlagSet("list", flag.ContinueOnError), args)
	if err != nil {
		return err
	}
	defer c.bus.Close()
	merged, err := local.Read(ctx, c.bus, c.store)
	if err != nil {
		return err
	}
	return printJSON(out, merged)
}

func answerCommand(ctx context.Context, args []string, out, errs io.Writer) error {
	flags := flag.NewFlagSet("answer", flag.ContinueOnError)
	flags.SetOutput(errs)
	in := needsyou.AnswerIn{}
	flags.StringVar(&in.Source, "source", "", "the source whose question it is: pc.<computer> or pod.<id>")
	flags.StringVar(&in.Session, "session", "", "the question's session")
	flags.StringVar(&in.AgentKey, "key", "", "the question's key")
	flags.StringVar(&in.Rev, "rev", "", "the question's revision, as the list showed it")
	flags.StringVar(&in.Text, "text", "", "the answer; - reads it from the input")
	flags.BoolVar(&in.Dismiss, "dismiss", false, "clear the question without typing anything (no --text)")
	c, err := openComputer(flags, args)
	if err != nil {
		return err
	}
	defer c.bus.Close()
	if in.Source == "" || in.Session == "" || in.AgentKey == "" || in.Rev == "" || (in.Text == "") == !in.Dismiss {
		return usageError("--source, --session, --key, --rev and one of --text and --dismiss are all needed")
	}
	if in.Text == "-" {
		data, err := io.ReadAll(os.Stdin)
		if err != nil {
			return err
		}
		in.Text = strings.TrimRight(string(data), "\r\n")
	}
	reply, err := call(ctx, c.bus, func(ctx context.Context, cl needsyou.Client) (needsyou.Reply, error) { return cl.Answer(ctx, in) })
	if err != nil {
		// The answer was not taken: say so with the last list and its time, so the tab shows what it can.
		last, _ := local.Read(ctx, c.bus, c.store)
		_ = printJSON(out, map[string]any{"ok": false, "error": err.Error(), "last": last})
		return err
	}
	return printJSON(out, reply)
}

// watchCommand starts the watcher detached and returns, or with --foreground is the watcher. One runs on a computer.
func watchCommand(ctx context.Context, args []string, out, errs io.Writer) error {
	flags := flag.NewFlagSet("watch", flag.ContinueOnError)
	flags.SetOutput(errs)
	foreground := flags.Bool("foreground", false, "run here instead of starting it in the background")
	only := flags.String("only", "", "limit it to these terminals (addresses or names), comma-separated")
	c, err := openComputer(flags, args)
	if err != nil {
		return err
	}
	defer c.bus.Close()
	lock, held, err := c.store.TryLock("watch.lock")
	if err != nil {
		return err
	}
	if held {
		fmt.Fprintln(out, "needs-you watch is already running")
		return nil
	}
	if !*foreground {
		lock.Release() // the one we start takes it
		logPath := filepath.Join(c.cfg.StateDir, "watch.log")
		pid, err := local.StartDetached(append([]string{"watch", "--foreground", "--config", c.path, "--only", *only}, credentialsArg(c.creds)...), logPath)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "needs-you watch started (process %d); its log is %s\n", pid, logPath)
		return nil
	}
	defer lock.Release()
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	var replaced func() bool
	if exe, err := os.Executable(); err == nil {
		replaced = local.ExecutableReplaced(exe)
	}
	c.syncer(splitOnly(*only), slog.New(slog.NewTextHandler(errs, nil))).Watch(ctx, local.WatchEvery, func(local.Merged) {}, replaced)
	return nil
}

func credentialsArg(c string) []string {
	if c == "" {
		return nil
	}
	return []string{"--credentials", c}
}
