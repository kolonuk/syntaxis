// SPDX-License-Identifier: GPL-2.0-or-later

// Command syntaxis is the Syntaxis server and admin CLI.
package main

import (
	"bufio"
	"context"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/kolonuk/syntaxis/internal/audit"
	"github.com/kolonuk/syntaxis/internal/auth"
	"github.com/kolonuk/syntaxis/internal/buildinfo"
	"github.com/kolonuk/syntaxis/internal/config"
	"github.com/kolonuk/syntaxis/internal/dockerproxy"
	"github.com/kolonuk/syntaxis/internal/doctor"
	"github.com/kolonuk/syntaxis/internal/egress"
	"github.com/kolonuk/syntaxis/internal/health"
	"github.com/kolonuk/syntaxis/internal/lifecycle"
	"github.com/kolonuk/syntaxis/internal/mail"
	"github.com/kolonuk/syntaxis/internal/provider"
	"github.com/kolonuk/syntaxis/internal/quota"
	"github.com/kolonuk/syntaxis/internal/sandbox"
	"github.com/kolonuk/syntaxis/internal/secrets"
	"github.com/kolonuk/syntaxis/internal/server"
	"github.com/kolonuk/syntaxis/internal/settings"
	"github.com/kolonuk/syntaxis/internal/signing"
	"github.com/kolonuk/syntaxis/internal/store"
	"github.com/kolonuk/syntaxis/internal/vault"
	"github.com/kolonuk/syntaxis/internal/webui"
)

// version is the running build, for example "v1.2.3 (abc1234)".
func version() string { return buildinfo.Get().String() }

const usage = `syntaxis ` + "%s" + `

Usage:
  syntaxis serve                       run the server
  syntaxis admin create <email> <name> create the first/another admin (password from SYNTAXIS_NEW_ADMIN_PASSWORD or stdin)
  syntaxis admin setup-link <email> <name>   create an admin and print a single-use link to choose the password
  syntaxis keygen                      print a new master key
  syntaxis audit verify [file|-]       check the audit log's hash chain: an export from the admin app (or - for stdin), or the live database when no file is given
  syntaxis doctor                      check Docker, gVisor, providers, SMTP and configuration
  syntaxis backup <dest.db>            write a consistent database backup
  syntaxis rotate-key <old-key-file> <new-key-file>   move everything encrypted to a new master key (stop the server first)
  syntaxis egress-rules <subnet> [resolver-ip] [gateway-ip] [llm-cidr...]   print the nftables ruleset for the sandbox network (apply as root on the Docker host with nft -f -)
  syntaxis docker-proxy [-listen addr] [-socket path] [-network name]   run the validating Docker API proxy (see docs/security.md)
  syntaxis version
`

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run(args []string, out, errw io.Writer) error {
	if len(args) == 0 {
		fmt.Fprintf(errw, usage, version())
		return errors.New("no command given")
	}
	switch args[0] {
	case "version", "--version":
		fmt.Fprintln(out, version())
		return nil
	case "help", "-h", "--help":
		fmt.Fprintf(out, usage, version())
		return nil
	case "keygen":
		return cmdKeygen(args[1:], out)
	case "serve":
		return cmdServe()
	case "admin":
		return cmdAdmin(args[1:], out)
	case "audit":
		return cmdAudit(args[1:], os.Stdin, out)
	case "doctor":
		return cmdDoctor(out)
	case "backup":
		return cmdBackup(args[1:], out)
	case "rotate-key":
		return cmdRotate(args[1:], out)
	case "egress-rules":
		return cmdEgressRules(args[1:], out)
	case "docker-proxy":
		return cmdDockerProxy(args[1:])
	}
	fmt.Fprintf(errw, usage, version())
	return fmt.Errorf("unknown command %q", args[0])
}

func cmdKeygen(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("keygen", flag.ContinueOnError)
	if err := fs.Parse(args); err != nil {
		return err
	}
	k, err := vault.GenerateKey()
	if err != nil {
		return err
	}
	fmt.Fprintln(out, k)
	return nil
}

func openStore(cfg *config.Config) (*store.SQLite, error) {
	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		return nil, err
	}
	return store.OpenSQLite(filepath.Join(cfg.DataDir, "syntaxis.db"))
}

