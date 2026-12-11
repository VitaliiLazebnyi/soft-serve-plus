package serve

import (
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/charmbracelet/soft-serve/cmd"

	"charm.land/log/v2"
	"github.com/charmbracelet/soft-serve/pkg/config"
	"github.com/charmbracelet/soft-serve/pkg/db"
	"github.com/charmbracelet/soft-serve/pkg/db/migrate"
	"github.com/charmbracelet/soft-serve/pkg/hooks"
	"github.com/charmbracelet/soft-serve/pkg/proto"
)

// When the server fails to start, "soft serve" still shuts it down and
// closes the database before returning the error: cobra skips the command's
// PersistentPostRunE, which closes it otherwise.
func TestServeStartErrorShutsDown(t *testing.T) {
	taken, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close() //nolint: errcheck

	t.Setenv("SOFT_SERVE_DATA_PATH", t.TempDir())
	cfg := config.DefaultConfig()
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	cfg.SSH.ListenAddr = loopbackAddr()
	cfg.Git.ListenAddr = loopbackAddr()
	cfg.HTTP.ListenAddr = taken.Addr().String()
	cfg.Stats.ListenAddr = loopbackAddr()

	ctx := context.Background()
	load, closed := testLoad(cfg)

	command := NewCommand(load)
	command.SetArgs([]string{})
	command.SetOut(io.Discard)
	command.SetErr(io.Discard)
	err = command.ExecuteContext(ctx)
	if err == nil || !strings.Contains(err.Error(), "HTTP server") {
		t.Fatalf("serve returned %v, want the HTTP server's listen error", err)
	}

	if !closed() {
		t.Fatal("serve left its database and log open")
	}
}

// When "soft serve" fails before the server starts, it still closes the
// database before returning the error: cobra skips the command's
// PersistentPostRunE, which closes it otherwise.
func TestServeEarlyErrorClosesDB(t *testing.T) {
	for _, tc := range []struct {
		name  string
		args  []string
		setup func(t *testing.T, cfg *config.Config)
		want  string
	}{
		{
			name: "write config file",
			setup: func(t *testing.T, cfg *config.Config) {
				// A config path that is a dangling symlink into a missing
				// directory does not exist and cannot be written.
				target := filepath.Join(t.TempDir(), "missing", "config.yaml")
				if err := os.Symlink(target, cfg.FilePath()); err != nil {
					t.Skipf("symlinks unsupported: %v", err)
				}
			},
			want: "write config file",
		},
		{
			name: "sync hooks",
			args: []string{"--sync-hooks"},
			setup: func(t *testing.T, cfg *config.Config) {
				// A repository whose directory is a file makes generating
				// its hooks fail.
				ctx := context.Background()
				dbx, err := db.Open(ctx, cfg.DB.Driver, cfg.DB.DataSource, db.Options{})
				if err != nil {
					t.Fatal(err)
				}
				defer dbx.Close() //nolint: errcheck
				if err := migrate.Migrate(ctx, dbx, cfg, nil); err != nil {
					t.Fatal(err)
				}
				if _, err := dbx.ExecContext(ctx, `INSERT INTO repos
					(name, project_name, description, private, mirror, hidden, user_id, updated_at)
					VALUES ('broken', '', '', false, false, false, 1, CURRENT_TIMESTAMP)`); err != nil {
					t.Fatal(err)
				}
				reposPath := filepath.Join(cfg.DataPath, "repos")
				if err := os.MkdirAll(reposPath, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(reposPath, "broken.git"), nil, 0o600); err != nil {
					t.Fatal(err)
				}
			},
			want: "initialize hooks",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("SOFT_SERVE_DATA_PATH", t.TempDir())
			cfg := config.DefaultConfig()
			if err := cfg.Validate(); err != nil {
				t.Fatal(err)
			}
			cfg.SSH.ListenAddr = loopbackAddr()
			cfg.Git.ListenAddr = loopbackAddr()
			cfg.HTTP.ListenAddr = loopbackAddr()
			cfg.Stats.ListenAddr = loopbackAddr()
			tc.setup(t, cfg)

			ctx := context.Background()
			load, closed := testLoad(cfg)

			command := NewCommand(load)
			command.SetArgs(append([]string{}, tc.args...))
			command.SetOut(io.Discard)
			command.SetErr(io.Discard)
			err := command.ExecuteContext(ctx)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("serve returned %v, want a %q error", err, tc.want)
			}

			if !closed() {
				t.Fatal("serve left its database and log open")
			}
		})
	}
}

