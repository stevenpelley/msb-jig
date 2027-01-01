package jig

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// configDirs makes a state root (the user's jig.yaml) and a working
// folder (the local one), and changes to the working folder.
func configDirs(t *testing.T) (global, local string) {
	t.Helper()
	root, wd := t.TempDir(), t.TempDir()
	t.Setenv("JIG_STATE", root)
	t.Chdir(wd)
	return filepath.Join(root, configName), filepath.Join(wd, configName)
}

// No files: nothing set.
func TestJigConfigNone(t *testing.T) {
	configDirs(t)
	c, err := readJigConfig()
	if err != nil || !reflect.DeepEqual(c, jigConfig{}) {
		t.Errorf("%+v %v", c, err)
	}
}

// The user's file alone; relative paths are the file's folder's.
func TestJigConfigGlobal(t *testing.T) {
	global, _ := configDirs(t)
	dir := filepath.Dir(global)
	repos := filepath.Join(dir, "repos")
	if err := os.MkdirAll(repos, 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, global, "volumes:\n  - ./repos:/mnt/repos:rw\nengine: podman\nimage:\n  dockerfile: image/Dockerfile\n")
	c, err := readJigConfig()
	if err != nil {
		t.Fatal(err)
	}
	want := jigConfig{Mounts: []Mount{{Host: repos, Guest: "/mnt/repos"}}, Engine: "podman",
		Dockerfile: filepath.Join(dir, "image/Dockerfile"), Context: filepath.Join(dir, "image"), Files: []string{global}}
	if !reflect.DeepEqual(c, want) {
		t.Errorf("got  %+v\nwant %+v", c, want)
	}
}

// The local file's settings win; the volumes are combined, the local
// file's winning for a guest path both name.
func TestJigConfigLocalWins(t *testing.T) {
	global, local := configDirs(t)
	a, b, d := t.TempDir(), t.TempDir(), t.TempDir()
	writeFile(t, global, "volumes:\n  - "+a+":/mnt/a:rw\n  - "+b+":/mnt/b:rw\nengine: podman\nimage:\n  dockerfile: /g/Dockerfile\n  context: /g\n")
	writeFile(t, local, "volumes:\n  - "+d+":/mnt/b:ro\n  - "+d+":/mnt/d:ro\nengine: docker\nimage:\n  dockerfile: Dockerfile.dev\n  context: ctx\n")
	c, err := readJigConfig()
	if err != nil {
		t.Fatal(err)
	}
	wd := filepath.Dir(local)
	want := jigConfig{
		Mounts:     []Mount{{Host: a, Guest: "/mnt/a"}, {Host: d, Guest: "/mnt/b", ReadOnly: true}, {Host: d, Guest: "/mnt/d", ReadOnly: true}},
		Engine:     "docker",
		Dockerfile: filepath.Join(wd, "Dockerfile.dev"), Context: filepath.Join(wd, "ctx"),
		Files: []string{local, global},
	}
	if !reflect.DeepEqual(c, want) {
		t.Errorf("got  %+v\nwant %+v", c, want)
	}

	// A local file without engine or image keeps the user's.
	writeFile(t, local, "volumes: []\n")
	if c, err = readJigConfig(); err != nil || c.Engine != "podman" || c.Dockerfile != "/g/Dockerfile" || c.Context != "/g" || len(c.Mounts) != 2 {
		t.Errorf("%+v %v", c, err)
	}
	// An empty image: the base image alone, whatever the user's file says.
	writeFile(t, local, "image: {}\n")
	if c, err = readJigConfig(); err != nil || c.Dockerfile != "" || c.Context != "" {
		t.Errorf("%+v %v", c, err)
	}
	// An empty file is no settings.
	writeFile(t, local, "")
	if c, err = readJigConfig(); err != nil || c.Engine != "podman" {
		t.Errorf("%+v %v", c, err)
	}
}