func newLogger(cfg *config.Config) *slog.Logger {
	var lvl slog.Level
	_ = lvl.UnmarshalText([]byte(cfg.LogLevel))
	opts := &slog.HandlerOptions{Level: lvl}
	if cfg.LogFormat == "text" || cfg.LogFormat == "pretty" {
		return slog.New(slog.NewTextHandler(os.Stderr, opts))
	}
	return slog.New(slog.NewJSONHandler(os.Stderr, opts))
}

func readPassword() (string, error) {
	if p := os.Getenv("SYNTAXIS_NEW_ADMIN_PASSWORD"); p != "" {
		return p, nil
	}
	fmt.Fprint(os.Stderr, "Password (read from stdin, not echoed by this program): ")
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && line == "" {
		return "", err
	}
	return strings.TrimRight(line, "\r\n"), nil
}

func cmdAdmin(args []string, out io.Writer) error {
	if len(args) != 3 || (args[0] != "create" && args[0] != "setup-link") {
		return errors.New("usage: syntaxis admin create|setup-link <email> <name>")
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	if len(cfg.MasterKey) != 32 {
		return errors.New("a master key is required (SYNTAXIS_MASTER_KEY or _FILE); generate one with `syntaxis keygen`")
	}
	if args[0] == "setup-link" {
		st, err := openStore(cfg)
		if err != nil {
			return err
		}
		defer st.Close()
		v, _ := vault.New(cfg.MasterKey)
		as := auth.NewService(st, v, mail.Console{}, cfg.BaseURL)
		_, tok, err := as.AdminSetupLink(context.Background(), args[1], args[2], 24*time.Hour)
		if err != nil {
			return err
		}
		base := strings.TrimRight(envOr("SYNTAXIS_ADMIN_URL", "http://127.0.0.1:8081"), "/")
		// the token is in the fragment, so it never reaches a server log or a Referer header
		fmt.Fprintf(out, "Open this link within 24 hours to choose the admin password (single use):\n\n  %s/#setup=%s\n\nThen set up two-factor authentication when asked.\n", base, tok)
		return nil
	}
	pw, err := readPassword()
	if err != nil {
		return err
	}
	st, err := openStore(cfg)
	if err != nil {
		return err
	}
	defer st.Close()
	v, _ := vault.New(cfg.MasterKey)
	as := auth.NewService(st, v, mail.Console{}, cfg.BaseURL)
	id, err := as.CreateAdmin(context.Background(), args[1], args[2], pw)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "created admin %d. Sign in on the admin address; 2FA setup is mandatory at first login.\n", id)
	return nil
}

// cmdAudit checks the audit log's hash chain and prints how long it is and its head hash.
// A file or - (stdin) is an export from the admin app, which needs no master key, no database
// and no trust in the server that produced it. With no file it reads the live database.
func cmdAudit(args []string, in io.Reader, out io.Writer) error {
	if len(args) == 0 || args[0] != "verify" || len(args) > 2 { //nolint:gosec // args[0] is read only when there is one
		return errors.New("usage: syntaxis audit verify [file|-]")
	}
	var entries []audit.Entry
	var err error
	file := ""
	if len(args) == 2 {
		file = args[1] //nolint:gosec // the length is checked on the line above
	}
	switch {
	case file == "-":
		entries, err = audit.ReadLines(in)
	case file != "":
		f, ferr := os.Open(file) //nolint:gosec // the operator names the file to check
		if ferr != nil {
			return ferr
		}
		defer f.Close()
		entries, err = audit.ReadLines(f)
	default:
		cfg, cerr := config.Load()
		if cerr != nil {
			return cerr
		}
		st, serr := openStore(cfg)
		if serr != nil {
			return serr
		}
		defer st.Close()
		entries, err = st.ListAudit(context.Background(), 0)
	}
	if err != nil {
		return err
	}
	if bad := audit.Verify(entries); bad != -1 {
		return fmt.Errorf("the audit log is NOT intact: entry %d (seq %d) does not match the hash chain, so the log was changed at or before it", bad+1, entries[bad].Seq)
	}
	h := audit.HeadOf(entries)
	fmt.Fprintf(out, "OK: %d entries form an unbroken hash chain.\nhead: seq %d, hash %s\nKeep that head somewhere else; if it ever differs from a later check, entries were removed or the log was rewritten.\n", h.Count, h.Seq, h.Hash)
	return nil
}

