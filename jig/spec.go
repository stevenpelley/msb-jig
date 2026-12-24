package jig

import (
	"context"
	"log/slog"
	"os"

	"github.com/stevenpelley/msb-jig/broker"
	"github.com/stevenpelley/msb-jig/sandbox"
)

// openSandbox starts the sandbox through the backend, creating it the
// first time from c. Either way this process owns it. The environment
// applies to an existing sandbox too, so a sandbox from an older
// supervisor, or whose providers changed, follows; the names no longer
// set are removed (staleEnv).
func openSandbox(ctx context.Context, b sandbox.Backend, c config, log *slog.Logger) (sandbox.Guest, bool, error) {
	spec, err := sandboxSpec(c)
	if err != nil {
		return nil, false, err
	}
	spec.Log = log
	g, created, err := b.Open(ctx, spec)
	if err != nil {
		return nil, false, err
	}
	if err := recordEnv(c.state, spec.Env); err != nil {
		g.Close()
		return nil, false, err
	}
	return g, created, nil
}

// sandboxSpec is the sandbox for c.
func sandboxSpec(c config) (sandbox.Spec, error) {
	env := guestConfig(c).Env
	s := sandbox.Spec{
		Name: c.name, Image: c.image, MemoryMiB: c.memory, CPUs: c.cpus, DiskGiB: c.diskGiB,
		Env: env, EnvRemove: staleEnv(c.state, env),
		Disks: map[string]uint32{},
	}
	if !c.socket {
		// In socket mode nothing: the broker decides, and the guest has no
		// other way out.
		s.Egress = c.egress
	}
	if !c.proxy || c.socket {
		// The route to the broker; proxy mode needs none.
		s.VsockSocket, s.VsockPort = brokerSocket(c.state), brokerPort
	}
	for _, mt := range c.mounts {
		s.Mounts = append(s.Mounts, sandbox.Mount{Host: mt.Host, Guest: mt.Guest, ReadOnly: mt.ReadOnly, UID: guestUID})
	}
	if c.dockerGiB > 0 {
		s.Disks[dockerDir] = c.dockerGiB
	}
	// The broker's CA, which provision.sh's broker component trusts.
	if ca, err := os.ReadFile(broker.CAFile(c.state)); err == nil {
		s.Files = map[string]string{guestCA: string(ca)}
	} else if !os.IsNotExist(err) {
		return s, err
	}
	if c.proxy && !c.socket {
		// Every connection the policy allows goes to the broker, with the
		// password, which the backend reads from this process's
		// environment (newProxyPassword) on every start.
		s.Proxy = &sandbox.Proxy{Addr: c.proxyAddr, User: broker.ProxyUser, PasswordEnv: proxyPasswordEnv}
	}
	return s, nil
}
