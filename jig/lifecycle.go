package jig

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/stevenpelley/msb-jig/agent"
	"github.com/stevenpelley/msb-jig/sandbox"
)

var (
	nameRE       = regexp.MustCompile(`^[a-z][a-z0-9-]{0,30}$`)
	gitlabUserRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,254}$`)
	githubUserRE = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9]|-[A-Za-z0-9]){0,38}$`)
	// hostRE is a DNS name of two labels or more, lower case.
	hostRE = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)+$`)
)

// Fail prints a message and exits with status 1. Under login all it ends
// only the one provider's login (failPanics).
func Fail(f string, a ...any) { fail(f, a...) }

// failPanics makes fail panic with a loginFailure instead of exiting,
// for login all to go on to the next provider. Login runs on one
// goroutine; a fail on another would not be recovered.
var failPanics bool

// loginFailure is fail's message, when failPanics.
type loginFailure string

func fail(f string, a ...any) {
	msg := fmt.Sprintf(f, a...)
	fmt.Fprintln(os.Stderr, msgPrefix()+msg)
	if failPanics {
		panic(loginFailure(msg))
	}
	os.Exit(1)
}

func env(k, def string) string {
	if v, ok := os.LookupEnv(k); ok {
		return v
	}
	return def
}

// sandboxState checks a sandbox's name and returns its state directory.
// It also points the SDK at msb, which every sandbox command needs.
func sandboxState(name string) string {
	if !nameRE.MatchString(name) {
		fail("name must be lowercase letters, digits and dashes, at most 31 characters")
	}
	sandbox.FindRuntime()
	return filepath.Join(stateRoot(), name)
}

// exists reports whether microsandbox has the sandbox.
func exists(name string) bool {
	ok, err := track.Backend.Exists(context.Background(), name)
	if err != nil {
		fail("%v", err)
	}
	return ok
}

// create records what's fixed when a sandbox is made (its mounts and the
// broker's mode, which microsandbox can't change afterwards), then starts
// it: the supervisor creates it, from an image built on the Mac first.
// The mounts are jig.yaml's (c), then -v's (specs), which win for a guest
// path both name.
func create(name string, c jigConfig, specs []string) {
	state := sandboxState(name)
	ms := c.Mounts
	for _, mt := range parseMounts(specs) {
		ms = withMount(ms, mt)
	}
	warnReadWrite(ms)
	mode := env("JIG_BROKER_MODE", track.BrokerMode)
	if !validBrokerMode(mode) {
		fail("JIG_BROKER_MODE=%s: want server, proxy or socket", mode)
	}
	if mode == modeSocket && os.Getenv("JIG_PLAIN_IMAGE") == "1" {
		fail("JIG_PLAIN_IMAGE=1 can't be used with JIG_BROKER_MODE=socket: the guest's way out needs python3, which a plain image doesn't have")
	}
	if exists(name) {
		fail("%[1]s exists: %[2]s start %[1]s, or %[2]s rm %[1]s and create it again", name, cli())
	}
	if pidOf(state) != 0 {
		fail("a broker is running as %[1]s (%[2]s broker %[1]s): stop it first, or use another name", name, cli())
	}
	// What an earlier sandbox of this name left, which a new one mustn't
	// inherit.
	clearSandboxState(name, state)
	if err := os.MkdirAll(state, 0o700); err != nil {
		fail("%v", err)
	}
	checkAgentLogin(c.AgentLogin, brokerConfig())
	writeMounts(state, ms)
	writeBrokerMode(state, mode)
	writeAgentLogin(state, c.AgentLogin)
	startSupervisor(name, state)
}

// start starts a sandbox that exists.
func start(name, state string) {
	if pid := pidOf(state); pid != 0 {
		fmt.Printf("%s is already started (supervisor pid %d)\n", name, pid)
		return
	}
	ensureStarted(name, state)
}

// ensureStarted starts the sandbox unless it's started; it doesn't
// create one.
func ensureStarted(name, state string) {
	if pidOf(state) != 0 {
		return
	}
	if !exists(name) {
		fail("there's no sandbox %[1]s: %[2]s create %[1]s", name, cli())
	}
	startSupervisor(name, state)
}

// rm removes the sandbox, and what its state directory holds for it
// alone. The rest stays: its log, its denials and the exchange folder.
func rm(name, state string, force bool) {
	if pidOf(state) != 0 {
		if !force {
			fail("%[1]s is started: %[2]s stop %[1]s first, or rm -f", name, cli())
		}
		down(state)
	}
	if err := track.Backend.Remove(context.Background(), name); err != nil {
		fail("remove: %v", err)
	}
	_, terr := os.Stat(tailnetDir(state))
	clearSandboxState(name, state)
	fmt.Println("removed", name, "(state kept in", state+")")
	if terr == nil {
		fmt.Printf("its device in the tailnet stays, for the next sandbox called %s, until %s tailscale prune\n", name, cli())
	}
}

// clearSandboxState removes the files that belong to one sandbox of this
// name, so the next one starts afresh.
func clearSandboxState(name, state string) {
	// The next sandbox of this name has a new host key, and gets a new
	// key of ours, authorized again (sshConfig).
	_ = os.Remove(filepath.Join(state, "known_hosts"))
	_ = os.Remove(sshFilesFor(state).sshdKnown)
	_ = os.Remove(sshFilesFor(state).msbConfig)
	if err := pruneAuthorizedKeys(func(c string) bool { return c == sshHost(name) }); err != nil {
		fail("%v", err)
	}
	_ = os.Remove(filepath.Join(state, "ssh_key"))
	_ = os.Remove(filepath.Join(state, "ssh_key.pub"))
	// The next sandbox of this name mounts only what its create says.
	_ = os.Remove(mountsFile(state))
	// And its broker's mode, by JIG_BROKER_MODE or the default.
	_ = os.Remove(brokerModeFile(state))
	// And who holds the agent's credential, by jig.yaml.
	_ = os.Remove(agentLoginFile(state))
	_ = os.Remove(proxyPortFile(state))
	_ = os.Remove(tailscaleFile(state))
	// And the broker's CA, which only that sandbox trusted: the next
	// one gets its own, constrained to the names its mode needs.
	_ = os.RemoveAll(filepath.Join(state, "broker-ca"))
}

// --- the supervisor in the background ---

func pidOf(state string) int {
	b, err := os.ReadFile(filepath.Join(state, "run.pid"))
	if err != nil {
		return 0
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	if pid <= 0 || syscall.Kill(pid, 0) != nil {
		return 0
	}
	return pid
}

// startSupervisor runs this executable again as the sandbox's
// supervisor (supervisorEnv), in its own session, logging to run.log, and
// waits until the sandbox is ready.
func startSupervisor(name, state string) {
	if err := os.MkdirAll(state, 0o700); err != nil {
		fail("%v", err)
	}
	newSandboxImage(name) // the supervisor inherits JIG_IMAGE
	logPath := filepath.Join(state, "run.log")
	lf, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		fail("%v", err)
	}
	ready := filepath.Join(state, "ready")
	_ = os.Remove(ready)
	_ = os.Remove(tailscaleFile(state)) // the supervisor writes this start's
	self, _ := os.Executable()
	c := exec.Command(self)
	// The options given, not any in the caller's environment.
	env := slices.DeleteFunc(os.Environ(), func(kv string) bool { return strings.HasPrefix(kv, optionsEnv+"=") })
	c.Env = append(env, supervisorEnv+"="+name, optionsEnv+"="+optionsEnvValue())
	c.Stdout, c.Stderr = lf, lf
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := c.Start(); err != nil {
		fail("%v", err)
	}
	exited := make(chan error, 1)
	go func() { exited <- c.Wait() }()
	fmt.Printf("starting %s (log: %s); the first start provisions the guest, which takes a few minutes\n", name, logPath)
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	deadline := time.After(20 * time.Minute)
	for {
		select {
		case err := <-exited:
			tail(logPath, 20)
			fail("the supervisor exited: %v", err)
		case <-deadline:
			fail("not ready after 20 minutes; see %s", logPath)
		case <-tick.C:
			if _, err := os.Stat(ready); err == nil {
				fmt.Printf("%s is started (supervisor pid %d)\n  shell:   %[4]s ssh %[1]s\n  agent:   %[4]s %[3]s %[1]s\n",
					name, c.Process.Pid, agentCmd(), cli())
				if _, err := track.Editor.Find(); err == nil { // optional (setupEditor)
					fmt.Printf("  editor:  %s %s %s\n", cli(), track.Editor.Name(), name)
				}
				if b, err := os.ReadFile(tailscaleFile(state)); err == nil {
					fmt.Printf("  tailnet: %s\n", strings.TrimSpace(string(b)))
				}
				fmt.Printf("  stop:    %s stop %s\n", cli(), name)
				return
			}
		}
	}
}

func tail(path string, n int) {
	b, _ := os.ReadFile(path)
	lines := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	fmt.Fprintln(os.Stderr, strings.Join(lines, "\n"))
}

func down(state string) {
	pid := pidOf(state)
	if pid == 0 {
		return
	}
	_ = syscall.Kill(pid, syscall.SIGTERM)
	for i := 0; i < 90; i++ {
		if syscall.Kill(pid, 0) != nil {
			fmt.Println("stopped")
			return
		}
		time.Sleep(time.Second)
	}
	fail("the supervisor (pid %d) didn't stop in 90s", pid)
}

// stop stops the supervisor, and with it the sandbox.
func stop(name, state string) {
	if pidOf(state) == 0 {
		fmt.Println(name, "isn't started")
		return
	}
	down(state)
}

// sshCmd runs a login shell as the guest user, or cmd from the user's
// home, starting the sandbox first if it's stopped.
func sshCmd(name, state string, cmd []string) {
	msb, err := exec.LookPath("msb")
	if err != nil {
		fail("msb not found")
	}
	ensureStarted(name, state)
	fail("%v", syscall.Exec(msb, sshArgv(name, cmd, isTerminal(os.Stdin)), os.Environ()))
}

// sshArgv is the msb command line sshCmd runs: a tty for the shell, and
// for a command when stdin is a terminal.
func sshArgv(name string, cmd []string, tty bool) []string {
	if len(cmd) == 0 {
		return []string{"msb", "exec", "-t", "-u", guestUser, name, "--", "bash", "-l"}
	}
	return execArgv(name, "", cmd, tty)
}

// execArgv runs cmd as the guest user in a login shell (for its PATH),
// from dir (absolute), or the user's home.
func execArgv(name, dir string, cmd []string, tty bool) []string {
	argv := []string{"msb", "exec"}
	if tty {
		argv = append(argv, "-t")
	}
	cd := "cd"
	if dir != "" {
		cd = "cd " + dir
	}
	return append(append(argv, "-u", guestUser, name, "--", "bash", "-lc", cd+` && exec "$0" "$@"`), cmd...)
}

func isTerminal(f *os.File) bool {
	fi, err := f.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

// agentCLI runs the track's agent CLI in the sandbox with args (the
// agent's Args if none), from agent.Workspace, in a login shell (for its
// PATH). It starts the sandbox first if it's stopped.
func agentCLI(name, state string, args []string) {
	msb, err := exec.LookPath("msb")
	if err != nil {
		fail("msb not found")
	}
	ensureStarted(name, state)
	fail("%v", syscall.Exec(msb, agentArgv(name, args), os.Environ()))
}

// agentArgv is the msb command line agentCLI runs.
func agentArgv(name string, args []string) []string {
	if len(args) == 0 {
		args = track.Agent.Args()
	}
	return execArgv(name, agent.Workspace, append([]string{agentCmd()}, args...), true)
}
