// SPDX-FileCopyrightText: 2026 Timothy Rule
// SPDX-License-Identifier: MIT

package namespace_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/go-rivet/rivet/pkg/rivet/namespace"
	"github.com/go-rivet/rivet/pkg/rivet/taskfile/ast"
)

func TestLocalVariableRenderingUsesScopeLayers(t *testing.T) {
	dag, err := namespace.NewDAG(&ast.Taskfile{Vars: ast.NewVars(
		&ast.VarElement{Key: "ROOT", Value: ast.Var{Value: "root"}},
	)})
	require.NoError(t, err)
	scope := &namespace.Scope{
		DAG:     dag,
		Env:     map[string]any{"VALUE": "env", "ENV_ONLY": "environment"},
		Special: map[string]any{"VALUE": "special"},
		Local:   map[string]any{"VALUE": "local"},
		LocalVars: map[string]ast.Var{
			"TEXT": {Value: "{{.VALUE}}/{{.ENV_ONLY}}/{{.:ROOT}}"},
			"REF":  {Ref: ".VALUE"},
			"LIST": {Value: []string{"{{.VALUE}}", "{{.:ROOT}}"}},
		},
	}

	for name, want := range map[string]any{
		"TEXT": "local/environment/root",
		"REF":  "local",
		"LIST": []string{"local", "root"},
	} {
		value, ok, err := scope.ResolveLocal(name)
		require.NoError(t, err)
		require.True(t, ok)
		require.Equal(t, want, value)
	}
}
