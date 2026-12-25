package awsmcp

import (
	"context"
	"testing"
	"time"
)

// A caller learns that the proxy died (done) a little before runChild
// forgets it. A call in between waits for the next proxy.
func TestChildSkipsADeadProxy(t *testing.T) {
	dead, next := &awsChild{done: make(chan struct{})}, &awsChild{done: make(chan struct{})}
	close(dead.done)
	a := &Bridge{cur: dead, ready: make(chan struct{})}
	if c, err := a.child(context.Background(), 10*time.Millisecond); err == nil {
		t.Fatalf("got %p, want none (the dead one is %p)", c, dead)
	}
	go func() {
		a.setChild(nil, nil)
		a.setChild(next, nil)
	}()
	if c, err := a.child(context.Background(), 10*time.Second); c != next {
		t.Errorf("got %p, %v; want the next proxy, %p", c, err, next)
	}
}
