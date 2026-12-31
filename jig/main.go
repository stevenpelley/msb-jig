// Package jig is the harness CLI, as a library: a track (Track: its
// providers, agent, editor, VM runtime and base image) calls Main from its
// own command (named by Track.Name), as the personal track's does with
// Personal (docs/library-split.md).
// A sandbox is a microsandbox VM owned by a supervisor process that also
// serves the broker (docs/microsandbox.md); the commands taking a <name>
// manage one. The commands are a supplement to msb, not a replacement:
// where msb has a command of the same name (create, start, stop, rm, ssh),
// ours means the same, plus the broker, and everything msb already does
// (ls, inspect, logs, exec, cp) is left to it. usage lists them.
package jig

import (
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/stevenpelley/msb-jig/allowlist"
)

// providerUsage are the providers' login lines: every provider's, those
// an option offers marked with it.
func providerUsage() string {
	var b strings.Builder
	write := func(p ProviderCLI, option string) {
		u := p.Usage
		if u == "" {
			u = "login " + p.Name + "\n"
		}
		for _, line := range strings.SplitAfter(strings.TrimSuffix(u, "\n")+"\n", "\n") {
			if line != "" {
				b.WriteString("  " + line)
			}
		}
		if option != "" {
			b.WriteString("                          only with --" + option + "\n")
		}
	}
	for _, p := range track.Providers {
		write(p, "")
	}
	for _, o := range track.Options {
		for _, p := range o.Providers {
			write(p, o.Name)
		}
	}
	return b.String()
}

// tailscaleUsage is the tailscale command's lines, for a track that offers it.
func tailscaleUsage() string {
	if !offersTailscale() {
		return ""
	}
	return `  tailscale prune --idle <time>
                          delete sandboxes offline for longer (7d, 36h) from your tailnet,
                          every machine's, after listing them and asking (login
                          tailscale-prune); a pruned one joins again when started
`
}

// optionUsage is the usage's first line's options, and their section.
func optionUsage() (synopsis, section string) {
	if len(track.Options) == 0 {
		return "", ""
	}
	var b strings.Builder
	b.WriteString("\nOptions, before the command; a command that starts a sandbox passes them to it:\n")
	for _, o := range track.Options {
		var names []string
		for _, p := range o.Providers {
			names = append(names, p.Name)
		}
		b.WriteString("  " + pad("--"+o.Name, 24) + strings.TrimSuffix(o.Usage, "\n") + "\n")
		if len(names) > 0 {
			b.WriteString("                          (offers " + strings.Join(names, ", ") + ")\n")
		}
	}
	return " [--<option>...]", b.String()
}