func cmdBackup(args []string, out io.Writer) error {
	if len(args) != 1 {
		return errors.New("usage: syntaxis backup <dest.db>")
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	st, err := openStore(cfg)
	if err != nil {
		return err
	}
	defer st.Close()
	if err := st.Backup(context.Background(), args[0]); err != nil {
		return err
	}
	_ = st.SetSetting(context.Background(), "last_backup_unix", strconv.FormatInt(time.Now().Unix(), 10))
	fmt.Fprintf(out, "database backed up to %s\nAlso back up workspace volumes (docker volume ls --filter label=io.syntaxis.managed) and keep the master key separately: without it secrets and 2FA cannot be decrypted.\n", args[0])
	return nil
}

func cmdRotate(args []string, out io.Writer) error {
	if len(args) != 2 {
		return errors.New("usage: syntaxis rotate-key <old-key-file> <new-key-file>")
	}
	load := func(p string) (*vault.Vault, error) {
		b, err := os.ReadFile(p) //nolint:gosec // operator-provided
		if err != nil {
			return nil, err
		}
		k, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(b)))
		if err != nil {
			return nil, err
		}
		return vault.New(k)
	}
	oldV, err := load(args[0])
	if err != nil {
		return err
	}
	newV, err := load(args[1])
	if err != nil {
		return err
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	st, err := openStore(cfg)
	if err != nil {
		return err
	}
	defer st.Close()
	res, err := secrets.RotateAll(context.Background(), st, oldV, newV)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "re-encrypted %d values: secrets, two-factor seeds, provider keys, signing keys and shared links.\n", res.Resealed)
	for _, u := range res.Unreadable {
		fmt.Fprintf(out, "left as it was, the old key could not read it either: %s\n", u)
	}
	fmt.Fprintln(out, "Start Syntaxis with the new key. Keep the old key with any backup made before this.")
	return nil
}

func cmdEgressRules(args []string, out io.Writer) error {
	if len(args) < 1 {
		return errors.New("usage: syntaxis egress-rules <subnet> [resolver-ip] [gateway-ip] [llm-cidr...]")
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	subnet, err := netip.ParsePrefix(args[0])
	if err != nil {
		return fmt.Errorf("bad subnet: %w", err)
	}
	var resolver, gw netip.Addr
	if len(args) > 1 && args[1] != "-" {
		if resolver, err = netip.ParseAddr(args[1]); err != nil {
			return fmt.Errorf("bad resolver ip: %w", err)
		}
	}
	if len(args) > 2 && args[2] != "-" {
		if gw, err = netip.ParseAddr(args[2]); err != nil {
			return fmt.Errorf("bad gateway ip: %w", err)
		}
	}
	pol := egress.Policy{Mode: cfg.EgressMode, Allowlist: cfg.EgressAllow, BridgeGateway: gw, Bridge: os.Getenv("SYNTAXIS_SANDBOX_BRIDGE")}
	for _, c := range cfg.EgressBlock {
		p, err := netip.ParsePrefix(c)
		if err != nil {
			return fmt.Errorf("bad SYNTAXIS_EGRESS_BLOCK entry %q: %w", c, err)
		}
		pol.ExtraBlocked = append(pol.ExtraBlocked, p)
	}
	for _, c := range args[min(3, len(args)):] {
		p, err := netip.ParsePrefix(c)
		if err != nil {
			return fmt.Errorf("bad CIDR %q: %w", c, err)
		}
		pol.ExtraBlocked = append(pol.ExtraBlocked, p)
	}
	rs, err := egress.Nftables(cfg.Docker.Network, subnet, resolver, pol)
	if err != nil {
		return err
	}
	fmt.Fprint(out, rs.Text)
	return nil
}

func cmdDockerProxy(args []string) error {
	fs := flag.NewFlagSet("docker-proxy", flag.ContinueOnError)
	listen := fs.String("listen", "0.0.0.0:2375", "address to serve the Docker API on (keep it on a private network)")
	socket := fs.String("socket", "/var/run/docker.sock", "Docker daemon socket")
	netName := fs.String("network", envOr("SYNTAXIS_SANDBOX_NETWORK", "syntaxis-sandbox"), "the sandbox network")
	dockerGrade := fs.Bool("allow-docker-grade", envOr("SYNTAXIS_PROXY_ALLOW_DOCKER_GRADE", "") == "true", "allow sandboxes of the docker grade (ordinary runc containers with the same hardening)")
	kvm := fs.Bool("allow-kvm", envOr("SYNTAXIS_PROXY_ALLOW_KVM", "") == "true", "with the docker grade, allow /dev/kvm to be passed to a sandbox")
	if err := fs.Parse(args); err != nil {
		return err
	}
	log := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	p := dockerproxy.New(dockerproxy.Config{Network: *netName, Log: log, AllowDockerGrade: *dockerGrade, AllowKVM: *dockerGrade && *kvm,
		Dial: func(ctx context.Context) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", *socket)
		}})
	srv := &http.Server{Addr: *listen, Handler: p, ReadHeaderTimeout: 10 * time.Second}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(sctx)
	}()
	log.Info("docker proxy", "listen", *listen, "socket", *socket, "network", *netName, "docker_grade", *dockerGrade, "kvm", *dockerGrade && *kvm)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func cmdDoctor(out io.Writer) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	st, err := openStore(cfg)
	if err != nil {
		return err
	}
	defer st.Close()
	fs := collectHealth(context.Background(), cfg, st, nil, nil, nil)
	if len(fs) == 0 {
		fmt.Fprintln(out, "All checks passed.")
		return nil
	}
	bad := false
	for _, f := range fs {
		fmt.Fprintf(out, "[%s] %s %s\n    %s\n    fix: %s\n", strings.ToUpper(string(f.Severity)), f.CheckID, f.Subject, f.Message, f.Fix)
		if f.Severity == health.Error {
			bad = true
		}
	}
	if bad {
		return errors.New("one or more errors found")
	}
	return nil
}

