//go:build linux

package sandbox

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

func init() {
	_, err := exec.LookPath("bwrap")
	if err == nil || os.Getenv(activeEnvKey) == "1" {
		Register("bwrap", newBwrap)
	}
}

type Bwrap struct {
	binPath string
	config  Config
}

var defaultBwrapPreamble = []string{
	"--unshare-user",
	"--unshare-pid",
	"--unshare-uts",
	"--unshare-ipc",
	"--die-with-parent",
	"--proc", "/proc",
	"--dev", "/dev",
	"--tmpfs", "/tmp",
}

func newBwrap(cfg Config) (Sandbox, error) {
	if os.Getenv(activeEnvKey) == "1" {
		return &Bwrap{config: cfg}, nil
	}
	path, err := exec.LookPath("bwrap")
	if err != nil {
		return nil, fmt.Errorf("find bwrap: %w", err)
	}
	return &Bwrap{binPath: path, config: cfg}, nil
}

func defaultBwrapArgs(workDir string) []string {
	seen := make(map[string]bool)

	args := slices.Clone(defaultBwrapPreamble)

	// Default system read-only paths
	for _, p := range []string{"/usr", "/lib", "/lib64", "/bin", "/sbin", "/etc"} {
		clean := filepath.Clean(p)
		if !seen[clean] {
			if _, err := os.Stat(clean); err == nil {
				args = append(args, "--ro-bind", clean, clean)
				seen[clean] = true
			}
		}
	}

	// Host PATH directories (read-only)
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir == "" || !filepath.IsAbs(dir) {
			continue
		}
		clean := filepath.Clean(dir)
		if !seen[clean] {
			if info, err := os.Stat(clean); err == nil && info.IsDir() {
				args = append(args, "--ro-bind", clean, clean)
				seen[clean] = true
			}
		}
	}

	// Writable working directory
	if workDir != "" {
		cleanWork := filepath.Clean(workDir)
		args = append(args, "--bind", cleanWork, cleanWork)
		args = append(args, "--chdir", cleanWork)
	}

	return args
}

func (b *Bwrap) DefaultConfigPath() (string, error) {
	workDir, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("get working directory: %w", err)
	}
	return filepath.Join(workDir, ".rivet", "bwrap.args"), nil
}

func (b *Bwrap) WriteDefaultConfig(path string) error {
	workDir, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("get working directory: %w", err)
	}

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create sandbox config dir: %w", err)
	}

	var buf bytes.Buffer
	buf.WriteString("# Auto-generated go-rivet bwrap arguments (one token per line)\n")
	for _, arg := range defaultBwrapArgs(workDir) {
		buf.WriteString(arg)
		buf.WriteByte('\n')
	}

	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		return fmt.Errorf("write default sandbox config: %w", err)
	}
	return nil
}

func (b *Bwrap) Enter() (retErr error) {
	if os.Getenv(activeEnvKey) == "1" {
		return nil
	}

	resolvedCfg, err := resolveConfig(b, b.config)
	if err != nil {
		return err
	}

	selfExe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("resolve executable: %w", err)
	}
	resolvedExe, err := filepath.EvalSymlinks(selfExe)
	if err != nil {
		return fmt.Errorf("resolve executable symlinks: %w", err)
	}

	dirs := []string{}
	for _, dir := range []string{b.config.RootDir, b.config.TaskfileDir} {
		if dir == "" {
			continue
		}
		dir, err := filepath.Abs(dir)
		if err != nil {
			return fmt.Errorf("resolve sandbox root: %w", err)
		}
		if !slices.Contains(dirs, dir) {
			dirs = append(dirs, dir)
		}
	}
	slices.SortFunc(dirs, func(a, b string) int { return len(a) - len(b) })

	f, err := os.Open(resolvedCfg.Path)
	if err != nil {
		return fmt.Errorf("open sandbox config: %w", err)
	}
	defer func() {
		if err := f.Close(); err != nil {
			retErr = errors.Join(retErr, fmt.Errorf("close sandbox config: %w", err))
		}
	}()

	fd, err := unix.MemfdCreate("rivet-bwrap-args", unix.MFD_CLOEXEC)
	if err != nil {
		return fmt.Errorf("create bwrap args file: %w", err)
	}
	argsFile := os.NewFile(uintptr(fd), "rivet-bwrap-args")
	defer func() {
		if err := argsFile.Close(); err != nil {
			retErr = errors.Join(retErr, fmt.Errorf("close bwrap args: %w", err))
		}
	}()

	reader := bufio.NewReader(f)
	preambleIndex := 0
	for {
		line, readErr := reader.ReadString('\n')
		if readErr != nil && readErr != io.EOF {
			return fmt.Errorf("read sandbox config: %w", readErr)
		}
		line = strings.TrimSpace(line)
		if strings.ContainsRune(line, 0) {
			return fmt.Errorf("sandbox config contains a NUL byte")
		}
		if line != "" && !strings.HasPrefix(line, "#") {
			if _, err := io.WriteString(argsFile, line+"\x00"); err != nil {
				return fmt.Errorf("write bwrap args: %w", err)
			}
			if preambleIndex >= 0 {
				if line != defaultBwrapPreamble[preambleIndex] {
					preambleIndex = -1
				} else {
					preambleIndex++
				}
			}
			if preambleIndex == len(defaultBwrapPreamble) {
				// The default /tmp mount hides earlier root binds; later config mounts win.
				for _, dir := range dirs {
					rel, err := filepath.Rel("/tmp", dir)
					if err != nil {
						return fmt.Errorf("resolve sandbox root relative to tmpfs: %w", err)
					}
					if rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
						if _, err := io.WriteString(argsFile, "--ro-bind\x00"+dir+"\x00"+dir+"\x00"); err != nil {
							return fmt.Errorf("write bwrap root args: %w", err)
						}
					}
				}
				preambleIndex = -1
			}
		}
		if readErr == io.EOF {
			break
		}
	}
	if _, err := argsFile.Seek(0, io.SeekStart); err != nil {
		return fmt.Errorf("rewind bwrap args: %w", err)
	}

	if _, err := unix.FcntlInt(argsFile.Fd(), unix.F_SETFD, 0); err != nil {
		return fmt.Errorf("clear cloexec on args fd: %w", err)
	}

	workDir, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("get working directory: %w", err)
	}
	rivetDir, err := ensureRivetDir(workDir)
	if err != nil {
		return err
	}

	args := []string{b.binPath}
	for _, dir := range dirs {
		args = append(args, "--ro-bind", dir, dir)
	}
	args = append(args, "--args", fmt.Sprintf("%d", argsFile.Fd()),
		"--ro-bind", resolvedExe, resolvedExe, "--ro-bind", rivetDir, rivetDir, "--", resolvedExe)
	args = append(args, os.Args[1:]...)

	env := append(filterEnv(os.Environ(), activeEnvKey), activeEnvKey+"=1")

	err = syscall.Exec(b.binPath, args, env)
	if err != nil {
		return fmt.Errorf("exec bwrap: %w", err)
	}
	return nil
}

func filterEnv(env []string, key string) []string {
	prefix := key + "="
	out := make([]string, 0, len(env))
	for _, kv := range env {
		if !strings.HasPrefix(kv, prefix) {
			out = append(out, kv)
		}
	}
	return out
}