func usage() {
	ag, ed, c := agentCmd(), track.Editor.Name(), cli()
	optSynopsis, optSection := optionUsage()
	fmt.Fprintln(os.Stderr, `usage: `+c+optSynopsis+` <command> ...
`+optSection+`
Sandboxes. Make one with create; the commands that use it start it if
it's stopped. Where msb has a command of the same name, ours does the
same, and also runs the sandbox's broker:
  create <name> [-v <host>:<guest>:ro|rw]... [-engine docker|podman]
                          create the sandbox and start it, as jig.yaml says (below).
                          -v mounts a Mac folder as msb create -v does, all three
                          parts required: <host> starts with / or ., <guest> is
                          under /mnt; it adds to jig.yaml's volumes. Every sandbox
                          also has ~/.`+c+`/<name>/share at /mnt/host (and ~/host).
                          -engine builds its image with that engine (JIG_ENGINE)
  start <name>            start it and its broker, in the background
                          (log: ~/.`+c+`/<name>/run.log)
  `+pad(ag+" <name> [arg...]", 24)+`run `+ag+` in the sandbox, from ~/workspace
  `+pad(ed+" <name> [dir]", 24)+`open `+ed+` on the sandbox, on dir (relative to the agent
                          user's home; default ~/workspace)
  ssh <name> [cmd...]     a login shell as the agent user, or cmd from its home
  stop <name>             stop the sandbox and its broker
  rm [-f] <name>          remove the sandbox and its disks; -f stops it first

Setting up:
  setup                   check what's needed, set up the editor profile if the editor is installed, build the base image
  login                   show what the broker uses for each provider (`+cliProviderNames()+`)
  login all               ask about each provider in turn (yes for those not logged in, unless optional) and
                          log in with the defaults; a failed login doesn't stop the rest
`+providerUsage()+`  logout [<provider>...]  forget them (all, if none named)
  build [-f <Dockerfile> [<context>]] [-engine docker|podman]
                          build the image new sandboxes start from, as create does:
                          the base (git, Docker, `+ag+`...), then jig.yaml's image.
                          -f builds that Dockerfile on the base instead, once (not
                          recorded). A sandbox keeps the image it was created from

jig.yaml, what create and build use: ./jig.yaml, then ~/.`+c+`/jig.yaml; the
local file's settings win, and flags win over both. Relative paths are the file's:
  volumes:                - <host>:<guest>:ro|rw, as -v takes them; the two files'
                          lists combine (the local file's wins for one <guest>)
  engine: docker|podman   the engine that builds the image
  image:                  your Dockerfile, which starts ARG JIG_BASE and FROM
    dockerfile: <path>    ${JIG_BASE}, put on the base image for every new sandbox
    context: <dir>        (default: its folder); image: {} for the base alone
  agent_login: broker|sandbox
                          who holds the agent's model credential: the broker (`+c+`
                          login) or the agent, signing in inside the sandbox (for
                          Claude Code, /login: what Remote Control needs). Default:
                          the broker if you're logged in when the sandbox starts

When something's wrong:
  denied <name>           hosts the sandbox was refused, most recent first
  allowlist               the hosts a new sandbox may reach (base, JIG_LAYERS,
                          ~/.`+c+`/allowlist.yaml)

Without a sandbox of `+c+`'s, for one another tool runs:
  broker <name>           serve the broker alone, in the foreground: an HTTP CONNECT proxy
                          on ~/.`+c+`/<name>/socket/broker.sock, which reaches the allowlist's
                          hosts and the providers. Changes to the allowlist's files apply
                          while it runs. Give the sandbox that socket and no network;
                          it prints what else the sandbox needs

Rarely:
  ca [<pem-file>...|--clear]
                          extra CA certificates the sandboxes trust, such as a
                          TLS-inspecting proxy's root; none given: show them
`+tailscaleUsage()+`  ssh-config <name>       write and print its OpenSSH Host block, for ssh or
                          another editor (`+ed+` writes it itself)
  self uninstall [--yes]  remove `+c+`: every sandbox, its state, the stored
                          tokens and this command

Environment, read by create:
  JIG_BROKER_MODE=server|proxy|socket
                          how the guest reaches the broker, default `+track.BrokerMode+`: server
                          (broker.internal names), proxy (microsandbox's outbound
                          proxy; the providers' hosts by their own names) or socket
                          (as proxy, but the broker is the only way out, so changes
                          to the allowlist's files apply while it runs; new)
  JIG_PLAIN_IMAGE=1       start from plain `+track.BaseImage+` and install everything in the
                          guest at the first start (minutes), without Docker or Podman
and by build and create: JIG_KEEP_IMAGES=1 keeps the images a build replaces,
  JIG_ENGINE=docker|podman
                          the engine that builds them (build and create -engine win);
                          default: the first of docker and podman that answers `+"`info`"+`

Everything else is msb's (microsandbox):
  msb ls                  every sandbox, running or stopped
  msb inspect <name>      one sandbox's configuration and status
  msb logs <name>         its output; msb ps, msb metrics
  msb exec -u agent <name> -- <cmd>, msb cp <src> <name>:<path>
                          only while it's started (`+c+` start): msb starts a
                          stopped sandbox without its broker
Stop and remove sandboxes with `+c+`, not msb stop or msb rm: `+c+`
also stops the broker and clears the sandbox's state.`)
	os.Exit(2)
}

