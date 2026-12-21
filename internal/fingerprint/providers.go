// SPDX-FileCopyrightText: 2026 Timothy Rule
// SPDX-License-Identifier: MIT

package fingerprint

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/go-rivet/rivet/internal/execext"
	"github.com/go-rivet/rivet/internal/filepathext"
	"github.com/go-rivet/rivet/pkg/rivet/taskfile/ast"
	"github.com/mattn/go-zglob"
	"golang.org/x/sync/errgroup"
	"mvdan.cc/sh/v3/expand"
	"mvdan.cc/sh/v3/pattern"
	"mvdan.cc/sh/v3/syntax"
)

var ErrNoSourcesMatched = errors.New("fingerprint: source glob pattern matched zero files")

// dirReadResult holds the fs.DirEntry values that a single task-scoped glob pattern
// matched. All differentiating logic (out-of-date checks, max-time tracking, etc.)
// is applied afterward by inspecting the collected results.
type dirReadResult struct {
	glob    string
	negate  bool
	entries []fs.DirEntry
}

// walkDirWithProvider evaluates an array of task-scoped patterns concurrently.
func walkDirWithProvider(ctx context.Context, dir string, globs []*ast.Glob) ([]dirReadResult, error) {
	if os.Getenv("RIVET_MTIME_GLOB_BACKEND") == "mvdan" {
		return walkDirWithMVdan(ctx, dir, globs)
	}
	results, handled, err := walkDirWithZglob(dir, globs)
	if err != nil {
		return nil, err
	}
	if handled {
		return results, nil
	}
	return walkDirWithMVdan(ctx, dir, globs)
}

func walkDirWithMVdan(ctx context.Context, dir string, globs []*ast.Glob) ([]dirReadResult, error) {
	if len(globs) == 0 {
		return nil, nil
	}
	g, ctx := errgroup.WithContext(ctx)

	var mu sync.Mutex
	var results []dirReadResult

	for _, gPattern := range globs {
		g.Go(func() error {
			if err := ctx.Err(); err != nil {
				return nil
			}
			var entries []fs.DirEntry
			if pattern.HasMeta(gPattern.Glob, 0) {
				// Glob pattern: expand.Fields applies the actual shell glob matching
				// and returns the matched paths, which we resolve into DirEntry values.
				cfg := &expand.Config{
					Env: expand.FuncEnviron(os.Getenv),
					ReadDir2: func(dirPath string) ([]fs.DirEntry, error) {
						return os.ReadDir(dirPath)
					},
					GlobStar: true,
				}
				matchedPaths, err := mvdanGlob(cfg, dir, gPattern.Glob)
				if err != nil {
					return err
				}
				entries, err = statMatchedPaths(matchedPaths)
				if err != nil {
					return err
				}
			} else {
				// Non-glob pattern (i.e. single file/directory). Only the pattern is parsed,
				// so the directory is never interpreted by the shell. Literal, unlike
				// Fields, does not split on whitespace or expand braces.
				words, err := parseWords(execext.PrepareGlob(gPattern.Glob))
				if err != nil {
					return err
				}
				cfg := &expand.Config{
					Env: expand.FuncEnviron(os.Getenv),
				}
				var expandedWords []string
				for _, w := range words {
					expr, err := expand.Literal(cfg, w)
					if err != nil {
						return err
					}
					expandedWords = append(expandedWords, expr)
				}
				expandedPath := filepathext.SmartJoin(dir, strings.Join(expandedWords, " "))

				cleanPath := filepath.Clean(expandedPath)
				fi, err := os.Stat(cleanPath)
				if err != nil && !errors.Is(err, fs.ErrNotExist) {
					return err
				}
				if err == nil {
					entries = []fs.DirEntry{fs.FileInfoToDirEntry(fi)}
				}
			}

			mu.Lock()
			results = append(results, dirReadResult{glob: gPattern.Glob, negate: gPattern.Negate, entries: entries})
			mu.Unlock()
			return nil
		})
	}

	if err := g.Wait(); err != nil {
		return nil, err
	}
	return results, nil
}

