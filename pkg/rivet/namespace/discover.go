// SPDX-FileCopyrightText: 2026 Timothy Rule
// SPDX-License-Identifier: MIT

package namespace

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"

	"github.com/mattn/go-zglob/fastwalk"

	"github.com/go-rivet/rivet/pkg/rivet/taskfile"
	"github.com/go-rivet/rivet/pkg/rivet/taskfile/ast"
)

// Discover searches rootDir for Taskfiles with a known name. Version 42
// Taskfiles that declare a namespace are added to the DAG and their qualified
// first task of each name to root.
func (dag *DAG) Discover(ctx context.Context, reader *taskfile.Reader, rootDir, rootLocation string, root *ast.Taskfile) error {
	// Only one Taskfile is read per directory, chosen by DefaultTaskfiles
	// order. The root Taskfile's directory is ignored.
	rootDirOfTaskfile := filepath.Clean(filepath.Dir(rootLocation))
	priorities := make(map[string]int, len(taskfile.DefaultTaskfiles))
	caseInsensitive := runtime.GOOS == "windows" || runtime.GOOS == "darwin"
	nameKey := func(name string) string {
		if caseInsensitive {
			return strings.ToLower(name)
		}
		return name
	}
	for i, name := range taskfile.DefaultTaskfiles {
		key := nameKey(name)
		if _, exists := priorities[key]; !exists {
			priorities[key] = i
		}
	}
	if len(priorities) == 0 {
		return nil
	}

	type selectedTaskfile struct {
		priority int
		path     string
	}
	selected := make(map[string]selectedTaskfile)
	var mu sync.Mutex
	walkRoot := filepath.Clean(rootDir)
	err := fastwalk.FastWalk(walkRoot, func(path string, mode os.FileMode) error {
		if mode == os.ModeSymlink {
			resolved, err := filepath.EvalSymlinks(path)
			if err == nil {
				if info, err := os.Lstat(resolved); err == nil && info.IsDir() {
					return fastwalk.TraverseLink
				}
			}
		}
		if path == walkRoot {
			return nil
		}
		priority, ok := priorities[nameKey(filepath.Base(path))]
		if !ok {
			return nil
		}
		path = filepath.Clean(path)
		dir := filepath.Dir(path)
		if dir == rootDirOfTaskfile {
			return nil
		}
		mu.Lock()
		current, exists := selected[dir]
		if !exists || priority < current.priority {
			selected[dir] = selectedTaskfile{priority: priority, path: path}
		}
		mu.Unlock()
		return nil
	})
	if err != nil {
		return err
	}
	dirs := make([]string, 0, len(selected))
	for dir := range selected {
		dirs = append(dirs, dir)
	}
	slices.Sort(dirs)

	for _, dir := range dirs {
		path := selected[dir].path
		node, err := taskfile.NewFileNode(path, filepath.Dir(path))
		if err != nil {
			return err
		}
		tfs, err := reader.ReadDocuments(ctx, node)
		if err != nil {
			return err
		}
		for _, tf := range tfs {
			if !tf.Version.Equal(ast.V42) || tf.Namespace == "" {
				continue
			}
			if err := dag.AddDocument(tf, root); err != nil {
				return fmt.Errorf("%s: %w", path, err)
			}
		}
	}
	return nil
}

// AddDocument qualifies the task names of taskfile, adds it to the DAG and
// lists the first task of each name on root. The others are reachable through
// the DAG.
func (dag *DAG) AddDocument(taskfile, root *ast.Taskfile) error {
	QualifyTaskNames(taskfile)
	if err := dag.AddTaskfile(taskfile); err != nil {
		return err
	}
	for name, task := range taskfile.Tasks.All(nil) {
		if _, exists := root.Tasks.Get(name); !exists {
			root.Tasks.Set(name, task)
		}
	}
	return nil
}
