//go:build linux || darwin

package sandbox

import (
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"go.yaml.in/yaml/v3"
	"golang.org/x/term"
)

const (
	defaultDockerImage = "ghcr.io/go-rivet/rivet:latest-alpine"
)

const defaultDockerConfig = `# The image must contain a compatible Rivet binary and any required tools.
# RIVET_SANDBOX_DOCKER_IMAGE from the Rivet process environment overrides this image.
# Values loaded from rivet.env are ignored for image selection.
image: ` + defaultDockerImage + `
entrypoint: /usr/local/bin/rivet
# Set network to none to disable networking.
network: bridge
# Set to false to avoid passing host environment variables, including secrets.
pass_environment: true
# Bind mounts use a host source and an absolute container target. Relative
# sources are resolved from the working directory. Root and taskfile mounts
# are added when available; user mounts follow them. The working directory is
# writable, except for its read-only .rivet directory. The last mount for a
# target wins, except that .rivet is always read-only.
mounts:
  # - source: /path/on/host
  #   target: /path/in/container
  #   read_only: true
# Additional docker run arguments; for example, use --user to override the host UID/GID.
run_args: []
`

func init() {
	_, err := exec.LookPath("docker")
	if err == nil || Active() {
		Register("docker", newDocker)
	}
}

type Docker struct {
	binPath string
	config  Config
}

type dockerConfig struct {
	Image           string              `yaml:"image"`
	Entrypoint      string              `yaml:"entrypoint"`
	Network         string              `yaml:"network"`
	PassEnvironment bool                `yaml:"pass_environment"`
	Mounts          []dockerMountConfig `yaml:"mounts"`
	RunArgs         []string            `yaml:"run_args"`
}

type dockerMountConfig struct {
	Source   string `yaml:"source"`
	Target   string `yaml:"target"`
	ReadOnly bool   `yaml:"read_only"`
}

func newDocker(cfg Config) (Sandbox, error) {
	if Active() {
		return &Docker{config: cfg}, nil
	}
	path, err := exec.LookPath("docker")
	if err != nil {
		return nil, fmt.Errorf("find docker: %w", err)
	}
	return &Docker{binPath: path, config: cfg}, nil
}

func (d *Docker) DefaultConfigPath() (string, error) {
	workDir, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("get working directory: %w", err)
	}
	return filepath.Join(workDir, ".rivet", "docker.yml"), nil
}

func (d *Docker) WriteDefaultConfig(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create sandbox config dir: %w", err)
	}
	if err := os.WriteFile(path, []byte(defaultDockerConfig), 0o644); err != nil {
		return fmt.Errorf("write default docker config: %w", err)
	}
	return nil
}

func readDockerConfig(path string) (dockerConfig, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return dockerConfig{}, fmt.Errorf("read docker config: %w", err)
	}

	var cfg dockerConfig
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	if err := decoder.Decode(&cfg); err != nil {
		return dockerConfig{}, fmt.Errorf("parse docker config: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		if err != nil {
			return dockerConfig{}, fmt.Errorf("parse docker config: %w", err)
		}
		return dockerConfig{}, errors.New("docker config must contain only one document")
	}
	if err := validateDockerImage(cfg.Image); err != nil {
		return dockerConfig{}, err
	}
	if strings.TrimSpace(cfg.Entrypoint) == "" {
		return dockerConfig{}, errors.New("docker config must specify a Rivet entrypoint")
	}
	if strings.TrimSpace(cfg.Network) == "" {
		return dockerConfig{}, errors.New("docker config must specify a network mode")
	}
	return cfg, nil
}

func validateDockerImage(image string) error {
	if strings.TrimSpace(image) == "" || strings.HasPrefix(image, "-") {
		return errors.New("docker image must be non-empty and cannot start with '-'")
	}
	return nil
}

func dockerMount(source, target string, readOnly bool) (string, error) {
	fields := []string{"type=bind", "src=" + source, "dst=" + target}
	if readOnly {
		fields = append(fields, "readonly")
	}
	var buf bytes.Buffer
	writer := csv.NewWriter(&buf)
	if err := writer.Write(fields); err != nil {
		return "", fmt.Errorf("encode docker mount: %w", err)
	}
	writer.Flush()
	if err := writer.Error(); err != nil {
		return "", fmt.Errorf("encode docker mount: %w", err)
	}
	return strings.TrimSuffix(buf.String(), "\n"), nil
}