// pad left-aligns s in a column of width n, or ends the line when it's
// longer, as the usage's other entries do.
func pad(s string, n int) string {
	if len(s) < n {
		return s + strings.Repeat(" ", n-len(s))
	}
	return s + "\n" + strings.Repeat(" ", n+2)
}

// supervisorEnv names the sandbox whose supervisor this process is: start
// runs the same executable with it set, instead of a command of its own.
const supervisorEnv = "JIG_SUPERVISOR"

// optionsEnv is the options start was given (Track.Options), comma
// separated, for the supervisor it runs. Only the supervisor reads it.
const optionsEnv = "JIG_OPTIONS"

// optionsGiven are the track's options on the command line, or, in the
// supervisor, in optionsEnv.
var optionsGiven = map[string]bool{}

// parseOptions takes the track's options from the start of the command
// line, and returns them and the rest. Anything else ends them: the
// options of a command, and the arguments it passes on (to the agent,
// ssh's command), are its own.
func parseOptions(args []string) (map[string]bool, []string) {
	given := map[string]bool{}
	for len(args) > 0 {
		name, ok := strings.CutPrefix(args[0], "--")
		if !ok || !slices.ContainsFunc(track.Options, func(o Option) bool { return o.Name == name }) {
			break
		}
		given[name] = true
		args = args[1:]
	}
	return given, args
}

// parseOptionsEnv reads optionsEnv, keeping the track's options only.
func parseOptionsEnv(v string) map[string]bool {
	given := map[string]bool{}
	for _, name := range strings.Split(v, ",") {
		if slices.ContainsFunc(track.Options, func(o Option) bool { return o.Name == name }) {
			given[name] = true
		}
	}
	return given
}

// optionsEnvValue is optionsEnv's value for the options given, in the
// track's order.
func optionsEnvValue() string {
	var names []string
	for _, o := range track.Options {
		if optionsGiven[o.Name] {
			names = append(names, o.Name)
		}
	}
	return strings.Join(names, ",")
}

// Main runs the command line for track t.
func Main(t Track) {
	track = t.withDefaults()
	if name := os.Getenv(supervisorEnv); name != "" {
		optionsGiven = parseOptionsEnv(os.Getenv(optionsEnv))
		os.Unsetenv(supervisorEnv)
		os.Unsetenv(optionsEnv)
		run(name, sandboxState(name))
		return
	}
	var rest []string
	optionsGiven, rest = parseOptions(os.Args[1:])
	if len(rest) < 1 {
		usage()
	}
	cmd, args := rest[0], rest[1:]
	switch {
	case cmd == track.Editor.Name():
		cmd = "editor"
	case cmd == agentCmd():
		cmd = "agent"
	case cmd == "editor" || cmd == "agent":
		usage()
	}
	switch cmd {
	case "setup":
		if len(args) != 0 {
			usage()
		}
		setup()
	case "login":
		login(args)
	case "logout":
		logout(args)
	case "build":
		build(args)
	case "ca":
		caCmd(args)
	case "tailscale":
		if !offersTailscale() {
			usage()
		}
		tailscaleCmd(args)
	case "allowlist":
		if len(args) != 0 {
			usage()
		}
		allowlistCmd()
	case "self":
		if len(args) == 0 || args[0] != "uninstall" {
			usage()
		}
		uninstall(args[1:])
	case "create":
		name, specs, engine, err := createArgs(args)
		if err != nil {
			fmt.Fprintln(os.Stderr, cli()+" create:", err)
			usage()
		}
		if engine != "" {
			os.Setenv("JIG_ENGINE", engine) // newSandboxImage reads it
		}
		migrateImageSettings()
		c := loadJigConfig()
		configEngine(engine, c)
		create(name, c, specs)
	case "rm":
		name, force, err := rmArgs(args)
		if err != nil {
			usage()
		}
		rm(name, sandboxState(name), force)
	case "agent", "ssh":
		if len(args) == 0 {
			usage()
		}
		state := sandboxState(args[0])
		if cmd == "agent" {
			agentCLI(args[0], state, args[1:])
		} else {
			sshCmd(args[0], state, args[1:])
		}
	case "editor":
		if len(args) != 1 && len(args) != 2 {
			usage()
		}
		code(args[0], sandboxState(args[0]), args[1:])
	case "start", "stop", "ssh-config", "denied", "broker":
		if len(args) != 1 {
			usage()
		}
		name, state := args[0], sandboxState(args[0])
		switch cmd {
		case "start":
			start(name, state)
		case "stop":
			stop(name, state)
		case "ssh-config":
			fmt.Print(sshConfig(name, state))
		case "denied":
			denied(state)
		case "broker":
			brokerCmd(name, state)
		}
	default:
		usage()
	}
}

