// Command broker is a track's command for checks/gvisor/run.sh: the
// personal track, under a name of its own.
package main

import "github.com/stevenpelley/msb-jig/jig"

func main() {
	t := jig.Personal()
	t.Name = "gvisor-check"
	jig.Main(t)
}