// "soft serve" uses the config from the command context, the one the
// database and backend were set up with, for the hooks and log
// directories, the default config file and the repository hooks. It must
// not build a second config from the environment.
func TestServeUsesContextConfig(t *testing.T) {
	taken, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close() //nolint: errcheck

	envPath := t.TempDir()
	t.Setenv("SOFT_SERVE_DATA_PATH", envPath)
	cfg := config.DefaultConfig()
	cfg.DataPath = t.TempDir()
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	cfg.SSH.ListenAddr = loopbackAddr()
	cfg.Git.ListenAddr = loopbackAddr()
	cfg.HTTP.ListenAddr = taken.Addr().String()
	cfg.Stats.ListenAddr = loopbackAddr()

	ctx := context.Background()
	load, _ := testLoad(cfg)

	// A repository to generate hooks for.
	dbx, err := db.Open(ctx, cfg.DB.Driver, cfg.DB.DataSource, db.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := migrate.Migrate(ctx, dbx, cfg, nil); err != nil {
		t.Fatal(err)
	}
	_, err = dbx.ExecContext(ctx, `INSERT INTO repos
		(name, project_name, description, private, mirror, hidden, user_id, updated_at)
		VALUES ('repo1', '', '', false, false, false, 1, CURRENT_TIMESTAMP)`)
	if err != nil {
		t.Fatal(err)
	}
	if err := dbx.Close(); err != nil {
		t.Fatal(err)
	}
	// sync-hooks skips a repository without a directory.
	if err := os.MkdirAll(filepath.Join(cfg.DataPath, "repos", "repo1.git"), 0o700); err != nil {
		t.Fatal(err)
	}

	// Starting the HTTP server fails, after the directories and hooks are
	// set up.
	command := NewCommand(load)
	command.SetArgs([]string{"--sync-hooks"})
	command.SetOut(io.Discard)
	command.SetErr(io.Discard)
	err = command.ExecuteContext(ctx)
	if err == nil || !strings.Contains(err.Error(), "HTTP server") {
		t.Fatalf("serve returned %v, want the HTTP server's listen error", err)
	}

	for _, p := range []string{
		filepath.Join("hooks", "update.sample"),
		"log",
		"config.yaml",
		filepath.Join("repos", "repo1.git", "hooks", "update"),
	} {
		if _, err := os.Stat(filepath.Join(cfg.DataPath, p)); err != nil {
			t.Errorf("%s not created under the context data path: %v", p, err)
		}
	}
	// The sample hook is not run until it is renamed and made executable.
	if info, err := os.Stat(filepath.Join(cfg.DataPath, "hooks", "update.sample")); err == nil &&
		runtime.GOOS != "windows" && info.Mode()&0o111 != 0 {
		t.Errorf("update.sample mode = %v, want it not executable", info.Mode())
	}
	entries, err := os.ReadDir(envPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		t.Errorf("%s created under the environment data path", e.Name())
	}
}

// Each "soft serve" command starts with its flags at their defaults: a
// --sync-hooks given to one run does not carry over to the next.
func TestServeFlagsDoNotCarryOver(t *testing.T) {
	for _, tc := range []struct {
		name      string
		args      []string
		syncHooks bool
	}{
		{"sync hooks", []string{"--sync-hooks"}, true},
		{"no flags", []string{}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			taken, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer taken.Close() //nolint: errcheck

			t.Setenv("SOFT_SERVE_DATA_PATH", t.TempDir())
			cfg := config.DefaultConfig()
			if err := cfg.Validate(); err != nil {
				t.Fatal(err)
			}
			cfg.SSH.ListenAddr = loopbackAddr()
			cfg.Git.ListenAddr = loopbackAddr()
			cfg.HTTP.ListenAddr = taken.Addr().String()
			cfg.Stats.ListenAddr = loopbackAddr()

			ctx := context.Background()
			load, _ := testLoad(cfg)

			// A repository to generate hooks for.
			dbx, err := db.Open(ctx, cfg.DB.Driver, cfg.DB.DataSource, db.Options{})
			if err != nil {
				t.Fatal(err)
			}
			if err := migrate.Migrate(ctx, dbx, cfg, nil); err != nil {
				t.Fatal(err)
			}
			_, err = dbx.ExecContext(ctx, `INSERT INTO repos
				(name, project_name, description, private, mirror, hidden, user_id, updated_at)
				VALUES ('repo1', '', '', false, false, false, 1, CURRENT_TIMESTAMP)`)
			if err != nil {
				t.Fatal(err)
			}
			if err := dbx.Close(); err != nil {
				t.Fatal(err)
			}
			// sync-hooks skips a repository without a directory.
			if err := os.MkdirAll(filepath.Join(cfg.DataPath, "repos", "repo1.git"), 0o700); err != nil {
				t.Fatal(err)
			}

			// Starting the HTTP server fails, after the hooks are synced.
			command := NewCommand(load)
			command.SetArgs(tc.args)
			command.SetOut(io.Discard)
			command.SetErr(io.Discard)
			err = command.ExecuteContext(ctx)
			if err == nil || !strings.Contains(err.Error(), "HTTP server") {
				t.Fatalf("serve returned %v, want the HTTP server's listen error", err)
			}

			want := strconv.FormatBool(tc.syncHooks)
			if got := command.Flags().Lookup("sync-hooks").Value.String(); got != want {
				t.Errorf("--sync-hooks = %s, want %s", got, want)
			}
			_, err = os.Stat(filepath.Join(cfg.DataPath, "repos", "repo1.git", "hooks", "update"))
			if synced := err == nil; synced != tc.syncHooks {
				t.Errorf("repository hooks synced = %v, want %v (stat: %v)", synced, tc.syncHooks, err)
			}
		})
	}
}

