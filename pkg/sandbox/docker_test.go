//go:build linux || darwin

package sandbox

import (
	"context"
	"encoding/csv"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestDockerExecHelper(t *testing.T) {
	if os.Getenv("RIVET_TEST_DOCKER_HELPER") != "1" {
		return
	}
	sb, err := newDocker(Config{
		RootDir:     os.Getenv("RIVET_TEST_DOCKER_ROOT"),
		TaskfileDir: os.Getenv("RIVET_TEST_DOCKER_TASKFILE"),
		DockerImage: os.Getenv("RIVET_TEST_DOCKER_IMAGE"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := sb.Enter(); err != nil {
		t.Fatal(err)
	}
	t.Fatal("Enter returned without replacing the process")
}

func TestDockerExec(t *testing.T) {
	t.Setenv(DockerImageEnv, "")
	dir := t.TempDir()
	workDir := filepath.Join(dir, "project,with comma")
	if err := os.Mkdir(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	dockerPath := filepath.Join(dir, "docker")
	script := "#!/bin/sh\nprintf '%s\\0' \"$@\" > \"$RIVET_TEST_DOCKER_OUTPUT\"\nprintf 'docker output\\n'\nexit 23\n"
	if err := os.WriteFile(dockerPath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	outputPath := filepath.Join(dir, "argv")

	run := func(t *testing.T) []string {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestDockerExecHelper$", "--", "argument with spaces")
		cmd.Dir = workDir
		cmd.Env = append(os.Environ(),
			"PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"),
			"RIVET_TEST_DOCKER_HELPER=1",
			"RIVET_TEST_DOCKER_ROOT="+dir,
			"RIVET_TEST_DOCKER_TASKFILE="+dir,
			"RIVET_TEST_DOCKER_IMAGE="+os.Getenv(DockerImageEnv),
			"RIVET_TEST_DOCKER_OUTPUT="+outputPath,
			"RIVET_TEST_DOCKER_SECRET=example-value",
			activeEnvKey+"=0",
		)
		output, err := cmd.CombinedOutput()
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) || exitErr.ExitCode() != 23 {
			t.Fatalf("docker exit = %v, output = %s", err, output)
		}
		if string(output) != "docker output\n" {
			t.Fatalf("docker output = %q", output)
		}
		data, err := os.ReadFile(outputPath)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Split(strings.TrimSuffix(string(data), "\x00"), "\x00")
	}

	args := run(t)
	assertDockerOption(t, args, "--network", "bridge")
	assertDockerOption(t, args, "--workdir", workDir)
	assertDockerOption(t, args, "--entrypoint", "/usr/local/bin/rivet")
	assertDockerOption(t, args, "--env", "RIVET_TEST_DOCKER_SECRET")
	assertDockerOption(t, args, "--env", activeEnvKey+"=1")
	if slices.Contains(args, "example-value") || slices.Contains(args, activeEnvKey) {
		t.Fatalf("unexpected environment arguments: %q", args)
	}
	if !slices.Contains(args, defaultDockerImage) ||
		args[len(args)-1] != "argument with spaces" {
		t.Fatalf("unexpected image or Rivet arguments: %q", args)
	}

	var mounts [][]string
	for i := 0; i+1 < len(args); i++ {
		if args[i] == "--mount" {
			fields, err := csv.NewReader(strings.NewReader(args[i+1])).Read()
			if err != nil {
				t.Fatal(err)
			}
			mounts = append(mounts, fields)
		}
	}
	rivetDir := filepath.Join(workDir, ".rivet")
	if len(mounts) != 3 ||
		!slices.Equal(mounts[0], []string{"type=bind", "src=" + dir, "dst=" + dir, "readonly"}) ||
		!slices.Equal(mounts[1], []string{"type=bind", "src=" + workDir, "dst=" + workDir}) ||
		!slices.Equal(mounts[2], []string{"type=bind", "src=" + rivetDir, "dst=" + rivetDir, "readonly"}) {
		t.Fatalf("mounts = %q", mounts)
	}

	configPath := filepath.Join(workDir, ".rivet", "docker.yml")
	content := `image: custom/image:tag
entrypoint: /rivet
network: none
pass_environment: true
mounts:
  - source: shared
    target: /shared
    read_only: true
  - source: readonly-workdir
    target: /readonly-workdir
    read_only: true
run_args:
  - --read-only
`
	if err := os.WriteFile(configPath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(DockerImageEnv, "override/image:tag")
	args = run(t)
	assertDockerOption(t, args, "--network", "none")
	assertDockerOption(t, args, "--entrypoint", "/rivet")
	assertDockerOption(t, args, "--env", activeEnvKey+"=1")
	if !slices.Contains(args, "RIVET_TEST_DOCKER_SECRET") || slices.Contains(args, "example-value") ||
		slices.Contains(args, DockerImageEnv) || !slices.Contains(args, "--read-only") ||
		!slices.Contains(args, "override/image:tag") || slices.Contains(args, "custom/image:tag") {
		t.Fatalf("custom arguments = %q", args)
	}
	sharedMount, err := dockerMount(filepath.Join(workDir, "shared"), "/shared", true)
	if err != nil {
		t.Fatal(err)
	}
	assertDockerOption(t, args, "--mount", sharedMount)
	readonlyWorkdirMount, err := dockerMount(filepath.Join(workDir, "readonly-workdir"), "/readonly-workdir", true)
	if err != nil {
		t.Fatal(err)
	}
	assertDockerOption(t, args, "--mount", readonlyWorkdirMount)
	rootMount, err := dockerMount(dir, dir, true)
	if err != nil {
		t.Fatal(err)
	}
	assertDockerOption(t, args, "--mount", rootMount)
	workMount, err := dockerMount(workDir, workDir, false)
	if err != nil {
		t.Fatal(err)
	}
	assertDockerOption(t, args, "--mount", workMount)
	got, err := os.ReadFile(configPath)
	if err != nil || string(got) != content {
		t.Fatalf("config changed: %q, error: %v", got, err)
	}
}

func TestDockerImageIgnoresLaterEnvironment(t *testing.T) {
	dir := t.TempDir()
	script := "#!/bin/sh\nprintf '%s\\0' \"$@\" > \"$RIVET_TEST_DOCKER_OUTPUT\"\n"
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name         string
		trustedImage string
		wantImage    string
	}{
		{name: "default image", wantImage: defaultDockerImage},
		{name: "trusted override", trustedImage: "approved/image:tag", wantImage: "approved/image:tag"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			workDir := t.TempDir()
			outputPath := filepath.Join(workDir, "argv")
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestDockerExecHelper$")
			cmd.Dir = workDir
			cmd.Env = append(os.Environ(),
				"PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"),
				"RIVET_TEST_DOCKER_HELPER=1",
				"RIVET_TEST_DOCKER_ROOT=",
				"RIVET_TEST_DOCKER_TASKFILE=",
				"RIVET_TEST_DOCKER_IMAGE="+tc.trustedImage,
				"RIVET_TEST_DOCKER_OUTPUT="+outputPath,
				DockerImageEnv+"=injected/image:tag",
				activeEnvKey+"=0",
			)
			if output, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("helper failed: %v\n%s", err, output)
			}
			data, err := os.ReadFile(outputPath)
			if err != nil {
				t.Fatal(err)
			}
			args := strings.Split(strings.TrimSuffix(string(data), "\x00"), "\x00")
			entrypoint := slices.Index(args, "--entrypoint")
			if entrypoint < 0 || entrypoint+2 >= len(args) || args[entrypoint+2] != tc.wantImage {
				t.Fatalf("unexpected image in arguments: %q, want %q", args, tc.wantImage)
			}
			if slices.Contains(args, DockerImageEnv) || slices.Contains(args, "injected/image:tag") {
				t.Fatalf("injected image or environment variable forwarded: %q", args)
			}
		})
	}
}

func TestDockerMounts(t *testing.T) {
	dir := t.TempDir()
	workDir := filepath.Join(dir, "project")
	rivetDir := filepath.Join(workDir, ".rivet")
	rivetMount := dockerMountConfig{Source: rivetDir, Target: rivetDir, ReadOnly: true}
	sb := &Docker{config: Config{RootDir: workDir, TaskfileDir: workDir}}
	cfg, err := readDockerConfig(writeDockerConfig(t, defaultDockerConfig))
	if err != nil {
		t.Fatal(err)
	}
	mounts, err := sb.mounts(cfg.Mounts, workDir)
	if err != nil {
		t.Fatal(err)
	}
	want := []dockerMountConfig{{Source: workDir, Target: workDir}, rivetMount}
	if !slices.Equal(mounts, want) {
		t.Fatalf("same-path mounts = %+v, want %+v", mounts, want)
	}

	sb.config = Config{RootDir: dir}
	mounts, err = sb.mounts(cfg.Mounts, workDir)
	want = []dockerMountConfig{
		{Source: dir, Target: dir, ReadOnly: true},
		{Source: workDir, Target: workDir},
		rivetMount,
	}
	if err != nil || !slices.Equal(mounts, want) {
		t.Fatalf("changed root mounts = %+v, error = %v", mounts, err)
	}

	taskfileDir := filepath.Join(dir, "taskfiles")
	sb.config = Config{RootDir: dir, TaskfileDir: taskfileDir}
	mounts, err = sb.mounts([]dockerMountConfig{
		{Source: dir, Target: dir},
		{Source: taskfileDir, Target: taskfileDir},
		{Source: "shared", Target: "/shared", ReadOnly: true},
		{Source: "readonly-workdir", Target: workDir, ReadOnly: true},
		{Source: "writable-rivet", Target: rivetDir},
	}, workDir)
	want = []dockerMountConfig{
		{Source: dir, Target: dir},
		{Source: taskfileDir, Target: taskfileDir},
		{Source: filepath.Join(workDir, "shared"), Target: "/shared", ReadOnly: true},
		{Source: workDir, Target: workDir},
		rivetMount,
	}
	if err != nil || !slices.Equal(mounts, want) {
		t.Fatalf("custom mounts = %+v, error = %v, want %+v", mounts, err, want)
	}

	sb.config = Config{}
	mounts, err = sb.mounts(cfg.Mounts, workDir)
	want = []dockerMountConfig{{Source: workDir, Target: workDir}, rivetMount}
	if err != nil || !slices.Equal(mounts, want) {
		t.Fatalf("mounts without root = %+v, error = %v", mounts, err)
	}
	mounts, err = sb.mounts([]dockerMountConfig{
		{Source: "data", Target: "/data", ReadOnly: true},
		{Source: "other", Target: "/data"},
	}, workDir)
	want = []dockerMountConfig{
		{Source: filepath.Join(workDir, "other"), Target: "/data"},
		{Source: workDir, Target: workDir},
		rivetMount,
	}
	if err != nil || !slices.Equal(mounts, want) {
		t.Fatalf("custom mounts = %+v, error = %v", mounts, err)
	}

	for _, mount := range []dockerMountConfig{
		{Source: "", Target: "/data"},
		{Source: "data", Target: "relative"},
		{Source: "data", Target: filepath.Join(rivetDir, "docker.yml")},
	} {
		if _, err := sb.mounts([]dockerMountConfig{mount}, workDir); err == nil {
			t.Errorf("expected error for mount %+v", mount)
		}
	}
}

func TestDockerMountsConfigCompatibility(t *testing.T) {
	base := "image: example\nentrypoint: /rivet\nnetwork: bridge\n"
	for _, tc := range []struct {
		name    string
		content string
		count   int
	}{
		{name: "existing config", content: base, count: 0},
		{name: "explicitly empty", content: base + "mounts: []\n", count: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := readDockerConfig(writeDockerConfig(t, tc.content))
			if err != nil {
				t.Fatal(err)
			}
			if len(cfg.Mounts) != tc.count {
				t.Fatalf("mounts = %+v, want %d", cfg.Mounts, tc.count)
			}
		})
	}
}

