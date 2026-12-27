//go:build client_e2e

// Package nativee2e runs a deployment and two visors as host processes, to test clients
// where Docker e2e cannot run. It needs the client_e2e build tag.
package nativee2e

import (
	"bufio"
	"bytes"
	"context"
	"embed"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

//go:embed testdata/*.json
var testdataFS embed.FS

// Ports/identities are fixed by the checked-in testdata configs.
const (
	rpcA        = "localhost:3435" // client visor (also runs the hypervisor on :8000)
	rpcB        = "localhost:3436" // server visor (skysocks + vpn-server)
	hypervisorA = "http://127.0.0.1:8000"
	dmsgDiscURL = "http://127.0.0.1:9090"
	socksAddr   = "127.0.0.1:1080" // skysocks-client SOCKS5 listener (default)
	stcpAddrB   = "127.0.0.1:7778" // visor-B skywire-tcp listening_address
	// egressTarget is an HTTP service on the server visor's localhost, so a proxied GET that
	// reaches it proves traffic left from B.
	egressTarget = "http://127.0.0.1:9094/health"
)

// env is the shared harness state, set up in TestMain.
var env struct {
	work       string // temp working directory (cwd for every process)
	bin        string // path to the built skywire binary
	procs      []*exec.Cmd
	procByName map[string]*exec.Cmd // last-launched process per name (for relaunch)
}

func TestMain(m *testing.M) {
	if err := setup(); err != nil {
		fmt.Fprintf(os.Stderr, "nativee2e setup failed: %v\n", err)
		teardown()
		os.Exit(1)
	}
	code := m.Run()
	teardown()
	os.Exit(code)
}

// setup builds the binaries, writes configs, and starts the deployment + visors.
func setup() error {
	root, err := repoRoot()
	if err != nil {
		return err
	}
	env.work, err = os.MkdirTemp("", "skywire-nativee2e-")
	if err != nil {
		return err
	}
	fmt.Printf("nativee2e workdir: %s\n", env.work)

	// 1. Write embedded configs into the workdir.
	if err := writeConfigs(); err != nil {
		return fmt.Errorf("write configs: %w", err)
	}

	// SKYWIRE_NATIVEE2E_BIN, when set, is a dir of prebuilt binaries used as they are.
	// Otherwise build them into <workdir>/bin.
	binDir := filepath.Join(env.work, "bin")
	if pre := os.Getenv("SKYWIRE_NATIVEE2E_BIN"); pre != "" {
		binDir = pre
		if err := rewriteBinPath(binDir); err != nil {
			return err
		}
		fmt.Printf("using prebuilt binaries: %s\n", binDir)
	} else {
		if err := os.MkdirAll(binDir, 0o755); err != nil {
			return err
		}
		fmt.Println("building skywire + apps (this takes a moment)...")
		if err := goBuild(root, filepath.Join(binDir, exe("skywire")), "./cmd/skywire"); err != nil {
			return fmt.Errorf("build skywire: %w", err)
		}
		for _, app := range []string{"skychat", "skysocks", "skysocks-client", "vpn-server", "vpn-client"} {
			if err := goBuild(root, filepath.Join(binDir, exe(app)), "./cmd/apps/"+app); err != nil {
				return fmt.Errorf("build %s: %w", app, err)
			}
		}
	}
	env.bin = filepath.Join(binDir, exe("skywire"))

	// Start the visors one at a time, because started together they race for the cold dmsg
	// server and one fails to boot.
	if err := startProc("svc", env.bin, "svc", "run", "--config", "services.json"); err != nil {
		return err
	}
	if err := waitDmsgDisc(60 * time.Second); err != nil {
		return fmt.Errorf("deployment not ready: %w", err)
	}
	if err := launchVisor("visorA", "visorA.json", rpcA); err != nil {
		dumpLog("visorA")
		dumpLog("svc")
		return err
	}
	if err := launchVisor("visorB", "visorB.json", rpcB); err != nil {
		dumpLog("visorB")
		dumpLog("svc")
		return err
	}
	fmt.Println("nativee2e: deployment + 2 visors ready")
	return nil
}

// dumpLogCausePatterns are substrings that mark a process's real failure, which retry
// churn would otherwise push off the log tail.
var dumpLogCausePatterns = []string{
	"Module init failed", "initializing module", "failed to start",
	"a fatal error occurred", "data-plane server stopped", "http health server stopped",
	"QUIC server stopped", "WebSocket serving stopped", "failed to bind",
	"address already in use", "bind:", "panic:", "Serving dmsg",
	// vpn diagnostics (client in visorA, server in visorB):
	"circuit breaker", "no listener on port", "vpn-server offline", "wintun", "WinTun",
	"allocating TUN", "SetupTUN", "failed to connect to the server", "New-NetNat", "route setup",
}

// dumpLogChunk bounds the bytes read from each end of a log, because a stuck app's log
// can grow to many GB and OOM the test binary.
const dumpLogChunk = 256 << 10

func dumpLog(name string) {
	f, err := os.Open(filepath.Join(env.work, name+".log"))
	if err != nil {
		return
	}
	defer func() { _ = f.Close() }()

	fi, err := f.Stat()
	if err != nil {
		return
	}
	size := fi.Size()

	// Head: first dumpLogChunk bytes.
	headBuf := make([]byte, min(size, int64(dumpLogChunk)))
	n, _ := io.ReadFull(f, headBuf)
	headBuf = headBuf[:n]

	// Tail: last dumpLogChunk bytes, only if the file is larger than the head we
	// already read (otherwise head already covers the whole file).
	var tailBuf []byte
	if size > int64(len(headBuf)) {
		tn := min(size, int64(dumpLogChunk))
		tailBuf = make([]byte, tn)
		if _, err := f.ReadAt(tailBuf, size-tn); err != nil && err != io.EOF {
			tailBuf = nil
		} else if i := bytes.IndexByte(tailBuf, '\n'); i >= 0 {
			tailBuf = tailBuf[i+1:] // drop the partial first line
		}
	}

	headLines := strings.Split(string(headBuf), "\n")
	tailLines := strings.Split(string(tailBuf), "\n")

	// Causes: scan the head+tail we captured for known failure patterns. Each
	// buffer is capped, so this stays bounded even for a multi-GB log.
	var causes []string
	seen := make(map[string]struct{})
	for _, l := range append(append([]string{}, headLines...), tailLines...) {
		for _, p := range dumpLogCausePatterns {
			if strings.Contains(l, p) {
				if _, ok := seen[l]; !ok {
					seen[l] = struct{}{}
					causes = append(causes, l)
				}
				break
			}
		}
	}

	head := headLines
	if len(head) > 40 {
		head = head[:40]
	}
	tail := tailLines
	if len(tail) > 60 {
		tail = tail[len(tail)-60:]
	}
	truncated := ""
	if size > int64(dumpLogChunk) {
		truncated = fmt.Sprintf(" [log %d bytes — middle truncated]", size)
	}
	fmt.Fprintf(os.Stderr,
		"\n===== %s.log — ROOT CAUSE%s =====\n%s\n===== %s.log (head) =====\n%s\n===== %s.log (tail) =====\n%s\n=========================\n",
		name, truncated, strings.Join(causes, "\n"), name, strings.Join(head, "\n"), name, strings.Join(tail, "\n"))
}

func teardown() {
	// Interrupt (so the visor stops its child apps cleanly), then hard-kill.
	for _, p := range env.procs {
		if p.Process != nil {
			_ = p.Process.Signal(os.Interrupt)
		}
	}
	deadline := time.Now().Add(8 * time.Second)
	for _, p := range env.procs {
		if p.Process == nil {
			continue
		}
		done := make(chan struct{})
		go func() { _ = p.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(time.Until(deadline)):
			_ = p.Process.Kill()
		}
	}
	if env.work != "" && os.Getenv("SKYWIRE_NATIVEE2E_KEEP") == "" {
		_ = os.RemoveAll(env.work)
	}
}

// --- process + build helpers -------------------------------------------------

// startProc launches a skywire subprocess in workdir with SKYDEPLOY set, so relative
// config paths resolve. Output goes to <name>.log.
func startProc(name, bin string, args ...string) error {
	logf, err := os.Create(filepath.Join(env.work, name+".log"))
	if err != nil {
		return err
	}
	cmd := exec.Command(bin, args...)
	cmd.Dir = env.work
	cmd.Env = append(os.Environ(), "SKYDEPLOY=services-config.json")
	cmd.Stdout = logf
	cmd.Stderr = logf
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start %s: %w", name, err)
	}
	env.procs = append(env.procs, cmd)
	if env.procByName == nil {
		env.procByName = map[string]*exec.Cmd{}
	}
	env.procByName[name] = cmd
	return nil
}