func newRuntime(cfg *config.Config) sandbox.Runtime {
	rt, err := sandbox.NewDocker(cfg.Docker.Host)
	if err != nil {
		return nil
	}
	return rt
}

func collectHealth(ctx context.Context, cfg *config.Config, st store.Store, rt sandbox.Runtime, mgr *sandbox.Manager, syncAge func() time.Duration) []health.Finding {
	if rt == nil {
		rt = newRuntime(cfg)
	}
	// a nil interface holding a typed nil would panic; newRuntime returns a true nil on error
	d := doctor.Deps{Cfg: cfg, Store: st, Runtime: rt, NewProv: providerFactory(cfg, st)}
	if mgr == nil && rt != nil {
		mgr = sandbox.NewManager(rt, sandboxConfig(cfg), nil)
	}
	if mgr != nil {
		d.ProbeFirewall = mgr.ProbeFirewall
	}
	state := doctor.Collect(ctx, d)
	if cfg.FirewallToken != "" && syncAge != nil {
		state.Sandbox.FirewallSyncExpected = true
		state.Sandbox.FirewallSyncStale = syncAge() > time.Minute
	}
	return health.NewEngine(health.DefaultThresholds()).Run(state)
}

func sandboxConfig(cfg *config.Config) sandbox.Config {
	scfg := sandbox.DefaultConfig()
	scfg.Runtime, scfg.Image, scfg.Network = cfg.Docker.Runtime, cfg.Docker.Image, cfg.Docker.Network
	scfg.KVMGroup = cfg.Docker.KVMGID
	if scfg.KVMGroup == "" {
		scfg.KVMGroup = kvmGroupFromDevice()
	}
	return scfg
}

func providerFactory(cfg *config.Config, _ store.Store) func(store.Provider) (provider.Provider, error) {
	var v *vault.Vault
	if len(cfg.MasterKey) == 32 {
		v, _ = vault.New(cfg.MasterKey)
	}
	return func(p store.Provider) (provider.Provider, error) {
		key := ""
		if len(p.APIKeyEnc) > 0 && v != nil {
			pt, err := v.Open(p.APIKeyEnc, "provider:"+p.Name)
			if err != nil {
				return nil, err
			}
			key = string(pt)
		}
		return provider.New(provider.Config{Kind: p.Kind, BaseURL: p.BaseURL, APIKey: key})
	}
}

