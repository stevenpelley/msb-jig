package jig

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/stevenpelley/msb-jig/guest"
)

func TestParseImageFile(t *testing.T) {
	baked, hash := parseImageFile("components=base git docker claude\nprovision=abc123\n")
	want := map[string]bool{"base": true, "git": true, "docker": true, "claude": true}
	if !reflect.DeepEqual(baked, want) || hash != "abc123" {
		t.Errorf("got %v %q", baked, hash)
	}
	if baked, hash := parseImageFile(""); len(baked) != 0 || hash != "" {
		t.Errorf("empty: got %v %q", baked, hash)
	}
}

// The base image bakes only parts the supervisor would otherwise run at
// the first start, and its Dockerfile records them for it.
func TestImageComponents(t *testing.T) {
	all := strings.Fields(components(config{dockerGiB: 1}))
	for _, p := range strings.Fields(imageComponents()) {
		if !strings.Contains(" "+strings.Join(all, " ")+" ", " "+p+" ") {
			t.Errorf("%s is baked but not a first-start component", p)
		}
	}
	df := baseDockerfile()
	for _, s := range []string{"ARG PROVISION_COMPONENTS", "ARG PROVISION_HASH", imageFile} {
		if !strings.Contains(df, s) {
			t.Errorf("image.Dockerfile lacks %q", s)
		}
	}
	if baseTag() != baseTag() || !strings.HasPrefix(baseTag(), "localhost/testjig-base:") {
		t.Errorf("baseTag %q", baseTag())
	}
}

// The base image's Dockerfile has a layer per baked component, in
// provision.sh's order, each copying only its own file; the arguments
// that change with any provision file come after them all.
func TestBaseDockerfileLayers(t *testing.T) {
	df := baseDockerfile()
	if strings.Contains(df, "COMPONENT LAYERS") || strings.Contains(df, "COPY provision/ ") {
		t.Fatalf("not expanded:\n%s", df)
	}
	last := -1
	for _, name := range strings.Fields(imageComponents()) {
		i := strings.Index(df, "PROVISION_COMPONENTS="+name+" ")
		if i < 0 || i < last {
			t.Errorf("%s: layer missing or out of order:\n%s", name, df)
		}
		last = i
	}
	if n, want := strings.Count(df, "\nRUN SANDBOX_USER="), len(strings.Fields(imageComponents())); n != want {
		t.Errorf("%d component layers, want %d", n, want)
	}
	if !strings.Contains(df, "COPY provision/components/70-claude.sh /opt/msb-jig/provision/components/\n") {
		t.Errorf("claude's layer copies more than its file:\n%s", df)
	}
	if strings.Index(df, "ARG PROVISION_HASH") < last {
		t.Errorf("PROVISION_HASH before a component layer: any provision change would rebuild it")
	}
	files := map[string]string{"components/20-base.sh": "", "components/50-broker.sh": "", "lib.sh": ""}
	if g := guest.ImageDockerfile(files, []string{"base"}); strings.Contains(g, "50-broker.sh") || !strings.Contains(g, "20-base.sh") {
		t.Errorf("only the named components get layers:\n%s", g)
	}
}

// Docker's builds load the result into its image store (a buildx
// docker-container builder otherwise keeps it only in the build cache);
// Podman's don't take the flag. Docker's add no attestations, which
// would change the image's digest on every build.
func TestBuildVerb(t *testing.T) {
	if got := strings.Join(buildVerb("docker"), " "); got != "build --load --provenance=false --sbom=false" {
		t.Errorf("docker: %v", got)
	}
	if got := buildVerb("podman"); len(got) != 1 {
		t.Errorf("podman: %v", got)
	}
}