// The server warns about each setting it ignores: a misspelt key and a
// removed setting, from the file or the environment.
func TestWarnIgnoredSettings(t *testing.T) {
	dp := t.TempDir()
	t.Setenv("SOFT_SERVE_DATA_PATH", dp)
	t.Setenv("SOFT_SERVE_CONFIG_LOCATION", "")
	t.Setenv("SOFT_SERVE_JOBS_LFS_SWEEP", "@daily")
	t.Setenv("SOFT_SERVE_DEFAULT_OBJECT_FROMAT", "sha256")
	if err := os.WriteFile(filepath.Join(dp, "config.yaml"), []byte("ssh:\n  max_sessions: 3\n  listen_adr: \":1\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	var buf strings.Builder
	warnIgnoredSettings(log.New(&buf), cfg)
	out := buf.String()
	for _, want := range []string{
		`ignoring unknown config key key=ssh.listen_adr line=3`,
		`ignoring removed setting; delete it from the config file setting=ssh.max_sessions set_by="line 2"`,
		`ignoring unknown environment variable variable=SOFT_SERVE_DEFAULT_OBJECT_FROMAT`,
		`ignoring removed setting; unset the variable setting=jobs.lfs_sweep set_by=SOFT_SERVE_JOBS_LFS_SWEEP`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("log lacks %q:\n%s", want, out)
		}
	}
}

// testLoad returns a Loader that gives cfg and a logger that discards, and
// a function that reports whether the Env opened with it was closed. An Env
// closes its log after its database.
func testLoad(cfg *config.Config) (cmd.Loader, func() bool) {
	var closed atomic.Bool
	load := func() (*config.Config, *log.Logger, func() error, error) {
		return cfg, log.New(io.Discard), func() error { closed.Store(true); return nil }, nil
	}
	return load, closed.Load
}

// testSignals returns the channels of notifySignals without registering them
// with the process, so a test sends the signals itself.
func testSignals() *signals {
	return &signals{term: make(chan os.Signal, 2), hup: make(chan os.Signal, 1)}
}

// A stop signal that has come, and the SIGHUPs, are taken between the
// start-up steps: SIGHUP is ignored, with a debug line, and the stop is
// reported once.
func TestSignalsStopRequested(t *testing.T) {
	var out strings.Builder
	logger := log.New(&out)
	logger.SetLevel(log.DebugLevel)
	sigs := testSignals()
	if sigs.stopRequested(logger, true) {
		t.Fatal("a stop was requested with no signal")
	}
	sigs.hup <- syscall.SIGHUP
	if sigs.stopRequested(logger, true) {
		t.Fatal("SIGHUP asked for a stop")
	}
	if len(sigs.hup) != 0 || !strings.Contains(out.String(), "ignoring SIGHUP") {
		t.Errorf("SIGHUP was not taken and logged: %d left, log %q", len(sigs.hup), out.String())
	}
	// After NewServer the SIGHUP stays for the reload.
	sigs.hup <- syscall.SIGHUP
	if sigs.stopRequested(logger, false) || len(sigs.hup) != 1 {
		t.Fatalf("a SIGHUP was taken or asked for a stop: %d left", len(sigs.hup))
	}
	sigs.term <- syscall.SIGTERM
	if !sigs.stopRequested(logger, true) {
		t.Fatal("SIGTERM did not ask for a stop")
	}
	if len(sigs.term) != 0 {
		t.Errorf("%d stop signals left", len(sigs.term))
	}
}

// A stop signal during the start-up leaves through the normal close path,
// with no error, before the next step runs and without the server ever
// serving: whether it is there from the start or comes while a step runs,
// which the log line of that step sends. A SIGHUP does not stop the start.
func TestServeStopsOnSignalWhileStarting(t *testing.T) {
	const (
		migrating = "running migration"          // written by the migrations
		built     = "cron job disabled"          // written by NewServer
		hooksStep = "skipping the hooks"         // written by InitializeHooks for the repository below
		synced    = "ignored initial_admin_keys" // written by SyncAdminKeys for the junk key below
		serving   = "starting the servers"       // written by serveWithSignals just before Start
	)
	for _, tc := range []struct {
		name      string
		syncHooks bool
		// at is the log line that sends sig; empty sends it before the start.
		at  string
		sig syscall.Signal
		// absent are what the log must not have: the steps after the stop,
		// and the servers' start.
		absent []string
	}{
		{"before", false, "", syscall.SIGTERM, []string{migrating, synced, built, serving}},
		{"during migrations", false, migrating, syscall.SIGTERM, []string{synced, built, serving}},
		{"after the admin keys", false, synced, syscall.SIGTERM, []string{built, serving}},
		{"after NewServer", true, built, syscall.SIGTERM, []string{hooksStep, serving}},
		{"after the hooks", true, hooksStep, syscall.SIGTERM, []string{serving}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sigs, logs, closed, env, cfg := newStartingEnv(t, tc.at, tc.sig, tc.syncHooks)
			if tc.at == "" {
				sigs.term <- tc.sig
			}
			if err := serveWithSignals(context.Background(), env, tc.syncHooks, sigs); err != nil {
				t.Fatalf("serve returned %v on a stop signal, want nil", err)
			}
			if err := env.Close(); err != nil {
				t.Fatal(err)
			}
			if !closed.Load() {
				t.Error("the log was left open")
			}
			for _, absent := range tc.absent {
				if strings.Contains(logs.String(), absent) {
					t.Errorf("the log has %q, so the start went on after the stop signal:\n%s", absent, logs.String())
				}
			}
			// No server was started: its ports are free.
			for _, addr := range []string{cfg.SSH.ListenAddr, cfg.HTTP.ListenAddr} {
				l, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", addr)
				if err != nil {
					t.Errorf("%s is taken: %v", addr, err)
					continue
				}
				_ = l.Close()
			}
		})
	}

	// A SIGHUP while starting is ignored: the server goes on to serve, and
	// stops on the SIGTERM sent when the first one starts.
	t.Run("SIGHUP", func(t *testing.T) {
		sigs, logs, _, env, _ := newStartingEnv(t, migrating, syscall.SIGHUP, false)
		var once sync.Once
		sendHUP := logs.onWrite
		logs.onWrite = func(p []byte) {
			sendHUP(p)
			if strings.Contains(string(p), serving) {
				once.Do(func() { sigs.term <- syscall.SIGTERM })
			}
		}
		if err := serveWithSignals(context.Background(), env, false, sigs); err != nil {
			t.Fatalf("serve returned %v, want nil", err)
		}
		if !strings.Contains(logs.String(), serving) {
			t.Errorf("a SIGHUP stopped the start; the log:\n%s", logs.String())
		}
		if !strings.Contains(logs.String(), "ignoring SIGHUP") {
			t.Errorf("the SIGHUP was not taken between the steps; the log:\n%s", logs.String())
		}
	})
}

