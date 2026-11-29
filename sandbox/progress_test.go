package sandbox

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
	"time"

	m "github.com/superradcompany/microsandbox/sdk/go"
)

func TestLogStages(t *testing.T) {
	u := func(n uint64) *uint64 { return &n }
	pull := func(k m.PullEventKind, layer *uint64) m.CreationProgress {
		return m.CreationProgress{Kind: m.CreationProgressPull, Progress: m.CreationProgressDetail{Kind: k, LayerIndex: layer, LayerCount: u(2)}}
	}
	events := make(chan m.CreationProgress, 16)
	for _, e := range []m.CreationProgress{
		pull(m.PullEventLayerMaterializeStarted, u(0)),
		pull(m.PullEventLayerMaterializeProgress, u(0)),
		pull(m.PullEventLayerMaterializeComplete, u(0)),
		pull(m.PullEventStitchWritingVMDK, nil),
		pull(m.PullEventStitchWritingVMDK, nil),
		{Kind: m.CreationProgressStartup, Progress: m.CreationProgressDetail{Phase: m.StartupPhaseActivating}},
	} {
		events <- e
	}
	close(events)
	now := time.Unix(0, 0)
	clock := func() time.Time { now = now.Add(time.Second); return now }
	var buf bytes.Buffer
	logStagesAt(slog.New(slog.NewTextHandler(&buf, nil)), events, clock)
	var got []string
	for _, l := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		got = append(got, l[strings.Index(l, "msg="):])
	}
	want := []string{
		`msg="[create] pull layer_materialize layer 0/2" seconds=1`,
		`msg="[create] pull stitch_writing_vmdk" seconds=1`,
		`msg="[create] startup activating" seconds=1`,
		`msg="[create] done" seconds=6`,
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}