// ~, $HOME and ${HOME} at the start of a path are the user's home folder.
func TestJigConfigHome(t *testing.T) {
	_, local := configDirs(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	repos := filepath.Join(home, "repos")
	if err := os.MkdirAll(repos, 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, local, "volumes:\n  - ~/repos:/mnt/a:rw\n  - $HOME/repos:/mnt/b:ro\n  - ${HOME}/repos:/mnt/c:rw\n  - ~:/mnt/d:ro\nimage:\n  dockerfile: ~/image/Dockerfile\n  context: $HOME/ctx\n")
	c, err := readJigConfig()
	if err != nil {
		t.Fatal(err)
	}
	want := jigConfig{
		Mounts: []Mount{{Host: repos, Guest: "/mnt/a"}, {Host: repos, Guest: "/mnt/b", ReadOnly: true},
			{Host: repos, Guest: "/mnt/c"}, {Host: home, Guest: "/mnt/d", ReadOnly: true}},
		Dockerfile: filepath.Join(home, "image/Dockerfile"), Context: filepath.Join(home, "ctx"), Files: []string{local},
	}
	if !reflect.DeepEqual(c, want) {
		t.Errorf("got  %+v\nwant %+v", c, want)
	}
	// Another user's home and other variables aren't expanded.
	for _, host := range []string{"~someone/repos", "$HOMES/repos", "$OTHER/repos"} {
		writeFile(t, local, "volumes:\n  - "+host+":/mnt/a:rw\n")
		if _, err := readJigConfig(); err == nil {
			t.Errorf("%s: want an error", host)
		}
	}
}

// Mistakes name the file.
func TestJigConfigErrors(t *testing.T) {
	_, local := configDirs(t)
	dir := t.TempDir()
	for _, body := range []string{
		"volume:\n  - " + dir + ":/mnt/a:rw\n", // misspelled
		"volumes:\n  - " + dir + ":/mnt/a\n",   // no mode
		"volumes:\n  - " + dir + ":/mnt/a:rw\n  - " + dir + ":/mnt/a:ro\n",
		"volumes:\n  - " + dir + "/missing:/mnt/a:rw\n",
		"engine: lxc\n",
		"image:\n  context: x\n",
		"image:\n  file: Dockerfile\n",
		"volumes: [\n",
	} {
		writeFile(t, local, body)
		if _, err := readJigConfig(); err == nil || !strings.Contains(err.Error(), local) {
			t.Errorf("%q: %v, want an error naming %s", body, err, local)
		}
	}
}

// jig.yaml's engine applies unless a flag or JIG_ENGINE names one.
func TestConfigEngine(t *testing.T) {
	t.Setenv("JIG_ENGINE", "")
	configEngine("", jigConfig{Engine: "podman"})
	if got := os.Getenv("JIG_ENGINE"); got != "podman" {
		t.Errorf("JIG_ENGINE %q", got)
	}
	t.Setenv("JIG_ENGINE", "docker")
	configEngine("", jigConfig{Engine: "podman"})
	if got := os.Getenv("JIG_ENGINE"); got != "docker" {
		t.Errorf("the environment must win: %q", got)
	}
	t.Setenv("JIG_ENGINE", "")
	configEngine("docker", jigConfig{Engine: "podman"})
	if got := os.Getenv("JIG_ENGINE"); got != "" {
		t.Errorf("the flag must win: %q", got)
	}
}

// The Dockerfile build -f recorded moves to the user's jig.yaml; if that
// file exists, it's dropped with a warning. Either way settings.json
// loses it.
func TestMigrateImageSettings(t *testing.T) {
	global, _ := configDirs(t)
	writeFile(t, settingsPath(), `{"image":"i","image_file":"/c/Dockerfile","image_context":"/c"}`)
	migrateImageSettings()
	c, err := readJigConfig()
	if err != nil || c.Dockerfile != "/c/Dockerfile" || c.Context != "/c" {
		t.Errorf("moved: %+v %v", c, err)
	}
	if s := LoadSettings(); s.legacyImageFile != "" || s.Image != "i" {
		t.Errorf("settings: %+v", s)
	}

	writeFile(t, global, "engine: docker\n")
	writeFile(t, settingsPath(), `{"image_file":"/d/Dockerfile","image_context":"/d"}`)
	migrateImageSettings()
	if c, err := readJigConfig(); err != nil || c.Dockerfile != "" || c.Engine != "docker" {
		t.Errorf("an existing file is left alone: %+v %v", c, err)
	}
	if s := LoadSettings(); s.legacyImageFile != "" {
		t.Errorf("settings: %+v", s)
	}
	migrateImageSettings() // nothing left to move
}
