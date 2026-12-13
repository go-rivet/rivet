package ast_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v3"

	"github.com/go-rivet/rivet/pkg/rivet/taskfile/ast"
)

func TestCmdParse(t *testing.T) {
	t.Parallel()

	const (
		yamlCmd      = `echo "a string command"`
		yamlDep      = `task: task-name`
		yamlTaskCall = `
task: another-task
vars:
  PARAM1: VALUE1
  PARAM2: VALUE2
`
		yamlDeferredCall = `defer: { task: some_task, vars: { PARAM1: "var" } }`
		yamlDeferredCmd  = `defer: echo 'test'`
	)
	tests := []struct {
		content  string
		v        any
		expected any
	}{
		{
			yamlCmd,
			&ast.Cmd{},
			&ast.Cmd{Cmd: `echo "a string command"`},
		},
		{
			yamlTaskCall,
			&ast.Cmd{},
			&ast.Cmd{
				Task: "another-task",
				Vars: ast.NewVars(
					&ast.VarElement{
						Key: "PARAM1",
						Value: ast.Var{
							Value: "VALUE1",
						},
					},
					&ast.VarElement{
						Key: "PARAM2",
						Value: ast.Var{
							Value: "VALUE2",
						},
					},
				),
			},
		},
		{
			yamlDeferredCmd,
			&ast.Cmd{},
			&ast.Cmd{Cmd: "echo 'test'", Defer: true},
		},
		{
			yamlDeferredCall,
			&ast.Cmd{},
			&ast.Cmd{
				Task: "some_task",
				Vars: ast.NewVars(
					&ast.VarElement{
						Key: "PARAM1",
						Value: ast.Var{
							Value: "var",
						},
					},
				),
				Defer: true,
			},
		},
		{
			yamlDep,
			&ast.Dep{},
			&ast.Dep{Task: "task-name"},
		},
		{
			yamlTaskCall,
			&ast.Dep{},
			&ast.Dep{
				Task: "another-task",
				Vars: ast.NewVars(
					&ast.VarElement{
						Key: "PARAM1",
						Value: ast.Var{
							Value: "VALUE1",
						},
					},
					&ast.VarElement{
						Key: "PARAM2",
						Value: ast.Var{
							Value: "VALUE2",
						},
					},
				),
			},
		},
	}
	for _, test := range tests {
		err := yaml.Unmarshal([]byte(test.content), test.v)
		require.NoError(t, err)
		assert.Equal(t, test.expected, test.v)
	}
}

func TestExtParse(t *testing.T) {
	t.Parallel()

	const content = `
version: 42
extensions: &docs
  dev.go-rivet/doc:
    examples:
      - {42: value}
defaults: &defaults
  ext: *docs
<<: *defaults
vars:
  FOO:
    sh: echo foo
    ext: *docs
tasks:
  build:
    <<: *defaults
    vars:
      BAR:
        ext: *docs
        sh: echo bar
    cmds:
      - echo build
`
	var taskfile ast.Taskfile
	require.NoError(t, yaml.Unmarshal([]byte(content), &taskfile))

	variable, ok := taskfile.Vars.Get("FOO")
	require.True(t, ok)
	require.NotNil(t, variable.Sh)
	assert.Equal(t, "echo foo", *variable.Sh)
	task, ok := taskfile.Tasks.Get("build")
	require.True(t, ok)
	variable, ok = task.Vars.Get("BAR")
	require.True(t, ok)
	require.NotNil(t, variable.Sh)
	assert.Equal(t, "echo bar", *variable.Sh)
	_, err := json.Marshal(task)
	require.NoError(t, err)
}

func TestExtDoesNotChangeTaskOrVar(t *testing.T) {
	t.Parallel()

	var without, with ast.Task
	require.NoError(t, yaml.Unmarshal([]byte("cmds: [echo ok]\nvars: {FOO: {sh: echo foo}}\n"), &without))
	require.NoError(t, yaml.Unmarshal([]byte(`
ext:
  dev.go-rivet/doc:
    arbitrary: [1, {2: value}]
cmds: [echo ok]
vars:
  FOO:
    sh: echo foo
    ext: {any-extension: {anything: true}}
`), &with))
	withoutJSON, err := json.Marshal(without)
	require.NoError(t, err)
	withJSON, err := json.Marshal(with)
	require.NoError(t, err)
	assert.JSONEq(t, string(withoutJSON), string(withJSON))
}

func TestExtIsIgnored(t *testing.T) {
	t.Parallel()

	cases := map[string]string{
		"taskfile":      "ext: scalar",
		"taskfile null": "ext: null",
		"task":          "tasks: {build: {ext: [arbitrary, values]}}",
		"global var":    "vars: {FOO: {ext: scalar}}",
		"task var":      "tasks: {build: {vars: {FOO: {ext: scalar}}}}",
		"alias":         "value: &value scalar\ntasks: {build: {ext: *value}}",
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var taskfile ast.Taskfile
			require.NoError(t, yaml.Unmarshal([]byte("version: 42\n"+content+"\n"), &taskfile))
		})
	}
}

func TestVarLiveAndDir(t *testing.T) {
	t.Parallel()

	t.Run("live value", func(t *testing.T) {
		var got ast.Var
		require.NoError(t, yaml.Unmarshal([]byte("live: [one, two]\n"), &got))
		assert.Equal(t, []any{"one", "two"}, got.Live)
	})

	t.Run("shell working directory", func(t *testing.T) {
		var got ast.Var
		require.NoError(t, yaml.Unmarshal([]byte("sh: echo value\ndir: ./subdir\n"), &got))
		require.NotNil(t, got.Sh)
		assert.Equal(t, "echo value", *got.Sh)
		assert.Equal(t, "./subdir", got.Dir)
	})
}