func cmdServe() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	if len(cfg.MasterKey) != 32 {
		return errors.New("a master key is required (SYNTAXIS_MASTER_KEY or SYNTAXIS_MASTER_KEY_FILE); generate one with `syntaxis keygen`")
	}
	st, err := openStore(cfg)
	if err != nil {
		return err
	}
	defer st.Close()
	v, err := vault.New(cfg.MasterKey)
	if err != nil {
		return err
	}
	sec := &secrets.Service{Store: st, Vault: v}
	// the key must be the one the database was sealed with; with a wrong key the server still starts, so
	// the admin can read why on the Health page, but the vault refuses to seal anything new
	keyStatus, err := secrets.CheckKey(context.Background(), st, v, true)
	if err != nil {
		return fmt.Errorf("checking the master key: %w", err)
	}
	if keyStatus == secrets.KeyWrong {
		v.Lock()
	}
	// values saved in the admin app replace the environment's, so they are applied before anything is
	// built from the configuration (the logger, the listeners, the limits)
	warnings := settings.ApplyToConfig(context.Background(), cfg, st, server.SettingsSecrets{Svc: sec})
	log := newLogger(cfg)
	if keyStatus == secrets.KeyWrong {
		log.Error("the master key is not the one this database was sealed with: stored secrets and 2FA seeds cannot be read and nothing that stores a secret will be accepted; put the original key back in SYNTAXIS_MASTER_KEY or SYNTAXIS_MASTER_KEY_FILE and restart")
	}
	for _, w := range warnings {
		log.Warn("saved setting not applied", "err", w)
	}
	ml := mail.Console{Log: log} // replaced below by one that follows the mail settings in effect
	as := auth.NewService(st, v, ml, cfg.BaseURL)
	as.Rotation = func(ctx context.Context) int {
		s, _ := st.GetSetting(ctx, server.SettingRotationDays, strconv.Itoa(cfg.PasswordRotationDays))
		n, err := strconv.Atoi(s)
		if err != nil {
			return cfg.PasswordRotationDays
		}
		return n
	}
	q := quota.New(st, func() quota.Defaults {
		ctx := context.Background()
		dd, _ := st.GetSetting(ctx, server.SettingDailyTokens, "0")
		mm, _ := st.GetSetting(ctx, server.SettingMonthlyTokens, "0")
		d, _ := strconv.ParseInt(dd, 10, 64)
		m, _ := strconv.ParseInt(mm, 10, 64)
		up, _ := st.GetSetting(ctx, server.SettingUploadDailyMB, "500")
		upMB, _ := strconv.ParseInt(up, 10, 64)
		return quota.Defaults{UploadMBDaily: upMB, DailyTokens: d, MonthlyTokens: m, MaxSessions: 3, RequestsPerMinute: 60, MaxParallelRequests: 2, SandboxSecondsDaily: 8 * 3600, CPUSecondsDaily: int64(cfg.CPUMinutesDaily) * 60, MaxSessionWallClock: 4 * time.Hour}
	})
	app := server.New(cfg, st, as, q, sec, ml, log)
	// mail follows the settings in effect for each message, so a change in the admin app applies at once
	app.Mail = server.MailFromSettings(app)
	as.Mail = app.Mail
	app.Signing = &signing.Service{Store: st, Vault: v}
	app.Web, app.AdminWeb = webui.Handler("user"), webui.Handler("admin")

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	rt := newRuntime(cfg)
	if rt != nil {
		scfg := sandboxConfig(cfg)
		app.Sandbox = sandbox.NewManager(rt, scfg, log)
		app.Sandbox.SetDNS([]string{cfg.DNSFallback}) // until the resolver is up
		go startDNS(ctx, cfg, st, app.Sandbox, app, log)
		mon := sandbox.NewMonitor(rt, sandbox.NewWatchdog(sandbox.DefaultWatchdogConfig()), scfg.Limits.CPUs, log)
		mon.OnCPU = func(user, secs int64) { _ = q.RecordCPUTime(ctx, user, secs) }
		mon.OnEvent = app.SandboxEvent
		mon.Exhausted = func(user int64) bool { return app.CPUExhaustedFor(ctx, user) }
		mon.DiskBytes = func(c context.Context, id string) (int64, error) { return sandbox.WorkspaceBytes(c, rt, id) }
		mon.OnDisk = func(session string, n int64) { _ = st.SetWorkspaceBytes(ctx, session, n) }
		app.Monitor = mon
		go mon.Run(ctx)
	} else {
		log.Warn("Docker client could not be created; sandboxes are unavailable")
	}
	app.RunAgent = app.RunAgentFunc(server.Wiring{})

	bootstrapAdmin(ctx, cfg, as, st, log)
	go app.BootstrapProvider(ctx, cfg.BootstrapProvider, log)

	refresh := func() { app.SetHealth(collectHealth(ctx, cfg, st, rt, app.Sandbox, app.FirewallSyncAge)) }
	app.RefreshHealth = refresh
	go loop(ctx, 5*time.Minute, refresh)
	if app.Sandbox != nil {
		go loop(ctx, 10*time.Minute, func() { reap(ctx, app, st, cfg, log) })
		go func() { // on boot: clean up orphans (Docker may still be starting; the periodic loop retries)
			time.Sleep(15 * time.Second)
			reap(ctx, app, st, cfg, log)
		}()
	}
	go loop(ctx, time.Hour, func() { _, _ = st.PurgeExpiredAuthSessions(ctx, time.Now()) })
	go app.RunAutomations(ctx)
	go app.RunEnvironments(ctx)
	if rt != nil {
		app.Lifecycle = &lifecycle.Job{Store: st, Runtime: rt, Mail: app.Mail, BaseURL: cfg.BaseURL, Policy: lifecycle.Policy{RetentionDays: int(cfg.WorkspaceRetention / (24 * time.Hour)), WarnDays: 3}}
		go loop(ctx, 6*time.Hour, func() {
			if res, err := app.Lifecycle.Run(ctx); err == nil && len(res.Deleted)+len(res.Warned) > 0 {
				log.Info("workspace retention", "warned", len(res.Warned), "deleted", len(res.Deleted))
			}
		})
	}

	userSrv := &http.Server{Addr: cfg.Listen, Handler: app.UserHandler(), ReadHeaderTimeout: 10 * time.Second}
	adminSrv := &http.Server{Addr: cfg.AdminListen, Handler: app.AdminHandler(), ReadHeaderTimeout: 10 * time.Second}
	errc := make(chan error, 2)
	go func() { log.Info("chat app listening", "addr", cfg.Listen); errc <- userSrv.ListenAndServe() }()
	go func() { log.Info("admin app listening", "addr", cfg.AdminListen); errc <- adminSrv.ListenAndServe() }()
	select {
	case <-ctx.Done():
	case err := <-errc:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	}
	sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = userSrv.Shutdown(sctx)
	_ = adminSrv.Shutdown(sctx)
	return nil
}

