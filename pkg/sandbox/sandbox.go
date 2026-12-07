package sandbox

import (
	"errors"
	"fmt"
	"os"
	"sort"
	"sync"
)

const activeEnvKey = "GO_RIVET_SANDBOX_ACTIVE"

type Config struct {
	Path        string
	RootDir     string
	TaskfileDir string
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
