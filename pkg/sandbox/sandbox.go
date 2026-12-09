package sandbox

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
)

const activeEnvKey = "GO_RIVET_SANDBOX_ACTIVE"

// ActiveEnv is the internal sandbox restart marker, accepted only from the process environment.
const ActiveEnv = activeEnvKey

// DockerImageEnv names the process environment variable that overrides the Docker sandbox image.
const DockerImageEnv = "RIVET_SANDBOX_DOCKER_IMAGE"

type Config struct {
	Path        string
	RootDir     string
	TaskfileDir string
	DockerImage string // Captured process environment override; env files must not set it.
}

type Constructor func(cfg Config) (Sandbox, error)

type Sandbox interface {
	DefaultConfigPath() (string, error)
	WriteDefaultConfig(path string) error
	Enter() error
}

var (
	mu       sync.RWMutex
	registry = make(map[string]Constructor)
)

func Register(name string, fn Constructor) {
	mu.Lock()
	defer mu.Unlock()
	if fn != nil && name != "" {
		registry[name] = fn
	}
}

func New(name string, cfg Config) (Sandbox, error) {
	mu.RLock()
	fn, ok := registry[name]
	mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("sandbox: backend %q not available (%v)", name, Available())
	}
	return fn(cfg)
}

func Available() []string {
	mu.RLock()
	defer mu.RUnlock()
	names := make([]string, 0, len(registry))
	for k := range registry {
		names = append(names, k)
	}
	sort.Strings(names)
	return names
}

func Active() bool {
	return os.Getenv(activeEnvKey) == "1"
}

func ensureRivetDir(workDir string) (string, error) {
	dir := filepath.Join(workDir, ".rivet")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("create sandbox config dir: %w", err)
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return "", fmt.Errorf("stat sandbox config dir: %w", err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("sandbox config dir %q must be a directory, not a symlink", dir)
	}
	return dir, nil
}

func resolveConfig(sb Sandbox, cfg Config) (Config, error) {
	if cfg.Path == "" {
		defaultPath, err := sb.DefaultConfigPath()
		if err != nil {
			return Config{}, err
		}
		cfg.Path = defaultPath
	}

	// Noop backends can return an empty DefaultConfigPath() when no file is needed
	if cfg.Path == "" {
		return cfg, nil
	}

	if _, err := os.Stat(cfg.Path); errors.Is(err, os.ErrNotExist) {
		if err := sb.WriteDefaultConfig(cfg.Path); err != nil {
			return Config{}, err
		}
	} else if err != nil {
		return Config{}, fmt.Errorf("stat sandbox config %q: %w", cfg.Path, err)
	}

	return cfg, nil
}
