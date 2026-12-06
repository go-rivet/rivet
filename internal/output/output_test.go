package output_test

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/go-rivet/rivet/internal/output"
	"github.com/go-rivet/rivet/internal/templater"
	"github.com/go-rivet/rivet/pkg/rivet/taskfile/ast"
)

func TestInterleaved(t *testing.T) {
	t.Parallel()

	var b bytes.Buffer
	var o output.Output = output.NewInterleaved()
	w, _, cleanup, err := o.WrapWriter(&b, io.Discard, "", nil)
	require.NoError(t, err)

	_, _ = fmt.Fprintln(w, "foo\nbar")
	assert.Equal(t, "foo\nbar\n", b.String())
	_, _ = fmt.Fprintln(w, "baz")
	assert.Equal(t, "foo\nbar\nbaz\n", b.String())

	// Partial lines are held until completed or the writer is closed.
	_, _ = fmt.Fprint(w, "par")
	assert.Equal(t, "foo\nbar\nbaz\n", b.String())
	_, _ = fmt.Fprint(w, "tial\nrest")
	assert.Equal(t, "foo\nbar\nbaz\npartial\n", b.String())
	require.NoError(t, cleanup(nil))
	assert.Equal(t, "foo\nbar\nbaz\npartial\nrest", b.String())
}

func TestPassthrough(t *testing.T) {
	t.Parallel()

	var b bytes.Buffer
	w, _, _, err := output.Passthrough{}.WrapWriter(&b, io.Discard, "", nil)
	require.NoError(t, err)

	_, _ = fmt.Fprint(w, "prompt: ")
	assert.Equal(t, "prompt: ", b.String())
}

func TestGroup(t *testing.T) {
	t.Parallel()

	var b bytes.Buffer
	var o output.Output = output.Group{}
	stdOut, stdErr, cleanup, err := o.WrapWriter(&b, io.Discard, "", nil)
	require.NoError(t, err)

	_, _ = fmt.Fprintln(stdOut, "out\nout")
	assert.Equal(t, "", b.String())
	_, _ = fmt.Fprintln(stdErr, "err\nerr")
	assert.Equal(t, "", b.String())
	_, _ = fmt.Fprintln(stdOut, "out")
	assert.Equal(t, "", b.String())
	_, _ = fmt.Fprintln(stdErr, "err")
	assert.Equal(t, "", b.String())

	require.NoError(t, cleanup(nil))
	assert.Equal(t, "out\nout\nerr\nerr\nout\nerr\n", b.String())
}

func TestGroupWithBeginEnd(t *testing.T) {
	t.Parallel()

	tmpl := func() (*templater.Cache, error) {
		return &templater.Cache{
			Vars: ast.NewVars(
				&ast.VarElement{
					Key:   "VAR1",
					Value: ast.Var{Value: "example-value"},
				},
			),
		}, nil
	}

	var o output.Output = output.Group{
		Begin: "::group::{{ .VAR1 }}",
		End:   "::endgroup::",
	}
	t.Run("simple", func(t *testing.T) {
		t.Parallel()

		var b bytes.Buffer
		w, _, cleanup, err := o.WrapWriter(&b, io.Discard, "", tmpl)
		require.NoError(t, err)

		_, _ = fmt.Fprintln(w, "foo\nbar")
		assert.Equal(t, "", b.String())
		_, _ = fmt.Fprintln(w, "baz")
		assert.Equal(t, "", b.String())
		require.NoError(t, cleanup(nil))
		assert.Equal(t, "::group::example-value\nfoo\nbar\nbaz\n::endgroup::\n", b.String())
	})
	t.Run("no output", func(t *testing.T) {
		t.Parallel()

		var b bytes.Buffer
		_, _, cleanup, err := o.WrapWriter(&b, io.Discard, "", tmpl)
		require.NoError(t, err)
		require.NoError(t, cleanup(nil))
		assert.Equal(t, "", b.String())
	})
}