func writeDockerConfig(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "docker.yml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func assertDockerOption(t *testing.T, args []string, name, value string) {
	t.Helper()
	for i := 0; i+1 < len(args); i++ {
		if args[i] == name && args[i+1] == value {
			return
		}
	}
	t.Fatalf("missing %s %q in arguments: %q", name, value, args)
}

func TestDockerConfigInvalid(t *testing.T) {
	for _, content := range []string{
		"",
		"image: example\nentrypoint: /rivet\nnetwork: bridge\nunknown: true\n",
		"image: example\nentrypoint: /rivet\nnetwork: bridge\n---\nimage: other\n",
		"image: ''\nentrypoint: /rivet\nnetwork: bridge\n",
		"image: example\nentrypoint: ''\nnetwork: bridge\n",
		"image: example\nentrypoint: /rivet\nnetwork: ''\n",
	} {
		t.Run(content, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "docker.yml")
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := readDockerConfig(path); err == nil {
				t.Fatalf("expected invalid config error for %q", content)
			}
		})
	}
}

func TestDockerNotFoundAndActive(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	t.Setenv(activeEnvKey, "0")
	if _, err := newDocker(Config{}); err == nil {
		t.Fatal("expected an error when docker is unavailable")
	}
	t.Setenv(activeEnvKey, "1")
	sb, err := newDocker(Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := sb.Enter(); err != nil {
		t.Fatal(err)
	}
}

func TestDockerAvailability(t *testing.T) {
	if state := os.Getenv("RIVET_TEST_DOCKER_REGISTRATION"); state != "" {
		available := slices.Contains(Available(), "docker")
		if available != (state != "absent") {
			t.Fatalf("docker availability = %v, want %s", available, state)
		}
		return
	}
	for _, state := range []string{"present", "absent", "active"} {
		t.Run(state, func(t *testing.T) {
			dir := t.TempDir()
			if state == "present" {
				if err := os.WriteFile(filepath.Join(dir, "docker"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			active := "0"
			if state == "active" {
				active = "1"
			}
			cmd := exec.Command(os.Args[0], "-test.run=^TestDockerAvailability$")
			cmd.Env = append(os.Environ(), "PATH="+dir, "RIVET_TEST_DOCKER_REGISTRATION="+state, activeEnvKey+"="+active)
			if output, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("registration subprocess failed: %v\n%s", err, output)
			}
		})
	}
}
