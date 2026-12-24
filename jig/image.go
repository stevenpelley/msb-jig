package jig

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/stevenpelley/msb-jig/guest"
	"github.com/stevenpelley/msb-jig/sandbox"
)

// Sandbox images. Every new sandbox starts from an image built on the
// Mac (newSandboxImage): create builds it first, with Docker or Podman,
// which answer from their cache when nothing changed, so the guest never
// installs the harness's parts itself. <cli> build builds the same ahead
// of time:
//
//   - the base image, localhost/<cli>-base:<hash>, from the
//     Dockerfile and provision/ embedded in this binary
//     (guest/image.Dockerfile): baseImage (Ubuntu) with provision.sh's parts that depend
//     only on the image (imageComponents: packages, the agent user, git,
//     gh, glab, Docker, Claude Code). The engine caches it, so it's rebuilt
//     only when provision.sh changes;
//   - then, with -f, your Dockerfile on top of it (FROM
//     $JIG_BASE, passed as a build argument).
//
// It loads the result into microsandbox's image cache (msb load) unless
// it's there already, and records it in settings.json. Your Dockerfile
// is jig.yaml's image (config.go). A first start runs only what
// the image doesn't have (firstComponents): the broker's CA and settings.
// JIG_PLAIN_IMAGE=1 (or JIG_IMAGE) creates a sandbox from another image
// instead, such as plain Ubuntu (baseImage), with everything installed at
// its first start, for a Mac without Docker or Podman. A sandbox keeps the
// image it was created from: <cli> rm, then create, to move one to a
// new image.

// baseImage is the image the base image builds on, and the plain image
// sandboxes start from without one: JIG_BASE_IMAGE, default the track's. Its
// packages must suit provision/'s components (base uses apt).
func baseImage() string { return env("JIG_BASE_IMAGE", track.BaseImage) }

// sandboxImage is the image new sandboxes start from: JIG_IMAGE, else the
// last image build made, else plain Ubuntu. local is
// true for a built image, which msb can't pull.
func sandboxImage() (ref string, local bool) {
	if v := os.Getenv("JIG_IMAGE"); v != "" {
		return v, false
	}
	if s := LoadSettings(); s.Image != "" {
		return s.Image, true
	}
	return baseImage(), false
}

// build builds the image new sandboxes start from: jig.yaml's (the
// base image, then its Dockerfile), or with -f another Dockerfile on the
// base, once (not recorded: the next create builds jig.yaml's again).
func build(args []string) {
	fs := flag.NewFlagSet("build", flag.ExitOnError)
	fs.Usage = usage
	file := fs.String("f", "", "a Dockerfile, FROM $JIG_BASE (default: jig.yaml's image)")
	engine := fs.String("engine", "", "docker or podman (default: jig.yaml's, else the first of them that is installed and answers `info`, docker first)")
	_ = fs.Parse(args)
	ctxDir := filepath.Dir(*file)
	switch {
	case fs.NArg() == 1 && *file != "":
		ctxDir = fs.Arg(0)
	case fs.NArg() != 0:
		usage()
	}
	migrateImageSettings()
	c := loadJigConfig()
	configEngine(*engine, c)
	e := imageEngine(*engine)
	if e == "" {
		fail("neither docker nor podman is installed")
	}
	df, dctx := c.Dockerfile, c.Context
	if *file != "" {
		f, err1 := filepath.Abs(*file)
		d, err2 := filepath.Abs(ctxDir)
		if err := errors.Join(err1, err2); err != nil {
			fail("%v", err)
		}
		df, dctx = f, d
	}
	tag := buildImage(e, df, dctx)
	what := "jig.yaml's image"
	if *file != "" {
		what = *file + ", not recorded: the next create builds jig.yaml's image"
	}
	fmt.Printf("built %s (%s)\n(an existing sandbox keeps its image: %s rm <name>, then create, to move it)\n", tag, what, cli())
}