// A SIGHUP that comes after NewServer, which has loaded the certificates, is
// not lost: the server reloads them once it serves.
func TestServeReloadsOnSIGHUPAfterNewServer(t *testing.T) {
	sigs, logs, _, env, _ := newStartingEnv(t, "skipping the hooks", syscall.SIGHUP, true)
	var once sync.Once
	sendHUP := logs.onWrite
	logs.onWrite = func(p []byte) {
		sendHUP(p)
		if strings.Contains(string(p), "starting the servers") {
			once.Do(func() {
				// Let the reload happen before the stop.
				go func() {
					for i := 0; i < 3000 && !strings.Contains(logs.String(), "reloading TLS certificates"); i++ {
						time.Sleep(time.Millisecond)
					}
					sigs.term <- syscall.SIGTERM
				}()
			})
		}
	}
	if err := serveWithSignals(context.Background(), env, true, sigs); err != nil {
		t.Fatalf("serve returned %v, want nil", err)
	}
	if !strings.Contains(logs.String(), "reloading TLS certificates") {
		t.Errorf("the SIGHUP after NewServer was dropped; the log:\n%s", logs.String())
	}
}

// signalLog is a log buffer that calls onWrite, when set, with each write,
// and a mutex guards it.
type signalLog struct {
	mu      sync.Mutex
	buf     strings.Builder
	onWrite func([]byte)
}

