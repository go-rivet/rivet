package fingerprint

import (
	"context"

	"github.com/go-rivet/rivet/pkg/rivet/taskfile/ast"
)

type (
	CheckerOption func(*CheckerConfig)
	CheckerConfig struct {
		dry               bool
		tempDir           string
		sourcesChecker    SourcesCheckable
		timestampSnapshot *TimestampSourceSnapshot
	}
)

func WithDry(dry bool) CheckerOption {
	return func(config *CheckerConfig) {
		config.dry = dry
	}
}

func WithTempDir(tempDir string) CheckerOption {
	return func(config *CheckerConfig) {
		config.tempDir = tempDir
	}
}

func WithSourcesChecker(checker SourcesCheckable) CheckerOption {
	return func(config *CheckerConfig) {
		config.sourcesChecker = checker
	}
}

func WithTimestampSourceSnapshot(snapshot *TimestampSourceSnapshot) CheckerOption {
	return func(config *CheckerConfig) {
		config.timestampSnapshot = snapshot
	}
}

func IsTaskUpToDate(
	ctx context.Context,
	t *ast.Task,
	opts ...CheckerOption,
) (bool, error) {
	// Default config
	config := &CheckerConfig{
		tempDir:        "",
		dry:            false,
		sourcesChecker: nil,
	}

	// Apply functional options
	for _, opt := range opts {
		opt(config)
	}

	// If no sources checker was given, set up the default one
	if config.sourcesChecker == nil {
		config.sourcesChecker = NewTimestampChecker(config.tempDir, config.dry)
	}

	var matches []*ast.Glob
	if t.Transform != nil {
		matches = t.Transform.Matches
		if matchGlob, _ := t.Transform.SubstToGlob(); matchGlob != nil {
			matches = append(matches, matchGlob)
		}
	}

	// If no sources are set, the task should always run
	// i.e. it is never considered "up-to-date"
	if len(matches) == 0 {
		return false, nil
	}

	if checker, ok := config.sourcesChecker.(*TimestampChecker); ok && config.timestampSnapshot != nil {
		return checker.IsUpToDateWithSnapshot(t, config.timestampSnapshot)
	}
	return config.sourcesChecker.IsUpToDate(t)
}