// newSandboxImage readies the image for a sandbox about to be created, and
// sets JIG_IMAGE to it for the supervisor (sandboxImage). For a sandbox
// that exists it does nothing: it keeps its image.
func newSandboxImage(name string) {
	ok, err := track.Backend.Exists(context.Background(), name)
	if err != nil {
		fail("%v", err)
	}
	if ok {
		return
	}
	if os.Getenv("JIG_PLAIN_IMAGE") == "1" {
		ref := env("JIG_IMAGE", baseImage())
		os.Setenv("JIG_IMAGE", ref)
		fmt.Printf("JIG_PLAIN_IMAGE=1: %s from %s; its first start installs everything (minutes)\n", name, ref)
		return
	}
	if v := os.Getenv("JIG_IMAGE"); v != "" {
		fmt.Printf("%s from JIG_IMAGE=%s\n", name, v)
		return
	}
	e := imageEngine("")
	if e == "" {
		fail("a new sandbox's image is built on the Mac with Docker or Podman, and neither is installed:\n" +
			"install one, or set JIG_PLAIN_IMAGE=1 to install everything in the guest at its first start (minutes)")
	}
	c := loadJigConfig()
	if c.Dockerfile != "" {
		if _, err := os.Stat(c.Dockerfile); err != nil {
			fail("your Dockerfile %s (jig.yaml's image, in %s): %v", c.Dockerfile, strings.Join(c.Files, " or "), err)
		}
	}
	what := "the base image"
	if c.Dockerfile != "" {
		what = "the base image and " + c.Dockerfile
	}
	fmt.Printf("building %s's image with %s: %s (from the cache when nothing changed)\n", name, e, what)
	os.Setenv("JIG_IMAGE", buildImage(e, c.Dockerfile, c.Context))
}

// imageEngine is the engine to build with: the one named, else JIG_ENGINE
// (set by create -engine too), else the first
// of docker and podman that is installed and answers `info` (a docker CLI
// with no daemon behind it, next to a Podman Desktop machine, is skipped).
// If none answers, the first installed, so the build shows the engine's
// own error; "" if none is installed.
func imageEngine(named string) string {
	if named == "" {
		named = os.Getenv("JIG_ENGINE")
	}
	if named != "" {
		if named != "docker" && named != "podman" {
			fail("-engine or JIG_ENGINE: docker or podman, not %q", named)
		}
		return named
	}
	first := ""
	for _, e := range []string{"docker", "podman"} {
		if _, err := exec.LookPath(e); err != nil {
			continue
		}
		if engineAnswers(e) {
			return e
		}
		if first == "" {
			first = e
		}
	}
	return first
}

// engineAnswers reports whether `<engine> info` succeeds within a few
// seconds. A variable so tests can replace it.
var engineAnswers = func(engine string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, engine, "info").Run() == nil
}

// buildImage builds the base image, then file on it if there is one,
// loads the result into microsandbox unless it's there, and records it.
func buildImage(engine, file, ctxDir string) string {
	sandbox.FindRuntime()
	t := time.Now()
	baseDir := baseContext()
	defer os.RemoveAll(baseDir)
	tag := buildBase(engine, baseDir)
	fmt.Printf("[image] base image took %.1fs\n", time.Since(t).Seconds())
	keep := []string{tag}
	if file != "" {
		t = time.Now()
		tag = buildUser(engine, file, ctxDir, baseDir)
		fmt.Printf("[image] %s took %.1fs\n", file, time.Since(t).Seconds())
		keep = append(keep, tag)
	}
	t = time.Now()
	if exec.Command("msb", "image", "inspect", tag).Run() == nil {
		fmt.Printf("[image] %s is already in microsandbox's cache (checked in %.1fs)\n", tag, time.Since(t).Seconds())
	} else {
		fmt.Printf("%s save %s | msb load -t %s\n", engine, tag, tag)
		if err := pipe(exec.Command(engine, "save", tag), exec.Command("msb", "load", "-t", tag)); err != nil {
			fail("loading the image into microsandbox: %v", err)
		}
		fmt.Printf("[image] loading into microsandbox took %.1fs\n", time.Since(t).Seconds())
	}
	t = time.Now()
	defer func() { fmt.Printf("[image] removing unused images took %.1fs\n", time.Since(t).Seconds()) }()
	s := LoadSettings()
	s.Image = tag
	SaveSettings(s)
	pruneImages(engine, keep)
	return tag
}