func TestGroupErrorOnlySwallowsOutputOnNoError(t *testing.T) {
	t.Parallel()

	var b bytes.Buffer
	var o output.Output = output.Group{
		ErrorOnly: true,
	}
	stdOut, stdErr, cleanup, err := o.WrapWriter(&b, io.Discard, "", nil)
	require.NoError(t, err)

	_, _ = fmt.Fprintln(stdOut, "std-out")
	_, _ = fmt.Fprintln(stdErr, "std-err")

	require.NoError(t, cleanup(nil))
	assert.Empty(t, b.String())
}

func TestGroupErrorOnlyShowsOutputOnError(t *testing.T) {
	t.Parallel()

	var b bytes.Buffer
	var o output.Output = output.Group{
		ErrorOnly: true,
	}
	stdOut, stdErr, cleanup, err := o.WrapWriter(&b, io.Discard, "", nil)
	require.NoError(t, err)

	_, _ = fmt.Fprintln(stdOut, "std-out")
	_, _ = fmt.Fprintln(stdErr, "std-err")

	require.NoError(t, cleanup(errors.New("any-error")))
	assert.Equal(t, "std-out\nstd-err\n", b.String())
}

func TestPrefixed(t *testing.T) { //nolint:paralleltest // cannot run in parallel
	var b bytes.Buffer
	var o output.Output = output.NewPrefixed()
	w, _, cleanup, err := o.WrapWriter(&b, io.Discard, "prefix", nil)
	require.NoError(t, err)

	t.Run("simple use cases", func(t *testing.T) { //nolint:paralleltest // cannot run in parallel
		b.Reset()

		_, _ = fmt.Fprintln(w, "foo\nbar")
		assert.Equal(t, "[prefix] foo\n[prefix] bar\n", b.String())
		_, _ = fmt.Fprintln(w, "baz")
		assert.Equal(t, "[prefix] foo\n[prefix] bar\n[prefix] baz\n", b.String())
		require.NoError(t, cleanup(nil))
	})

	t.Run("multiple writes for a single line", func(t *testing.T) { //nolint:paralleltest // cannot run in parallel
		b.Reset()

		for _, char := range []string{"T", "e", "s", "t", "!"} {
			_, _ = fmt.Fprint(w, char)
			assert.Equal(t, "", b.String())
		}

		require.NoError(t, cleanup(nil))
		assert.Equal(t, "[prefix] Test!\n", b.String())
	})
}

func TestWrapWriterLoadsCacheOnlyForTemplates(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name  string
		style output.Output
		loads int
	}{
		{"interleaved", output.NewInterleaved(), 0},
		{"passthrough", output.Passthrough{}, 0},
		{"prefixed", output.NewPrefixed(), 0},
		{"logger", output.Logger{}, 0},
		{"group without markers", output.Group{}, 0},
		{"group with literal markers", output.Group{Begin: "begin", End: "end"}, 0},
		{"group with template markers", output.Group{Begin: "{{.VALUE}}", End: "{{.VALUE}}"}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			loads := 0
			newCache := func() (*templater.Cache, error) {
				loads++
				return &templater.Cache{Vars: ast.NewVars(
					&ast.VarElement{Key: "VALUE", Value: ast.Var{Value: "marker"}},
				)}, nil
			}
			var b bytes.Buffer
			w, _, closeWriter, err := tc.style.WrapWriter(&b, io.Discard, "prefix", newCache)
			require.NoError(t, err)
			_, err = fmt.Fprintln(w, "content")
			require.NoError(t, err)
			require.NoError(t, closeWriter(nil))
			require.Equal(t, tc.loads, loads)
			if tc.loads != 0 {
				require.Equal(t, "marker\ncontent\nmarker\n", b.String())
			}
		})
	}
}

func TestGroupReportsTemplateErrors(t *testing.T) {
	t.Parallel()

	expected := errors.New("cannot create cache")
	_, _, _, err := (output.Group{Begin: "{{.VALUE}}"}).WrapWriter(io.Discard, io.Discard, "", func() (*templater.Cache, error) {
		return nil, expected
	})
	require.ErrorIs(t, err, expected)

	_, _, _, err = (output.Group{Begin: "{{.MISSING}}"}).WrapWriter(io.Discard, io.Discard, "", func() (*templater.Cache, error) {
		return &templater.Cache{Namespaced: func([]string) (map[string]any, error) {
			return nil, expected
		}}, nil
	})
	require.ErrorIs(t, err, expected)
}
