package sandbox

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

type configTestSandbox struct {
	defaultPath string
	writes      int
}

func (s *configTestSandbox) DefaultConfigPath() (string, error) {
	return s.defaultPath, nil
}

func (s *configTestSandbox) WriteDefaultConfig(path string) error {
	s.writes++
	return os.WriteFile(path, []byte("generated"), 0o600)
}

func (s *configTestSandbox) Enter() error {
	return nil
}

func TestNewAndAvailable(t *testing.T) {
	const successName = "sandbox-test-success"
	const failureName = "sandbox-test-failure"
	mu.Lock()
	oldSuccess, hadSuccess := registry[successName]
	oldFailure, hadFailure := registry[failureName]
	mu.Unlock()
	t.Cleanup(func() {
		mu.Lock()
		defer mu.Unlock()
		if hadSuccess {
			registry[successName] = oldSuccess
		} else {
			delete(registry, successName)
		}
		if hadFailure {
			registry[failureName] = oldFailure
		} else {
			delete(registry, failureName)
		}
	})

	sb := &configTestSandbox{}
	cfg := Config{Path: "custom-config"}
	Register(successName, func(got Config) (Sandbox, error) {
		if got != cfg {
			t.Errorf("constructor config = %+v, want %+v", got, cfg)
		}
		return sb, nil
	})
	constructorErr := errors.New("constructor failed")
	Register(failureName, func(Config) (Sandbox, error) {
		return nil, constructorErr
	})

	available := Available()
	if !slices.IsSorted(available) || !slices.Contains(available, successName) || !slices.Contains(available, failureName) {
		t.Fatalf("available backends = %v", available)
	}
	got, err := New(successName, cfg)
	if err != nil || got != sb {
		t.Fatalf("New(%q) = %v, %v; want registered sandbox", successName, got, err)
	}
	if _, err := New(failureName, Config{}); !errors.Is(err, constructorErr) {
		t.Fatalf("constructor error = %v, want %v", err, constructorErr)
	}
	if _, err := New("", Config{}); err == nil {
		t.Fatal("expected an error for an unavailable backend")
	}
}

func TestResolveConfig(t *testing.T) {
	for _, tc := range []struct {
		name     string
		explicit bool
		existing bool
	}{
		{name: "create default"},
		{name: "use existing default", existing: true},
		{name: "create explicit", explicit: true},
		{name: "use existing explicit", explicit: true, existing: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			sb := &configTestSandbox{defaultPath: filepath.Join(dir, "default")}
			path := sb.defaultPath
			cfg := Config{}
			if tc.explicit {
				path = filepath.Join(dir, "explicit")
				cfg.Path = path
			}
			if tc.existing {
				if err := os.WriteFile(path, []byte("existing"), 0o600); err != nil {
					t.Fatal(err)
				}
			}

			resolved, err := resolveConfig(sb, cfg)
			if err != nil {
				t.Fatal(err)
			}
			if resolved.Path != path {
				t.Fatalf("resolved path = %q, want %q", resolved.Path, path)
			}
			content, err := os.ReadFile(resolved.Path)
			if err != nil {
				t.Fatal(err)
			}
			want, writes := "generated", 1
			if tc.existing {
				want, writes = "existing", 0
			}
			if string(content) != want || sb.writes != writes {
				t.Fatalf("config = %q, writes = %d; want %q, %d", content, sb.writes, want, writes)
			}
		})
	}
}

func TestResolveConfigWriteError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing", "config")
	sb := &configTestSandbox{defaultPath: path}
	if _, err := resolveConfig(sb, Config{}); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected config creation error, got %v", err)
	}
}