func loop(ctx context.Context, every time.Duration, fn func()) {
	fn()
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			fn()
		}
	}
}

func reap(ctx context.Context, app *server.App, st store.Store, cfg *config.Config, log *slog.Logger) {
	res, err := app.Sandbox.Reap(ctx, sandbox.ReapPolicy{IdleAfter: cfg.IdleTimeout, DestroyAfter: cfg.SandboxMaxAge, Known: func(id string) bool {
		_, err := st.GetChatSession(ctx, id)
		return err == nil
	}})
	if err != nil {
		log.Warn("reaper failed", "err", err)
		return
	}
	if n := len(res.Orphans) + len(res.Stopped) + len(res.Destroyed); n > 0 {
		log.Info("reaper", "orphans", len(res.Orphans), "stopped", len(res.Stopped), "destroyed", len(res.Destroyed))
	}
}

func bootstrapAdmin(ctx context.Context, cfg *config.Config, as *auth.Service, st store.Store, log *slog.Logger) {
	if cfg.BootstrapAdminEmail == "" || cfg.BootstrapAdminPassword == "" {
		return
	}
	if n, _ := st.CountAccounts(ctx, store.KindAdmin); n > 0 {
		return
	}
	if _, err := as.CreateBootstrapAdmin(ctx, cfg.BootstrapAdminEmail, "Administrator", cfg.BootstrapAdminPassword, cfg.BootstrapAdminAllowShort); err != nil {
		log.Error("bootstrap admin failed", "err", err)
		return
	}
	log.Info("bootstrap admin created; remove SYNTAXIS_BOOTSTRAP_ADMIN_PASSWORD from the environment")
}

// kvmGroupFromDevice returns the numeric owning group of /dev/kvm when this process can see it
// (Syntaxis running directly on the Docker host), or "" when it cannot.
func kvmGroupFromDevice() string {
	fi, err := os.Stat("/dev/kvm")
	if err != nil {
		return ""
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return strconv.FormatUint(uint64(st.Gid), 10)
	}
	return ""
}