func TestHasSyntaxDirective(t *testing.T) {
	for in, want := range map[string]bool{
		"# syntax=docker/dockerfile:1.7\nFROM x\n":          true,
		"#escape=`\n# Syntax = docker/dockerfile:1\nFROM x": true,
		"# a comment\n# syntax=docker/dockerfile:1.7\n":     false,
		"FROM x\n# syntax=docker/dockerfile:1.7\n":          false,
		"ARG JIG_BASE\nFROM ${JIG_BASE}\n":                  false,
	} {
		if got := hasSyntaxDirective(in); got != want {
			t.Errorf("%q: %v, want %v", in, got, want)
		}
	}
}

// The bake file builds the base as buildBase does (so it comes from the
// cache) and the user's Dockerfile with that target in place of the base
// image's tag, which a docker-container builder can't read locally.
func TestBakeFile(t *testing.T) {
	b, err := bakeFile("/tmp/base", "/home/u/img/Dockerfile", "/home/u/img", "localhost/testjig-build:1")
	if err != nil {
		t.Fatal(err)
	}
	var def struct {
		Target map[string]struct {
			Context, Dockerfile string
			Args, Contexts      map[string]string
			Platforms, Tags     []string
		}
	}
	if err := json.Unmarshal(b, &def); err != nil {
		t.Fatal(err)
	}
	base, user := def.Target["base"], def.Target["user"]
	if base.Context != "/tmp/base" || base.Dockerfile != "/tmp/base/Dockerfile" || len(base.Tags) != 0 {
		t.Errorf("base %+v", base)
	}
	for _, a := range baseArgs() {
		k, v, _ := strings.Cut(a, "=")
		if base.Args[k] != v {
			t.Errorf("base arg %s = %q, want %q", k, base.Args[k], v)
		}
	}
	if len(base.Args) != len(baseArgs()) {
		t.Errorf("base args %v", base.Args)
	}
	if user.Context != "/home/u/img" || user.Dockerfile != "/home/u/img/Dockerfile" ||
		user.Args["JIG_BASE"] != baseTag() || user.Contexts[baseTag()] != "target:base" ||
		!reflect.DeepEqual(user.Tags, []string{"localhost/testjig-build:1"}) ||
		!reflect.DeepEqual(user.Platforms, base.Platforms) || len(base.Platforms) != 1 {
		t.Errorf("user %+v", user)
	}
}

// A docker CLI with no daemon behind it (Podman Desktop's machine is the
// engine) is skipped for podman; with no engine answering, the first
// installed is used, so its own error shows.
func TestImageEngineSkipsDeadEngine(t *testing.T) {
	dir := t.TempDir()
	for _, e := range []string{"docker", "podman"} {
		if err := os.WriteFile(filepath.Join(dir, e), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir)
	old := engineAnswers
	t.Cleanup(func() { engineAnswers = old })

	for _, c := range []struct {
		name  string
		alive map[string]bool
		want  string
	}{
		{"both answer", map[string]bool{"docker": true, "podman": true}, "docker"},
		{"only podman answers", map[string]bool{"podman": true}, "podman"},
		{"none answers", nil, "docker"},
	} {
		engineAnswers = func(e string) bool { return c.alive[e] }
		if got := imageEngine(""); got != c.want {
			t.Errorf("%s: imageEngine = %q, want %q", c.name, got, c.want)
		}
	}
	engineAnswers = func(string) bool { return false }
	if got := imageEngine("podman"); got != "podman" {
		t.Errorf("named engine = %q, want podman", got)
	}
	t.Setenv("JIG_ENGINE", "podman")
	if got := imageEngine(""); got != "podman" {
		t.Errorf("JIG_ENGINE=podman: imageEngine = %q, want podman", got)
	}
	if got := imageEngine("docker"); got != "docker" {
		t.Errorf("the flag must win over JIG_ENGINE: got %q, want docker", got)
	}
	t.Setenv("JIG_ENGINE", "")
	t.Setenv("PATH", t.TempDir())
	if got := imageEngine(""); got != "" {
		t.Errorf("none installed: imageEngine = %q, want empty", got)
	}
}
