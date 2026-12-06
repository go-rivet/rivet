// SPDX-FileCopyrightText: 2026 Timothy Rule
// SPDX-License-Identifier: MIT

package templater

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/go-rivet/rivet/pkg/rivet/taskfile/ast"
)

func TestCacheResetReflectsVariableChanges(t *testing.T) {
	vars := ast.NewVars(&ast.VarElement{Key: "VALUE", Value: ast.Var{Value: "first"}})
	cache := &Cache{Vars: vars}
	require.Equal(t, "first", Replace("{{.VALUE}}", cache))

	vars.Set("VALUE", ast.Var{Value: "second"})
	cache.ResetCache()
	require.Equal(t, "second", Replace("{{.VALUE}}", cache))

	command := "echo dynamic"
	vars.Set("VALUE", ast.Var{Sh: &command})
	cache.ResetCache()
	require.Equal(t, "", Replace("{{.VALUE}}", cache))
	require.NoError(t, cache.Err())
}

func TestCacheLoadsValuesOnDemand(t *testing.T) {
	value := "first"
	loads := 0
	cache := &Cache{LoadValues: func() map[string]any {
		loads++
		return map[string]any{"VALUE": value}
	}}

	require.Equal(t, []string{"plain"}, Replace([]string{"plain"}, cache))
	require.Zero(t, loads)
	require.Equal(t, "first", ResolveRef(".VALUE", cache))
	require.Equal(t, "first", Replace("{{.VALUE}}", cache))
	require.Equal(t, 1, loads)

	value = "second"
	cache.ResetCache()
	require.Equal(t, "second", Replace("{{.VALUE}}", cache))
	require.Equal(t, 2, loads)
	require.NoError(t, cache.Err())
}