// killProc kills and reaps the process last started under name, so a relaunch can rebind
// the RPC port. It is a no-op if the process exited.
func killProc(name string) {
	cmd := env.procByName[name]
	if cmd == nil || cmd.Process == nil {
		return
	}
	_ = cmd.Process.Kill()
	_, _ = cmd.Process.Wait()
}

// launchVisor starts a visor and waits until it is fully ready, relaunching if the boot
// aborts, as a cold dmsg server can cause.
func launchVisor(name, configFile, rpc string) error {
	const attempts = 3
	var lastErr error
	for attempt := 1; attempt <= attempts; attempt++ {
		if attempt > 1 {
			fmt.Printf("nativee2e: %s not ready (%v) — relaunching (attempt %d/%d)\n",
				name, lastErr, attempt, attempts)
			killProc(name)
			time.Sleep(8 * time.Second) // let the dmsg server settle before retrying
		}
		if err := startProc(name, env.bin, "visor", "-c", configFile); err != nil {
			lastErr = err
			continue
		}
		if err := waitVisor(rpc, 120*time.Second); err != nil {
			lastErr = err
			continue
		}
		return nil
	}
	return fmt.Errorf("%s never became ready after %d attempts: %w", name, attempts, lastErr)
}

// rewriteBinPath sets launcher.bin_path in both visor configs. The path uses forward
// slashes, because Windows backslashes are invalid JSON escapes.
func rewriteBinPath(binDir string) error {
	binDir = filepath.ToSlash(binDir)
	for _, name := range []string{"visorA.json", "visorB.json"} {
		p := filepath.Join(env.work, name)
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		out := strings.Replace(string(b), `"bin_path": "./bin"`, `"bin_path": "`+binDir+`"`, 1)
		if err := os.WriteFile(p, []byte(out), 0o644); err != nil {
			return err
		}
	}
	return nil
}

