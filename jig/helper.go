package jig

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/stevenpelley/msb-jig/sandbox"
)

// Socket mode's helper (guest/helper.py): the guest's DNS, HTTP and HTTPS,
// over the vsock route to the broker. It isn't a boundary: without it the
// guest reaches nothing but the same route.

const (
	helperFile = "/root/broker-helper.py"
	helperLog  = "/var/log/broker-helper.log"
)

// helperJob runs the helper. The host is vsock's address 2.
// With tailnet it also takes the other sandboxes' SSH connections, once
// their sshd is set up (sshInSetup).
func helperJob(tailnet bool) string {
	ssh := ""
	if tailnet {
		ssh = " sshd " + sshInConfig
	}
	return fmt.Sprintf("exec python3 %s vsock:2:%d%s >>%s 2>&1", helperFile, brokerPort, ssh, helperLog)
}

// helperWait is how long awaitHelper waits.
var helperWait = 30 * time.Second

// awaitHelper returns once the guest's network goes through the helper. Both
// signs are this start's: the link goes with the VM, and microsandbox puts
// its own resolv.conf back at a start.
func awaitHelper(ctx context.Context, sb sandbox.Guest) error {
	const ready = `[ -e /sys/class/net/broker0 ] && grep -q '^nameserver 198\.18\.0\.1$' /etc/resolv.conf`
	for end := time.Now().Add(helperWait); time.Now().Before(end) && ctx.Err() == nil; time.Sleep(200 * time.Millisecond) {
		if _, code, err := sb.Run(ctx, ready); err != nil {
			return fmt.Errorf("the helper: %w", err)
		} else if code == 0 {
			return nil
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	out, _, _ := sb.Run(ctx, "command -v python3 || echo 'the image has no python3, which socket mode needs (JIG_PLAIN_IMAGE has none)'; tail -n 5 "+helperLog)
	return fmt.Errorf("the guest's helper didn't start:\n%s", strings.TrimSpace(out))
}
