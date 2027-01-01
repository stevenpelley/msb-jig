package jig

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// jig.yaml: what create and build use, so they need no flags for what
// stays the same from one sandbox to the next (as sbx's sbxenv.yaml does
// for sbx). Two files, both optional: ./jig.yaml, in the folder create or
// build runs in, then <root>/jig.yaml (~/.<cli>/jig.yaml), the user's
// defaults. The local file's settings win:
//
//   - volumes: msb create -v's <host>:<guest>:ro|rw, as -v takes them
//     (host paths starting with . are relative to the file's folder). The
//     two files' lists are combined; for one guest path, the local file's
//     mount wins. create's -v adds more, and wins over both;
//   - engine: docker or podman, for the image. create -engine,
//     build -engine and JIG_ENGINE win;
//   - image: your Dockerfile, FROM ${JIG_BASE}, put on the base image for
//     every new sandbox (dockerfile; context, default its folder; both
//     relative to the file's folder). The local file's, if it has one, else
//     the user's; neither: the base image alone. build -f builds another
//     once, without recording it.
////   - agent_login: broker or sandbox, who holds the agent's model
//     credential (agentlogin.go); sandbox for Claude Code's Remote
//     Control.
//
// A path on the Mac (a volume's host, dockerfile, context) may start with
// ~, $HOME or ${HOME}, so that one file serves machines and people with
// different user names. Nothing else is expanded: -v's paths are the
// shell's to expand.
//
// Unknown keys are refused, so a misspelled one isn't ignored. What
// create reads is fixed for the sandbox it makes (mounts.json,
// sandbox.json in its state); a later change to the files applies to the
// next create.

// configName is the file's name, in the working folder and in the state
// root.
const configName = "jig.yaml"

// jigConfig is jig.yaml, combined from the files that exist, with paths
// absolute.
type jigConfig struct {
	Mounts []Mount
	Engine string
	// AgentLogin is broker, sandbox or "" (agentlogin.go).
	AgentLogin string
	// Dockerfile and Context are the user's image (build -f's), absolute;
	// "" for the base image alone.
	Dockerfile, Context string
	// Files are the files read, local first.
	Files []string
}

// configFile is one jig.yaml as written.
type configFile struct {
	Volumes    []string `yaml:"volumes"`
	Engine     string   `yaml:"engine"`
	AgentLogin string   `yaml:"agent_login"`
	Image      *struct {
		Dockerfile string `yaml:"dockerfile"`
		Context    string `yaml:"context"`
	} `yaml:"image"`
}

func globalConfigPath() string { return filepath.Join(stateRoot(), configName) }

// localConfigPath is ./jig.yaml, absolute; "" if the working folder is
// unknown.
func localConfigPath() string {
	wd, err := os.Getwd()
	if err != nil {
		return ""
	}
	return filepath.Join(wd, configName)
}

// readJigConfig reads the local and the user's jig.yaml and combines them.
func readJigConfig() (jigConfig, error) {
	var c jigConfig
	paths := []string{globalConfigPath()}
	if l := localConfigPath(); l != "" && l != paths[0] {
		paths = append(paths, l)
	}
	for _, p := range paths { // the user's first, so the local file's settings win
		f, err := readConfigFile(p)
		if err != nil {
			return jigConfig{}, err
		}
		if f == nil {
			continue
		}
		c.Files = slices.Insert(c.Files, 0, p)
		if err := c.apply(p, f); err != nil {
			return jigConfig{}, fmt.Errorf("%s: %w", p, err)
		}
	}
	return c, nil
}

// loadJigConfig is readJigConfig, failing on an error.
func loadJigConfig() jigConfig {
	c, err := readJigConfig()
	if err != nil {
		fail("%v", err)
	}
	return c
}

// readConfigFile reads one file; nil if it doesn't exist.
func readConfigFile(path string) (*configFile, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	var f configFile
	d := yaml.NewDecoder(bytes.NewReader(b))
	d.KnownFields(true)
	if err := d.Decode(&f); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &f, nil
}