// buildUser builds file on the base image, tagged by the image's ID, so
// an unchanged build (from the cache) has the same tag and isn't loaded
// into microsandbox again, and a changed one gets a new tag (sandboxes made
// from the old one keep it).
//
// Docker builds it with bake, the base image a target in the same build
// (baseDir its context): a buildx builder on the docker-container
// driver (Podman Desktop's docker, for one) reads a FROM image only from
// a registry, never from the engine's own images, so a plain build FROM
// localhost/<cli>-base failed there (2026-11-30). The base target
// repeats buildBase's build, so it comes from the cache.
func buildUser(engine, file, ctxDir, baseDir string) string {
	if b, err := os.ReadFile(file); err == nil && hasSyntaxDirective(string(b)) {
		fmt.Fprintf(os.Stderr, "warning: %s has a # syntax= line: with Docker Desktop an external frontend spent 90s resolving the base image (localhost/...) on every build; the built-in one is enough unless you need its newer features\n", file)
	}
	if engine == "docker" {
		return bakeUser(file, ctxDir, baseDir)
	}
	idf, err := os.CreateTemp("", "msb-jig-iid-")
	if err != nil {
		fail("%v", err)
	}
	idf.Close()
	defer os.Remove(idf.Name())
	runCmd(engine, append(buildVerb(engine), "--platform", "linux/"+runtime.GOARCH,
		"--build-arg", "JIG_BASE="+baseTag(), "--iidfile", idf.Name(),
		"-f", file, ctxDir)...)
	b, err := os.ReadFile(idf.Name())
	if err != nil {
		fail("%v", err)
	}
	tag, err := userTag(string(b))
	if err != nil {
		fail("%s build: %v", engine, err)
	}
	runCmd(engine, "tag", strings.TrimSpace(string(b)), tag)
	return tag
}

// bakeUser builds file on the base image with docker buildx bake
// (buildUser), under a temporary tag, and tags the result by its ID.
func bakeUser(file, ctxDir, baseDir string) string {
	tmp := fmt.Sprintf("localhost/%s-build:%d", cli(), os.Getpid())
	def, err := bakeFile(baseDir, file, ctxDir, tmp)
	if err != nil {
		fail("%v", err)
	}
	f, err := os.CreateTemp("", "msb-jig-bake-*.json")
	if err != nil {
		fail("%v", err)
	}
	defer os.Remove(f.Name())
	if _, err := f.Write(def); err != nil {
		fail("%v", err)
	}
	f.Close()
	a := []string{"buildx", "bake", "-f", f.Name(), "--load", "--provenance=false", "--sbom=false"}
	// Bake reads only the working directory unless allowed more.
	for _, d := range slices.Compact([]string{baseDir, ctxDir, filepath.Dir(file)}) {
		a = append(a, "--allow=fs.read="+d)
	}
	runCmd("docker", append(a, "user")...)
	out, err := exec.Command("docker", "image", "inspect", "--format", "{{.Id}}", tmp).Output()
	if err != nil {
		fail("docker image inspect %s: %v", tmp, err)
	}
	tag, err := userTag(string(out))
	if err != nil {
		fail("docker buildx bake: %v", err)
	}
	runCmd("docker", "tag", tmp, tag)
	runCmd("docker", "rmi", tmp)
	return tag
}

// bakeFile is the bake definition bakeUser builds: the base image as the
// target "base", as buildBase builds it, and file as "user", tagged tmp,
// with the base target standing in for the base image's tag.
func bakeFile(baseDir, file, ctxDir, tmp string) ([]byte, error) {
	type target struct {
		Context    string            `json:"context"`
		Dockerfile string            `json:"dockerfile"`
		Args       map[string]string `json:"args"`
		Platforms  []string          `json:"platforms"`
		Contexts   map[string]string `json:"contexts,omitempty"`
		Tags       []string          `json:"tags,omitempty"`
	}
	platforms := []string{"linux/" + runtime.GOARCH}
	args := map[string]string{}
	for _, b := range baseArgs() {
		k, v, _ := strings.Cut(b, "=")
		args[k] = v
	}
	return json.Marshal(map[string]map[string]target{"target": {
		"base": {Context: baseDir, Dockerfile: filepath.Join(baseDir, "Dockerfile"), Args: args, Platforms: platforms},
		"user": {Context: ctxDir, Dockerfile: file, Args: map[string]string{"JIG_BASE": baseTag()}, Platforms: platforms,
			Contexts: map[string]string{baseTag(): "target:base"}, Tags: []string{tmp}},
	}})
}

// userTag names the user's image by its ID (sha256:<hex>, from --iidfile).
func userTag(id string) (string, error) {
	h := strings.TrimPrefix(strings.TrimSpace(id), "sha256:")
	if len(h) < 12 || strings.Trim(h, "0123456789abcdef") != "" {
		return "", fmt.Errorf("unexpected image ID %q", id)
	}
	return "localhost/" + cli() + ":" + h[:12], nil
}

