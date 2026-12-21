package rivet

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestShouldIgnore(t *testing.T) {
	t.Parallel()

	assert.True(t, ShouldIgnore(filepath.FromSlash("/proj/.git/index")))
	assert.True(t, ShouldIgnore("/proj/.task"))
	assert.False(t, ShouldIgnore("/proj/src/main.c"))
}