// createArgs reads create's arguments: one name, -v or --volume mounts
// (-v spec, --volume spec, --volume=spec) and -engine docker|podman
// (also -engine=, --engine, --engine=), in any order.
func createArgs(args []string) (name string, specs []string, engine string, err error) {
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case a == "-v" || a == "--volume":
			if i+1 == len(args) {
				return "", nil, "", fmt.Errorf("%s needs <host>:<guest>:ro|rw", a)
			}
			i++
			specs = append(specs, args[i])
		case strings.HasPrefix(a, "--volume="):
			specs = append(specs, strings.TrimPrefix(a, "--volume="))
		case a == "-engine" || a == "--engine":
			if i+1 == len(args) {
				return "", nil, "", fmt.Errorf("%s needs docker or podman", a)
			}
			i++
			engine = args[i]
		case strings.HasPrefix(a, "-engine=") || strings.HasPrefix(a, "--engine="):
			if engine = a[strings.Index(a, "=")+1:]; engine == "" {
				return "", nil, "", fmt.Errorf("%s needs docker or podman", a[:strings.Index(a, "=")])
			}
		case strings.HasPrefix(a, "-"):
			return "", nil, "", fmt.Errorf("unknown flag %s", a)
		case name != "":
			return "", nil, "", fmt.Errorf("one sandbox name, not %s and %s", name, a)
		default:
			name = a
		}
	}
	if name == "" {
		return "", nil, "", fmt.Errorf("no sandbox name")
	}
	if engine != "" && engine != "docker" && engine != "podman" {
		return "", nil, "", fmt.Errorf("-engine: docker or podman, not %q", engine)
	}
	return name, specs, engine, nil
}

// rmArgs reads rm's arguments: one name, and -f or --force.
func rmArgs(args []string) (name string, force bool, err error) {
	for _, a := range args {
		switch {
		case a == "-f" || a == "--force":
			force = true
		case strings.HasPrefix(a, "-") || name != "":
			return "", false, fmt.Errorf("rm [-f] <name>")
		default:
			name = a
		}
	}
	if name == "" {
		return "", false, fmt.Errorf("rm [-f] <name>")
	}
	return name, force, nil
}

// agentCmd is the command that runs the track's agent CLI.
func agentCmd() string { return track.Agent.Command() }

// commands are the CLI's own commands, which the agent's and the
// editor's can't be.
var commands = []string{"create", "start", "ssh", "stop", "rm", "setup", "login", "logout", "build",
	"denied", "allowlist", "broker", "ca", "ssh-config", "self", "tailscale", "editor", "agent", "help"}

// allowlistCmd prints the hosts a new sandbox would reach: the base, the
// JIG_LAYERS files and the user's layer, less the hosts of the providers
// you're logged in to (allowed).
func allowlistCmd() {
	es, err := allowed(brokerConfig())
	if err != nil {
		fail("allowlist: %v", err)
	}
	fmt.Print(allowlist.Format(es))
}