// mvdanGlob expands the glob g in dir. Quotes only group text, as they do for
// the zglob backend, so wildcards in quoted text are still matched. Globs that
// cannot be resolved to literal patterns (e.g. command substitution) are
// expanded as shell words.
func mvdanGlob(cfg *expand.Config, dir, g string) ([]string, error) {
	patterns, err := execext.GlobPatterns(g)
	if err != nil {
		words, err := parseWords(execext.JoinGlob(dir, g))
		if err != nil {
			return nil, err
		}
		return expand.Fields(cfg, words...)
	}
	var matches []string
	for _, p := range patterns {
		words, err := parseWords(execext.JoinPattern(dir, p))
		if err != nil {
			return nil, err
		}
		fields, err := expand.Fields(cfg, words...)
		if err != nil {
			return nil, err
		}
		matches = append(matches, fields...)
	}
	return matches, nil
}

func parseWords(s string) ([]*syntax.Word, error) {
	p := syntax.NewParser()
	var words []*syntax.Word
	for w, err := range p.WordsSeq(strings.NewReader(s)) {
		if err != nil {
			return nil, err
		}
		words = append(words, w)
	}
	return words, nil
}

func walkDirWithZglob(dir string, globs []*ast.Glob) ([]dirReadResult, bool, error) {
	results := make([]dirReadResult, len(globs))
	for i, g := range globs {
		patterns, err := execext.ExpandGlobPatterns(dir, g.Glob)
		if err != nil {
			return nil, false, nil
		}
		var paths []string
		for _, pattern := range patterns {
			matches, err := zglob.GlobFollowSymlinks(pattern)
			if err != nil {
				if errors.Is(err, fs.ErrNotExist) {
					continue
				}
				return nil, false, nil
			}
			paths = append(paths, matches...)
		}
		entries, err := statMatchedPaths(paths)
		if err != nil {
			return nil, true, err
		}
		results[i] = dirReadResult{glob: g.Glob, negate: g.Negate, entries: entries}
	}
	return results, true, nil
}

// statMatchedPaths resolves the glob-matched paths returned by expand.Fields into
// their corresponding fs.DirEntry values.
func statMatchedPaths(paths []string) ([]fs.DirEntry, error) {
	entries := make([]fs.DirEntry, 0, len(paths))
	for _, path := range paths {
		fi, err := os.Lstat(path)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			return nil, err
		}
		entries = append(entries, fs.FileInfoToDirEntry(fi))
	}
	return entries, nil
}

// evaluateGenerateResults determines the max modification time across generated
// outputs and whether they are out of date (missing, or a matched dir has no files).
func evaluateGenerateResults(results []dirReadResult) (maxTime time.Time, outOfDate bool, err error) {
	for _, r := range results {
		if r.negate {
			continue
		}
		if len(r.entries) == 0 {
			return maxTime, true, nil
		}
		hasFiles := false
		for _, entry := range r.entries {
			if entry.IsDir() {
				continue
			}
			info, err := entry.Info()
			if err != nil {
				return maxTime, true, err
			}
			hasFiles = true
			if modTime := info.ModTime(); modTime.After(maxTime) {
				maxTime = modTime
			}
		}
		if !hasFiles {
			return maxTime, true, nil
		}
	}
	return maxTime, false, nil
}

// evaluateSourceResults reports whether any collected source file is newer than threshold.
func evaluateSourceResults(results []dirReadResult, threshold time.Time) (outOfDate bool, err error) {
	for _, r := range results {
		if r.negate {
			continue
		}
		for _, entry := range r.entries {
			if entry.IsDir() {
				continue
			}
			info, err := entry.Info()
			if err != nil {
				return false, err
			}
			if info.ModTime().After(threshold) {
				return true, nil
			}
		}
	}
	return false, nil
}

// evaluateMaxTimeResults determines the latest modification time across all collected entries.
func evaluateMaxTimeResults(results []dirReadResult) time.Time {
	var maxTime time.Time
	for _, r := range results {
		if r.negate {
			continue
		}
		for _, entry := range r.entries {
			if entry.IsDir() {
				continue
			}
			if info, err := entry.Info(); err == nil {
				if modTime := info.ModTime(); modTime.After(maxTime) {
					maxTime = modTime
				}
			}
		}
	}
	return maxTime
}