// expandHome replaces a leading ~, $HOME or ${HOME}, alone or before a /,
// with the user's home folder. It takes a path or a volume's spec, whose
// host path ends at the first colon.
func expandHome(p string) (string, error) {
	for _, h := range []string{"~", "$HOME", "${HOME}"} {
		rest, ok := strings.CutPrefix(p, h)
		if !ok || (rest != "" && rest[0] != '/' && rest[0] != ':') {
			continue
		}
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("%s: %w", p, err)
		}
		return home + rest, nil
	}
	return p, nil
}

// apply puts file f, read from path, over c.
func (c *jigConfig) apply(path string, f *configFile) error {
	dir := filepath.Dir(path)
	rel := func(p string) (string, error) {
		p, err := expandHome(p)
		if err != nil || p == "" || filepath.IsAbs(p) {
			return p, err
		}
		return filepath.Join(dir, p), nil
	}
	seen := map[string]bool{}
	for _, spec := range f.Volumes {
		spec, err := expandHome(spec)
		if err != nil {
			return err
		}
		if strings.HasPrefix(spec, ".") {
			spec = filepath.Join(dir, spec)
		}
		mt, err := parseMount(spec)
		if err != nil {
			return err
		}
		if seen[mt.Guest] {
			return fmt.Errorf("volumes: two folders at %s", mt.Guest)
		}
		seen[mt.Guest] = true
		c.Mounts = withMount(c.Mounts, mt)
	}
	if f.Engine != "" {
		if f.Engine != "docker" && f.Engine != "podman" {
			return fmt.Errorf("engine: docker or podman, not %q", f.Engine)
		}
		c.Engine = f.Engine
	}
	if f.AgentLogin != "" {
		if f.AgentLogin != loginBroker && f.AgentLogin != loginSandbox {
			return fmt.Errorf("agent_login: broker or sandbox, not %q", f.AgentLogin)
		}
		c.AgentLogin = f.AgentLogin
	}
	if f.Image != nil {
		if f.Image.Dockerfile == "" {
			if f.Image.Context != "" {
				return fmt.Errorf("image: a context without a dockerfile")
			}
			c.Dockerfile, c.Context = "", "" // the base image alone, whatever the user's file says
		} else {
			var err error
			if c.Dockerfile, err = rel(f.Image.Dockerfile); err != nil {
				return err
			}
			if c.Context, err = rel(f.Image.Context); err != nil {
				return err
			}
			if c.Context == "" {
				c.Context = filepath.Dir(c.Dockerfile)
			}
		}
	}
	return nil
}

// withMount adds mt to ms, replacing a mount at the same guest path.
func withMount(ms []Mount, mt Mount) []Mount {
	if i := slices.IndexFunc(ms, func(o Mount) bool { return o.Guest == mt.Guest }); i >= 0 {
		ms = slices.Clone(ms)
		ms[i] = mt
		return ms
	}
	return append(ms, mt)
}

// configEngine sets JIG_ENGINE to jig.yaml's engine, unless a flag or
// the environment named one (imageEngine reads it).
func configEngine(flag string, c jigConfig) {
	if flag == "" && os.Getenv("JIG_ENGINE") == "" && c.Engine != "" {
		os.Setenv("JIG_ENGINE", c.Engine)
	}
}

// migrateImageSettings moves the Dockerfile build -f recorded in
// settings.json, before jig.yaml, to the user's jig.yaml, unless that
// file exists; then it's dropped, with a note. Run before reading the
// config, by the commands that build.
func migrateImageSettings() {
	s := LoadSettings()
	if s.legacyImageFile == "" {
		return
	}
	file, ctx := s.legacyImageFile, s.legacyImageContext
	s.legacyImageFile, s.legacyImageContext = "", ""
	g := globalConfigPath()
	if _, err := os.Stat(g); errors.Is(err, fs.ErrNotExist) {
		b, _ := yaml.Marshal(map[string]any{"image": map[string]string{"dockerfile": file, "context": ctx}})
		if err := os.WriteFile(g, b, 0o600); err != nil {
			fail("%v", err)
		}
		fmt.Printf("moved your Dockerfile (%s), which build -f recorded, to %s\n", file, g)
	} else {
		fmt.Fprintf(os.Stderr, "warning: your Dockerfile %s, which build -f recorded in settings.json, is no longer used: %s exists, so add to it\n  image:\n    dockerfile: %s\n    context: %s\n", file, g, file, ctx)
	}
	SaveSettings(s)
}