func (d *Docker) mounts(configured []dockerMountConfig, workDir string) ([]dockerMountConfig, error) {
	var mounts []dockerMountConfig
	targets := make(map[string]int)
	rivetDir := filepath.Join(workDir, ".rivet")
	appendMount := func(mount dockerMountConfig) {
		if i, ok := targets[mount.Target]; ok {
			mounts = append(mounts[:i], mounts[i+1:]...)
			delete(targets, mount.Target)
			for target, index := range targets {
				if index > i {
					targets[target] = index - 1
				}
			}
		}
		targets[mount.Target] = len(mounts)
		mounts = append(mounts, mount)
	}

	for _, dir := range []struct {
		name string
		path string
	}{
		{name: "root", path: d.config.RootDir},
		{name: "taskfile", path: d.config.TaskfileDir},
	} {
		if dir.path != "" {
			absolute, err := filepath.Abs(dir.path)
			if err != nil {
				return nil, fmt.Errorf("resolve %s directory: %w", dir.name, err)
			}
			appendMount(dockerMountConfig{Source: absolute, Target: absolute, ReadOnly: true})
		}
	}

	for _, mount := range configured {
		if mount.Source == "" || !path.IsAbs(mount.Target) {
			return nil, fmt.Errorf("docker mount requires a source and an absolute target: %+v", mount)
		}
		if !filepath.IsAbs(mount.Source) {
			mount.Source = filepath.Join(workDir, mount.Source)
		}
		absoluteSource, err := filepath.Abs(mount.Source)
		if err != nil {
			return nil, fmt.Errorf("resolve docker mount source: %w", err)
		}
		mount.Source = absoluteSource
		mount.Target = path.Clean(mount.Target)
		if strings.HasPrefix(mount.Target, rivetDir+"/") {
			return nil, fmt.Errorf("docker mount target %q is inside protected sandbox config directory", mount.Target)
		}
		appendMount(mount)
	}

	appendMount(dockerMountConfig{Source: workDir, Target: workDir})
	appendMount(dockerMountConfig{Source: rivetDir, Target: rivetDir, ReadOnly: true})
	return mounts, nil
}

func (d *Docker) Enter() error {
	if Active() {
		return nil
	}
	resolved, err := resolveConfig(d, d.config)
	if err != nil {
		return err
	}
	cfg, err := readDockerConfig(resolved.Path)
	if err != nil {
		return err
	}
	if image := d.config.DockerImage; image != "" {
		if err := validateDockerImage(image); err != nil {
			return fmt.Errorf("invalid %s: %w", DockerImageEnv, err)
		}
		cfg.Image = image
	}
	workDir, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("get working directory: %w", err)
	}
	if _, err := ensureRivetDir(workDir); err != nil {
		return err
	}

	args := []string{d.binPath, "run", "--rm", "-i"}
	if term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stdout.Fd())) {
		args = append(args, "-t")
	}
	args = append(args, "--user", strconv.Itoa(os.Getuid())+":"+strconv.Itoa(os.Getgid()),
		"--network", cfg.Network, "--workdir", workDir)

	mounts, err := d.mounts(cfg.Mounts, workDir)
	if err != nil {
		return err
	}
	for _, config := range mounts {
		mount, err := dockerMount(config.Source, config.Target, config.ReadOnly)
		if err != nil {
			return err
		}
		args = append(args, "--mount", mount)
	}

	if cfg.PassEnvironment {
		for _, entry := range os.Environ() {
			key, _, ok := strings.Cut(entry, "=")
			if ok && key != activeEnvKey && key != DockerImageEnv {
				args = append(args, "--env", key)
			}
		}
	}
	args = append(args, cfg.RunArgs...)
	args = append(args, "--env", activeEnvKey+"=1", "--entrypoint", cfg.Entrypoint, cfg.Image)
	args = append(args, os.Args[1:]...)

	if err := syscall.Exec(d.binPath, args, os.Environ()); err != nil {
		return fmt.Errorf("exec docker: %w", err)
	}
	return nil
}
