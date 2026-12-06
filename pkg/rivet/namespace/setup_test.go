// SPDX-FileCopyrightText: 2026 Timothy Rule
// SPDX-License-Identifier: MIT

package namespace_test

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/go-rivet/rivet/pkg/rivet"
)

func TestSetupVersion42ReadsRootTaskfileIntoDAG(t *testing.T) {
	t.Parallel()

	for _, namespace := range []string{"", "one:two"} {
		t.Run(namespace, func(t *testing.T) {
			dir := t.TempDir()
			taskfile := "version: 42\n"
			if namespace != "" {
				taskfile += "namespace: " + namespace + "\n"
			}
			taskfile += "tasks:\n  hello:\n    cmds:\n      - echo hello\n"
			entrypoint := filepath.Join(dir, "Taskfile.yml")
			require.NoError(t, os.WriteFile(entrypoint, []byte(taskfile), 0o644))

			executor := rivet.NewExecutor(rivet.WithDir(dir), rivet.WithEntrypoint(entrypoint))
			require.NoError(t, executor.Setup(context.Background()))
			require.NotNil(t, executor.TaskfileDAG)

			taskfileAtNamespace, ok := executor.TaskfileDAG.Taskfile(namespace)
			require.True(t, ok)
			require.Equal(t, namespace, taskfileAtNamespace.Namespace)

			if namespace == "" {
				require.Same(t, taskfileAtNamespace, executor.Taskfile)
			} else {
				_, ok = executor.TaskfileDAG.Taskfile("")
				require.False(t, ok)
				task, ok := executor.Taskfile.Tasks.Get("one:two:hello")
				require.True(t, ok)
				require.Equal(t, namespace, task.Namespace)
			}
		})
	}
}

func TestSetupDiscoversNestedTaskfileUsingDefaultPriority(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	rootTaskfile := "version: 42\ntasks:\n  root:\n    cmds:\n      - echo root\n"
	entrypoint := filepath.Join(dir, "Taskfile.yml")
	require.NoError(t, os.WriteFile(entrypoint, []byte(rootTaskfile), 0o644))

	nestedDir := filepath.Join(dir, "nested")
	require.NoError(t, os.MkdirAll(nestedDir, 0o755))
	preferred := "version: 42\nnamespace: preferred\ntasks:\n  hello:\n    cmds:\n      - echo preferred\n"
	other := "version: 42\nnamespace: other\ntasks:\n  hello:\n    cmds:\n      - echo other\n"
	require.NoError(t, os.WriteFile(filepath.Join(nestedDir, "Taskfile.yml"), []byte(preferred), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(nestedDir, "Taskfile.yaml"), []byte(other), 0o644))

	executor := rivet.NewExecutor(rivet.WithDir(dir), rivet.WithEntrypoint(entrypoint))
	require.NoError(t, executor.Setup(context.Background()))

	_, ok := executor.TaskfileDAG.Taskfile("preferred")
	require.True(t, ok)
	_, ok = executor.TaskfileDAG.Taskfile("other")
	require.False(t, ok)
}

func TestSetupDiscoversTaskfilesThroughSymlinks(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	entrypoint := filepath.Join(dir, "Taskfile.yml")
	require.NoError(t, os.WriteFile(entrypoint, []byte("version: 42\ntasks: {}\n"), 0o644))

	targetDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(targetDir, "Taskfile.yml"), []byte("version: 42\nnamespace: linked_dir\ntasks: {}\n"), 0o644))
	targetFile := filepath.Join(t.TempDir(), "target.yml")
	require.NoError(t, os.WriteFile(targetFile, []byte("version: 42\nnamespace: linked_file\ntasks: {}\n"), 0o644))

	link := func(target, name string) {
		t.Helper()
		if err := os.Symlink(target, name); err != nil {
			if runtime.GOOS == "windows" && os.IsPermission(err) {
				t.Skipf("symlink creation unavailable: %v", err)
			}
			t.Fatal(err)
		}
	}
	link(targetDir, filepath.Join(dir, "linked"))
	require.NoError(t, os.Mkdir(filepath.Join(dir, "file"), 0o755))
	link(targetFile, filepath.Join(dir, "file", "Taskfile.yml"))

	executor := rivet.NewExecutor(rivet.WithDir(dir), rivet.WithEntrypoint(entrypoint))
	require.NoError(t, executor.Setup(context.Background()))
	for _, name := range []string{"linked_dir", "linked_file"} {
		_, ok := executor.TaskfileDAG.Taskfile(name)
		require.True(t, ok, "namespace %q not discovered", name)
	}
}
