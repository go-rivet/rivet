// SPDX-FileCopyrightText: 2026 Timothy Rule
// SPDX-License-Identifier: MIT

package rivet

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestRootSearchReusesDocuments(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name      string
		content   string
		namespace string
	}{
		{
			name: "root with namespaced document",
			content: "version: 42\nnamespace: tools\ntasks:\n  helper:\n    cmds: [echo helper]\n" +
				"---\nversion: 42\ntasks:\n  hello:\n    cmds: [echo hello]\n",
		},
		{
			name:      "namespaced fallback",
			content:   "version: 42\nnamespace: tools\ntasks:\n  helper:\n    cmds: [echo helper]\n",
			namespace: "tools",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "Taskfile.yml")
			require.NoError(t, os.WriteFile(path, []byte(tc.content), 0o644))

			e := NewExecutor(WithDir(dir))
			e.ctx = context.Background()
			node, documents, err := e.getRootNode(false)
			require.NoError(t, err)
			require.Equal(t, path, node.Location())
			require.NotEmpty(t, documents)

			require.NoError(t, os.Remove(path))
			require.NoError(t, e.readRootTaskfile(node, documents))
			require.Equal(t, tc.namespace, e.Taskfile.Namespace)
			tools, ok := e.TaskfileDAG.Taskfile("tools")
			require.True(t, ok)
			require.Same(t, documents[0], tools)
			if tc.namespace == "" {
				require.Same(t, documents[1], e.Taskfile)
			}
		})
	}
}

func TestRootSearchReadFailureIsReported(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	path := filepath.Join(dir, "Taskfile.yml")
	require.NoError(t, os.WriteFile(path, []byte("version: 42\ntasks: [\n"), 0o644))

	e := NewExecutor(WithDir(dir))
	err := e.Setup(context.Background())
	require.Error(t, err)
	require.Contains(t, err.Error(), "Taskfile")
}

func TestRootSearchReusesAncestorDocuments(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	path := filepath.Join(dir, "Taskfile.yml")
	require.NoError(t, os.WriteFile(path, []byte("version: 42\ntasks:\n  hello:\n    cmds: [echo hello]\n"), 0o644))
	child := filepath.Join(dir, "child")
	require.NoError(t, os.Mkdir(child, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(child, "Taskfile.yml"),
		[]byte("version: 42\nnamespace: child\ntasks:\n  helper:\n    cmds: [echo helper]\n"), 0o644))

	e := NewExecutor(WithDir(child))
	e.ctx = context.Background()
	node, documents, err := e.getRootNode(false)
	require.NoError(t, err)
	require.Equal(t, path, node.Location())
	require.NoError(t, os.Remove(path))
	require.NoError(t, e.readRootTaskfile(node, documents))
	require.Same(t, documents[0], e.Taskfile)
	_, ok := e.TaskfileDAG.Taskfile("child")
	require.True(t, ok)
}

func TestFindRootWithoutSetup(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TMPDIR", dir)
	cacheDir := filepath.Join(dir, "task-git-repos")
	require.NoError(t, os.Mkdir(cacheDir, 0o755))
	path := filepath.Join(dir, "Taskfile.yml")
	require.NoError(t, os.WriteFile(path, []byte("version: 42\ntasks: {}\n"), 0o644))
	child := filepath.Join(dir, "child")
	require.NoError(t, os.Mkdir(child, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(child, "Taskfile.yml"),
		[]byte("version: 42\nnamespace: child\ntasks: {}\n"), 0o644))

	e := NewExecutor(WithDir(child))
	node, err := e.FindRoot(context.Background())
	require.NoError(t, err)
	require.Equal(t, path, node.Location())
	require.Nil(t, e.Taskfile)
	require.Nil(t, e.TaskfileDAG)
	require.Equal(t, TempDir{}, e.TempDir)
	_, err = os.Stat(cacheDir)
	require.NoError(t, err)
}

func TestSourceScansSeeFilesCreatedAfterDiscovery(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	taskfile := "version: 42\ntasks:\n  build:\n    sources: [src/**/*.txt]\n    cmds: [echo rebuilt]\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, "Taskfile.yml"), []byte(taskfile), 0o644))
	require.NoError(t, os.Mkdir(filepath.Join(dir, "src"), 0o755))
	oldSource := filepath.Join(dir, "src", "old.txt")
	require.NoError(t, os.WriteFile(oldSource, nil, 0o644))
	oldTime := time.Now().Add(-2 * time.Hour)
	require.NoError(t, os.Chtimes(oldSource, oldTime, oldTime))

	var stdout, stderr bytes.Buffer
	e := NewExecutor(WithDir(dir), WithStdout(&stdout), WithStderr(&stderr))
	ctx := context.Background()
	require.NoError(t, e.Setup(ctx))
	require.NoError(t, e.Run(ctx, &Call{Task: "build"}))
	require.Contains(t, stdout.String(), "rebuilt")

	stdout.Reset()
	require.NoError(t, e.Run(ctx, &Call{Task: "build"}))
	require.NotContains(t, stdout.String(), "rebuilt")

	newSource := filepath.Join(dir, "src", "new.txt")
	require.NoError(t, os.WriteFile(newSource, nil, 0o644))
	newTime := time.Now().Add(time.Hour)
	require.NoError(t, os.Chtimes(newSource, newTime, newTime))
	require.NoError(t, e.Run(ctx, &Call{Task: "build"}))
	require.Contains(t, stdout.String(), "rebuilt")
}
