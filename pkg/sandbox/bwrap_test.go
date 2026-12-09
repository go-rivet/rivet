//go:build linux

package sandbox

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestBwrapExecHelper(t *testing.T) {
	if os.Getenv("RIVET_TEST_BWRAP_HELPER") != "1" {
		return
	}
	sb, err := newBwrap(Config{
		Path:    os.Getenv("RIVET_TEST_BWRAP_CONFIG"),
		RootDir: os.Getenv("RIVET_TEST_BWRAP_ROOT"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := sb.Enter(); err != nil {
		t.Fatal(err)
	}
	t.Fatal("Enter returned without replacing the process")
}

func TestBwrapExecArguments(t *testing.T) {
	dir := t.TempDir()
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$RIVET_TEST_BWRAP_OUTPUT/argv\"\n" +
		"/bin/cat \"/proc/self/fd/$2\" > \"$RIVET_TEST_BWRAP_OUTPUT/config\"\n" +
		"printf '%s' \"$GO_RIVET_SANDBOX_ACTIVE\" > \"$RIVET_TEST_BWRAP_OUTPUT/active\"\n"
	if err := os.WriteFile(filepath.Join(dir, "bwrap"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	last := strings.Repeat("x", 70000)
	config := "# comment\n\n  --unshare-user  \n" + strings.Repeat("--test\n", 40000) + last
	configPath := filepath.Join(dir, "config")
	if err := os.WriteFile(configPath, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestBwrapExecHelper$", "--", "argument with spaces")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"),
		"RIVET_TEST_BWRAP_HELPER=1",
		"RIVET_TEST_BWRAP_CONFIG="+configPath,
		"RIVET_TEST_BWRAP_OUTPUT="+dir,
		activeEnvKey+"=0",
	)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("helper failed: %v\n%s", err, output)
	}
	got, err := os.ReadFile(filepath.Join(dir, "config"))
	if err != nil {
		t.Fatal(err)
	}
	want := "--unshare-user\x00" + strings.Repeat("--test\x00", 40000) + last + "\x00"
	if !bytes.Equal(got, []byte(want)) {
		t.Fatal("bwrap received incorrect config arguments")
	}
	argv, err := os.ReadFile(filepath.Join(dir, "argv"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(string(argv), "\n"), "\n")
	if len(lines) < 11 || lines[0] != "--args" || lines[2] != "--ro-bind" ||
		lines[3] != lines[4] || lines[5] != "--ro-bind" ||
		lines[6] != filepath.Join(dir, ".rivet") || lines[7] != lines[6] ||
		lines[8] != "--" || lines[9] != lines[3] ||
		lines[len(lines)-1] != "argument with spaces" {
		t.Fatalf("unexpected bwrap arguments: %q", argv)
	}
	active, err := os.ReadFile(filepath.Join(dir, "active"))
	if err != nil || string(active) != "1" {
		t.Fatalf("active marker = %q, error = %v", active, err)
	}
}

func TestBwrapRootArguments(t *testing.T) {
	dir := t.TempDir()
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$RIVET_TEST_BWRAP_OUTPUT/argv\"\n" +
		"while [ \"$1\" != --args ]; do shift; done\n" +
		"/bin/cat \"/proc/self/fd/$2\" > \"$RIVET_TEST_BWRAP_OUTPUT/config\"\n"
	if err := os.WriteFile(filepath.Join(dir, "bwrap"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name       string
		root       string
		config     []string
		wantConfig []string
	}{
		{
			name: "default tmpfs and later override",
			root: "/tmp/example",
			config: append(slices.Clone(defaultBwrapPreamble),
				"--tmpfs", "/tmp/example"),
			wantConfig: append(slices.Clone(defaultBwrapPreamble),
				"--ro-bind", "/tmp/example", "/tmp/example", "--tmpfs", "/tmp/example"),
		},
		{
			name:       "root is default tmpfs",
			root:       "/tmp",
			config:     slices.Clone(defaultBwrapPreamble),
			wantConfig: append(slices.Clone(defaultBwrapPreamble), "--ro-bind", "/tmp", "/tmp"),
		},
		{
			name:       "custom tmpfs takes precedence",
			root:       "/tmp/example",
			config:     []string{"--tmpfs", "/tmp"},
			wantConfig: []string{"--tmpfs", "/tmp"},
		},
		{
			name:       "option value is not a tmpfs option",
			root:       "/tmp/example",
			config:     []string{"--setenv", "--tmpfs", "/tmp"},
			wantConfig: []string{"--setenv", "--tmpfs", "/tmp"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			configPath := filepath.Join(dir, "args")
			config := strings.Join(tc.config, "\n") + "\n"
			if err := os.WriteFile(configPath, []byte(config), 0o600); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(os.Args[0], "-test.run=^TestBwrapExecHelper$")
			cmd.Dir = dir
			cmd.Env = append(os.Environ(),
				"PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"),
				"RIVET_TEST_BWRAP_HELPER=1",
				"RIVET_TEST_BWRAP_CONFIG="+configPath,
				"RIVET_TEST_BWRAP_ROOT="+tc.root,
				"RIVET_TEST_BWRAP_OUTPUT="+dir,
				activeEnvKey+"=0",
			)
			if output, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("helper failed: %v\n%s", err, output)
			}
			got, err := os.ReadFile(filepath.Join(dir, "config"))
			if err != nil {
				t.Fatal(err)
			}
			if want := strings.Join(tc.wantConfig, "\x00") + "\x00"; string(got) != want {
				t.Fatalf("config args = %q, want %q", got, want)
			}
			argv, err := os.ReadFile(filepath.Join(dir, "argv"))
			if err != nil {
				t.Fatal(err)
			}
			if want := "--ro-bind\n" + tc.root + "\n" + tc.root + "\n--args\n"; !strings.HasPrefix(string(argv), want) {
				t.Fatalf("unexpected root args: %q", argv)
			}
			unchanged, err := os.ReadFile(configPath)
			if err != nil || string(unchanged) != config {
				t.Fatalf("config changed: %q, error: %v", unchanged, err)
			}
		})
	}
}

func TestBwrapRejectsNUL(t *testing.T) {
	path := filepath.Join(t.TempDir(), "args")
	if err := os.WriteFile(path, []byte("--test\x00bad\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(activeEnvKey, "0")
	err := (&Bwrap{binPath: "/nonexistent", config: Config{Path: path}}).Enter()
	if err == nil || !strings.Contains(err.Error(), "NUL") {
		t.Fatalf("expected NUL error, got %v", err)
	}
}

func TestBwrapNotFound(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	if _, err := newBwrap(Config{}); err == nil {
		t.Fatal("expected an error when bwrap is unavailable")
	}
}

func TestBwrapAvailability(t *testing.T) {
	if state := os.Getenv("RIVET_TEST_BWRAP_REGISTRATION"); state != "" {
		available := slices.Contains(Available(), "bwrap")
		if available != (state != "absent") {
			t.Fatalf("bwrap availability = %v, want %s", available, state)
		}
		sb, err := New("bwrap", Config{})
		if (err == nil) != available {
			t.Fatalf("New(bwrap) error = %v, availability = %v", err, available)
		}
		if state == "active" {
			if err := sb.Enter(); err != nil {
				t.Fatalf("re-enter active sandbox: %v", err)
			}
		}
		return
	}

	for _, state := range []string{"present", "absent", "active"} {
		t.Run(state, func(t *testing.T) {
			dir := t.TempDir()
			if state == "present" {
				if err := os.WriteFile(filepath.Join(dir, "bwrap"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			cmd := exec.Command(os.Args[0], "-test.run=^TestBwrapAvailability$")
			active := "0"
			if state == "active" {
				active = "1"
			}
			cmd.Env = append(os.Environ(), "PATH="+dir, "RIVET_TEST_BWRAP_REGISTRATION="+state, activeEnvKey+"="+active)
			if output, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("registration subprocess failed: %v\n%s", err, output)
			}
		})
	}
}

func TestBwrapIntegration(t *testing.T) {
	if os.Getenv("RIVET_TEST_BWRAP_INTEGRATION") == "1" {
		sb, err := newBwrap(Config{})
		if err != nil {
			t.Fatal(err)
		}
		if err := sb.Enter(); err != nil {
			t.Fatal(err)
		}
		if os.Getenv(activeEnvKey) != "1" {
			t.Fatal("sandbox marker not set")
		}
		if os.Getenv("RIVET_TEST_EXPECT_PROC") == "1" {
			ns, err := os.Readlink("/proc/self/ns/user")
			if err != nil {
				t.Fatal(err)
			}
			if ns == os.Getenv("RIVET_TEST_HOST_USER_NS") {
				t.Fatal("sandbox did not create a user namespace")
			}
		} else if _, err := os.Stat("/proc/self/status"); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected /proc to be unavailable, got %v", err)
		}
		var stat unix.Statfs_t
		if err := unix.Statfs("/usr", &stat); err != nil {
			t.Fatal(err)
		}
		if stat.Flags&unix.ST_RDONLY == 0 {
			t.Fatal("/usr is not mounted read-only")
		}
		if err := os.WriteFile("sandbox-write", []byte("ok"), 0o600); err != nil {
			t.Fatal(err)
		}
		return
	}

	bwrap, err := exec.LookPath("bwrap")
	if err != nil {
		t.Skip("bwrap is not installed")
	}
	probe := exec.Command(bwrap, "--unshare-user", "--ro-bind", "/", "/", "--", "/usr/bin/true")
	if output, err := probe.CombinedOutput(); err != nil {
		t.Skipf("bwrap namespaces unavailable: %v: %s", err, output)
	}
	hostNS, err := os.Readlink("/proc/self/ns/user")
	if err != nil {
		t.Fatal(err)
	}
	runSandbox := func(t *testing.T, dir, expectProc string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestBwrapIntegration$")
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "RIVET_TEST_BWRAP_INTEGRATION=1", "RIVET_TEST_HOST_USER_NS="+hostNS,
			"RIVET_TEST_EXPECT_PROC="+expectProc, activeEnvKey+"=0")
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("sandbox process failed: %v\n%s", err, output)
		}
	}
	for _, tc := range []struct {
		name   string
		modify bool
	}{
		{name: "generated default config"},
		{name: "modified existing config", modify: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			runSandbox(t, dir, "1")
			data, err := os.ReadFile(filepath.Join(dir, "sandbox-write"))
			if err != nil || string(data) != "ok" {
				t.Fatalf("sandbox output = %q, error = %v", data, err)
			}
			configPath := filepath.Join(dir, ".rivet", "bwrap.args")
			config, err := os.ReadFile(configPath)
			if err != nil {
				t.Fatalf("read generated config: %v", err)
			}
			procArg := []byte("--proc\n/proc\n")
			if bytes.Count(config, procArg) != 1 {
				t.Fatal("generated config does not contain exactly one /proc mount")
			}
			if !tc.modify {
				return
			}
			modified := bytes.Replace(config, procArg, nil, 1)
			if err := os.WriteFile(configPath, modified, 0o644); err != nil {
				t.Fatal(err)
			}
			runSandbox(t, dir, "0")
			config, err = os.ReadFile(configPath)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(config, modified) {
				t.Fatal("existing config was overwritten")
			}
		})
	}
}
