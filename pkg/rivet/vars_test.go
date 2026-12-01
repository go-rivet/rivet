// SPDX-FileCopyrightText: 2026 Timothy Rule
// SPDX-License-Identifier: MIT

package rivet

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestResetDynamicVarCache(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	taskfile := `version: 42
vars:
  ROOT: {sh: "cat value"}
tasks:
  example:
    vars:
      LOCAL: {sh: "cat value; printf local"}
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "Taskfile.yml"), []byte(taskfile), 0o644))
	valuePath := filepath.Join(dir, "value")
	require.NoError(t, os.WriteFile(valuePath, []byte("first"), 0o644))

	e := NewExecutor(WithDir(dir))
	require.NoError(t, e.Setup(context.Background()))
	task, ok := e.Taskfile.Tasks.Get("example")
	require.True(t, ok)
	dag := e.TaskfileDAG
	call := &Call{Task: "example"}

	check := func(root, local string) {
		t.Helper()
		vars, err := e.taskVars(task, call, true)
		require.NoError(t, err)
		gotLocal, ok := vars.Get("LOCAL")
		require.True(t, ok)
		require.Equal(t, local, gotLocal.Value)
		resolved, err := e.namespacedVars(task, call, vars, true)([]string{":ROOT"})
		require.NoError(t, err)
		require.Equal(t, root, resolved[":ROOT"])
	}

	check("first", "firstlocal")
	require.NoError(t, os.WriteFile(valuePath, []byte("second"), 0o644))
	check("first", "firstlocal")
	e.resetDynamicVarCache()
	require.Same(t, dag, e.TaskfileDAG)
	check("second", "secondlocal")
}