// baseArgs are the base image's build arguments.
func baseArgs() []string {
	return []string{
		"SANDBOX_USER=" + guestUser,
		"SANDBOX_UID=" + strconv.Itoa(guestUID),
		"PROVISION_COMPONENTS=" + imageComponents(),
		"PROVISION_HASH=" + guest.ProvisionHash(provisionFiles()),
		"BASE_IMAGE=" + baseImage(),
	}
}

// baseDockerfile is the base image's Dockerfile: a layer per baked
// component.
func baseDockerfile() string {
	return guest.ImageDockerfile(provisionFiles(), strings.Fields(imageComponents()))
}

// baseTag names the base image by everything it's built from, the
// extra CAs included.
func baseTag() string {
	h := sha256.New()
	for _, s := range slices.Concat([]string{baseDockerfile()}, baseArgs(), extraCAs()) {
		fmt.Fprintf(h, "%d:%s", len(s), s)
	}
	return "localhost/" + cli() + "-base:" + hex.EncodeToString(h.Sum(nil)[:6])
}

// buildBase builds the base image in dir (baseContext).
func buildBase(engine, dir string) string {
	tag := baseTag()
	a := append(buildVerb(engine), "--platform", "linux/"+runtime.GOARCH, "-t", tag)
	for _, b := range baseArgs() {
		a = append(a, "--build-arg", b)
	}
	runCmd(engine, append(a, dir)...)
	return tag
}

// baseContext writes the base image's build context to a new temporary
// directory, for the caller to remove: the embedded Dockerfile and
// provision/, and the extra CAs (ca/).
func baseContext() string {
	dir, err := os.MkdirTemp("", "msb-jig-base-")
	if err != nil {
		fail("%v", err)
	}
	files := map[string]string{"Dockerfile": baseDockerfile(), "ca/README": "Extra CAs (" + cli() + " ca), one .crt each.\n"}
	for name, body := range provisionFiles() {
		files["provision/"+name] = body
	}
	for i, ca := range extraCAs() {
		files[fmt.Sprintf("ca/%d.crt", i+1)] = ca
	}
	for name, body := range files {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755); err != nil {
			fail("%v", err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			fail("%v", err)
		}
	}
	return dir
}

// buildVerb starts an image build. Docker's gets --load: with a buildx
// builder on the docker-container driver (Docker Desktop can make it the
// default) the result otherwise stays in the build cache, and docker save
// can't find it (seen 2026-11-25). With the docker driver --load is the
// default anyway. A Dockerfile FROM the base image (build -f) can't see
// it on the docker-container driver, which reads only registries, so
// buildUser builds that with bake.
func buildVerb(engine string) []string {
	if engine == "docker" {
		// No attestations: Docker Desktop's provenance records build times,
		// so the image's manifest digest changed on every build even when
		// every layer was cached, and a Dockerfile FROM it (-f) missed the
		// cache from its first layer on (2026-11-29: apt rebuilt in 298s,
		// the image loaded into microsandbox again). Podman adds none.
		return []string{"build", "--load", "--provenance=false", "--sbom=false"}
	}
	return []string{"build"}
}

// hasSyntaxDirective reports whether a Dockerfile names its frontend
// (# syntax=...). Parser directives come first, before any other line.
func hasSyntaxDirective(dockerfile string) bool {
	for _, l := range strings.Split(dockerfile, "\n") {
		l = strings.TrimSpace(l)
		if l == "" {
			continue
		}
		d, ok := strings.CutPrefix(l, "#")
		if !ok {
			return false
		}
		k, _, ok := strings.Cut(d, "=")
		if !ok {
			return false // a comment ends the directives
		}
		if strings.EqualFold(strings.TrimSpace(k), "syntax") {
			return true
		}
	}
	return false
}

// runCmd runs a command with our output, and fails if it does.
func runCmd(name string, args ...string) {
	c := exec.Command(name, args...)
	c.Stdout, c.Stderr = os.Stdout, os.Stderr
	fmt.Println(c.String())
	if err := c.Run(); err != nil {
		fail("%s %s: %v", name, args[0], err)
	}
}

// pipe runs a | b, with a's stdout into b's stdin and both stderrs ours.
func pipe(a, b *exec.Cmd) error {
	r, w := io.Pipe()
	a.Stdout, a.Stderr = w, os.Stderr
	b.Stdin, b.Stdout, b.Stderr = r, os.Stdout, os.Stderr
	if err := b.Start(); err != nil {
		return err
	}
	errA := a.Run()
	w.CloseWithError(errA)
	errB := b.Wait()
	if errA != nil {
		return fmt.Errorf("%s: %w", a.Args[0], errA)
	}
	return errB
}
