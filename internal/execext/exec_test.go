package execext

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestExpandGlobPatterns_shellSyntaxInPath(t *testing.T) {
	t.Parallel()

	for _, dir := range []string{"/Program Files (x86)/proj", "/a&b/proj"} {
		fields, err := ExpandGlobPatterns(dir, "*.c")
		require.NoError(t, err, dir)
		assert.Equal(t, []string{dir + "/*.c"}, fields)
	}
}

func TestExpandGlobPatterns_whitespace(t *testing.T) {
	t.Parallel()

	tests := map[string]string{
		"my dir/*.go":      "/d/my dir/*.go",
		`'my dir/*.go'`:    "/d/my dir/*.go",
		`"my dir/*.go"`:    "/d/my dir/*.go",
		`my\ dir/*.go`:     "/d/my dir/*.go",
		"my\tdir/*.go":     "/d/my\tdir/*.go",
		"my\ndir/*.go":     "/d/my\ndir/*.go",
		"my\rdir/*.go":     "/d/my\rdir/*.go",
		"a  b/*.go":        "/d/a  b/*.go",
		`"a b"/'c d'/*.go`: "/d/a b/c d/*.go",
	}
	for glob, want := range tests {
		fields, err := ExpandGlobPatterns("/d", glob)
		require.NoError(t, err, glob)
		assert.Equal(t, []string{want}, fields, glob)
	}
}

func TestPrepareGlob_windowsSeparators(t *testing.T) {
	t.Parallel()

	assert.Equal(t, `src/*.c`, prepareGlob(`src\*.c`, true))
	assert.Equal(t, `my\ dir/*.c`, prepareGlob(`my\ dir\*.c`, true))
	assert.Equal(t, `"my dir/*.c"`, prepareGlob(`"my dir\*.c"`, true))
	assert.Equal(t, `my' 'dir/*.c`, prepareGlob(`my dir\*.c`, true))
}