func (l *signalLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	l.buf.Write(p)
	hook := l.onWrite
	l.mu.Unlock()
	if hook != nil {
		hook(p)
	}
	return len(p), nil
}

func (l *signalLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

// newStartingEnv returns what serveWithSignals runs with: injected signals,
// the log (also a trigger: the first write that has at sends sig), whether
// the Env's log was closed, the Env and its config. With syncHooks a repository
// whose directory is missing makes the hooks step log.
func newStartingEnv(t *testing.T, at string, sig syscall.Signal, syncHooks bool) (*signals, *signalLog, *atomic.Bool, *cmd.Env, *config.Config) {
	t.Helper()
	t.Setenv("SOFT_SERVE_DATA_PATH", t.TempDir())
	cfg := config.DefaultConfig()
	cfg.InitialAdminKeys = []string{"not a key"} // SyncAdminKeys logs that it ignores it
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	cfg.SSH.ListenAddr = loopbackAddr()
	cfg.Git.ListenAddr = loopbackAddr()
	cfg.HTTP.ListenAddr = loopbackAddr()
	cfg.Stats.ListenAddr = loopbackAddr()
	// NewServer logs that the job is off, which the tests wait for.
	cfg.Jobs.MirrorPull = ""
	sigs := testSignals()
	logs := &signalLog{}
	closed := &atomic.Bool{}
	armed := !syncHooks // with syncHooks, armed once the repository is set up
	var once sync.Once
	logs.onWrite = func(p []byte) {
		if at != "" && armed && strings.Contains(string(p), at) {
			once.Do(func() {
				if sig == syscall.SIGHUP {
					sigs.hup <- sig
				} else {
					sigs.term <- sig
				}
			})
		}
	}
	load := func() (*config.Config, *log.Logger, func() error, error) {
		logger := log.New(logs)
		logger.SetLevel(log.DebugLevel)
		return cfg, logger, func() error { closed.Store(true); return nil }, nil
	}
	env, err := cmd.OpenEnv(context.Background(), load, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = env.Close() })
	if syncHooks {
		ctx := context.Background()
		if err := migrate.Migrate(ctx, env.DB, cfg, env.Logger); err != nil {
			t.Fatal(err)
		}
		if err := migrate.SyncAdminKeys(ctx, env.DB, cfg, env.Logger); err != nil {
			t.Fatal(err)
		}
		owner, err := env.Backend.DefaultAdmin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := env.Backend.CreateSystemRepository(ctx, "gone", owner, proto.RepositoryOptions{}); err != nil {
			t.Fatal(err)
		}
		if err := os.RemoveAll(hooks.RepoPath(cfg, "gone")); err != nil {
			t.Fatal(err)
		}
		armed = true
	}
	return sigs, logs, closed, env, cfg
}