func goBuild(root, out, pkg string) error {
	cmd := exec.Command("go", "build", "-o", out, pkg)
	cmd.Dir = root
	if b, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%v: %s", err, b)
	}
	return nil
}

// cli runs `skywire cli <args...>` with a 30s cap and returns trimmed stdout.
func cli(args ...string) (string, error) { return cliT(30*time.Second, args...) }

// cliT is cli with an explicit timeout — for long ops like `proxy start` /
// `vpn start`, which poll route/TUN readiness up to their own --timeout.
func cliT(timeout time.Duration, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, env.bin, append([]string{"cli"}, args...)...)
	cmd.Dir = env.work
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

// --- readiness helpers -------------------------------------------------------

func waitDmsgDisc(timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if _, err := httpGet(dmsgDiscURL + "/dmsg-discovery/entries"); err == nil {
			return nil
		}
		time.Sleep(2 * time.Second)
	}
	return fmt.Errorf("dmsg-discovery not reachable on %s", dmsgDiscURL)
}

// waitVisor waits for the PK, a dmsg session and the app launcher. A visor that aborts
// boot can answer `pk` briefly, so the launcher check is required.
func waitVisor(rpc string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		out, err := cli("visor", "--rpc", rpc, "pk")
		if err == nil && has66Hex(out) {
			// RPC up; now wait for a dmsg session.
			s, _ := cli("dmsg", "--rpc", rpc, "sessions")
			if strings.Contains(s, "Connected sessions:") && !strings.Contains(s, "Connected sessions: 0") {
				// `app ls` only succeeds once proc_manager has initialized, so the visor will not abort
				// on that module's timeout.
				if _, lerr := cli("visor", "--rpc", rpc, "app", "ls"); lerr == nil {
					return nil
				}
			}
		}
		time.Sleep(2 * time.Second)
	}
	return fmt.Errorf("visor on %s never reached ready (RPC + dmsg session + launcher)", rpc)
}

// --- small utilities ---------------------------------------------------------

func writeConfigs() error {
	entries, err := testdataFS.ReadDir("testdata")
	if err != nil {
		return err
	}
	for _, e := range entries {
		b, err := testdataFS.ReadFile("testdata/" + e.Name())
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(env.work, e.Name()), b, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// repoRoot walks up from this test file's package until it finds go.mod.
func repoRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("go.mod not found above %s", dir)
		}
		dir = parent
	}
}

func exe(name string) string {
	if runtime.GOOS == "windows" {
		return name + ".exe"
	}
	return name
}

func has66Hex(s string) bool {
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if len(line) >= 66 {
			hex := line[len(line)-66:]
			ok := true
			for _, c := range hex {
				if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
					ok = false
					break
				}
			}
			if ok {
				return true
			}
		}
	}
	return false
}

// dumpMatching prints up to max log lines containing needle from the whole file, because
// dumpLog shows only the two ends.
func dumpMatching(name, needle string, max int) {
	f, err := os.Open(filepath.Join(env.work, name+".log"))
	if err != nil {
		return
	}
	defer func() { _ = f.Close() }()
	var hits []string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		if l := sc.Text(); strings.Contains(strings.ToLower(l), needle) {
			hits = append(hits, l)
			if len(hits) > max {
				hits = hits[1:]
			}
		}
	}
	fmt.Fprintf(os.Stderr, "\n===== %s.log lines with %q (last %d) =====\n%s\n", name, needle, max, strings.Join(hits, "\n"))
}
