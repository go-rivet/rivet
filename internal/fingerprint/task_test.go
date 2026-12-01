package fingerprint

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/go-rivet/rivet/pkg/rivet/taskfile/ast"
)

func TestIsTaskUpToDate(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                    string
		task                    *ast.Task
		setupMockSourcesChecker func(m *MockSourcesCheckable)
		expected                bool
	}{
		{
			name:     "expect FALSE when no sources are defined",
			task:     &ast.Task{Transform: nil},
			expected: false,
		},
		{
			name: "expect TRUE when sources are up-to-date",
			task: &ast.Task{
				Transform: &ast.Transform{
					Matches: []*ast.Glob{{Glob: "sources"}},
				},
			},
			setupMockSourcesChecker: func(m *MockSourcesCheckable) {
				m.EXPECT().IsUpToDate(mock.Anything).Return(true, nil)
			},
			expected: true,
		},
		{
			name: "expect FALSE when sources are NOT up-to-date",
			task: &ast.Task{
				Transform: &ast.Transform{
					Matches: []*ast.Glob{{Glob: "sources"}},
				},
			},
			setupMockSourcesChecker: func(m *MockSourcesCheckable) {
				m.EXPECT().IsUpToDate(mock.Anything).Return(false, nil)
			},
			expected: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			mockSourcesChecker := NewMockSourcesCheckable(t)
			if tt.setupMockSourcesChecker != nil {
				tt.setupMockSourcesChecker(mockSourcesChecker)
			}

			result, err := IsTaskUpToDate(
				t.Context(),
				tt.task,
				WithSourcesChecker(mockSourcesChecker),
			)
			require.NoError(t, err)
			assert.Equal(t, tt.expected, result)
		})
	}
}
