package rivet

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/go-rivet/rivet/internal/execext"
	"github.com/go-rivet/rivet/internal/filepathext"
	"github.com/go-rivet/rivet/internal/fingerprint"
	"github.com/go-rivet/rivet/internal/templater"
	"github.com/go-rivet/rivet/pkg/rivet/errors"
	"github.com/go-rivet/rivet/pkg/rivet/taskfile/ast"
)

type timestampValueCache struct {
	task     *ast.Task
	value    any
	snapshot *fingerprint.TimestampSourceSnapshot
}

func (cache *timestampValueCache) get(t *ast.Task, checker *fingerprint.TimestampChecker) (any, error) {
	if cache.task != nil && sameTimestampInputs(cache.task, t) {
		return cache.value, nil
	}
	value, snapshot, err := checker.ValueWithSnapshot(t)
	if err == nil {
		cache.task = t
		cache.value = value
		cache.snapshot = snapshot
	}
	return value, err
}

func sameTimestampInputs(a, b *ast.Task) bool {
	if a.Task != b.Task || a.Dir != b.Dir {
		return false
	}
	var aMatches, bMatches []*ast.Glob
	if a.Transform != nil {
		aMatches = a.Transform.Matches
	}
	if b.Transform != nil {
		bMatches = b.Transform.Matches
	}
	if len(aMatches) != len(bMatches) {
		return false
	}
	for i := range aMatches {
		if aMatches[i].Glob != bMatches[i].Glob || aMatches[i].Negate != bMatches[i].Negate {
			return false
		}
	}
	if a.Transform == nil || b.Transform == nil {
		return a.Transform == nil && b.Transform == nil
	}
	return a.Transform.Subst == b.Transform.Subst
}

// CompiledTask returns a copy of a task, but replacing variables in almost all
// properties using the Go template package.
func (e *Executor) CompiledTask(call *Call) (*ast.Task, error) {
	return e.compiledTask(call, true)
}

// FastCompiledTask is like CompiledTask, but it skippes dynamic variables.
func (e *Executor) FastCompiledTask(call *Call) (*ast.Task, error) {
	return e.compiledTask(call, false)
}

func (e *Executor) CompiledTaskForTaskList(call *Call) (*ast.Task, error) {
	origTask, err := e.GetTask(call)
	if err != nil {
		return nil, err
	}

	vars, err := e.taskVars(origTask, call, false)
	if err != nil {
		return nil, err
	}

	cache := &templater.Cache{Vars: vars, Namespaced: e.namespacedVars(origTask, call, vars, false)}

	return &ast.Task{
		Task:                 origTask.Task,
		Lua:                  origTask.Lua,
		Label:                templater.Replace(origTask.Label, cache),
		Desc:                 templater.Replace(origTask.Desc, cache),
		Prompt:               templater.Replace(origTask.Prompt, cache),
		Summary:              templater.Replace(origTask.Summary, cache),
		Aliases:              origTask.Aliases,
		Transform:            origTask.Transform,
		Dir:                  origTask.Dir,
		Set:                  origTask.Set,
		Shopt:                origTask.Shopt,
		Vars:                 vars,
		Dotenv:               origTask.Dotenv,
		Interactive:          origTask.Interactive,
		Internal:             origTask.Internal,
		Prefix:               origTask.Prefix,
		IgnoreError:          origTask.IgnoreError,
		Run:                  origTask.Run,
		IncludeVars:          origTask.IncludeVars,
		IncludedTaskfileVars: origTask.IncludedTaskfileVars,
		Platforms:            origTask.Platforms,
		Location:             origTask.Location,
		Requires:             origTask.Requires,
		Watch:                origTask.Watch,
		Namespace:            origTask.Namespace,
		Failfast:             origTask.Failfast,
	}, nil
}

func (e *Executor) compiledTask(call *Call, evaluateShVars bool) (*ast.Task, error) {
	return e.compiledTaskWithTimestampCache(call, evaluateShVars, nil)
}

func (e *Executor) compiledTaskWithTimestampCache(call *Call, evaluateShVars bool, timestampCache *timestampValueCache) (*ast.Task, error) {
	origTask, err := e.GetTask(call)
	if err != nil {
		return nil, err
	}

	var vars *ast.Vars
	if evaluateShVars {
		vars, err = e.taskVars(origTask, call, true)
	} else {
		vars, err = e.taskVars(origTask, call, false)
	}
	if err != nil {
		return nil, err
	}
	fullName := origTask.Task
	if matches, exists := vars.Get("MATCH"); exists {
		for _, match := range matches.Value.([]string) {
			fullName = strings.Replace(fullName, "*", match, 1)
		}
	}

	cache := &templater.Cache{Vars: vars, Namespaced: e.namespacedVars(origTask, call, vars, evaluateShVars)}

	// Resolve enum refs only when dynamic variables have been evaluated,
	// since enum refs may depend on shell-derived variables (e.g. fromJson)
	requires := origTask.Requires
	if evaluateShVars {
		requires = origTask.Requires.DeepCopy()
		if err := resolveEnumRefs(requires, cache); err != nil {
			return nil, err
		}
	}

	new := ast.Task{
		Task:                 origTask.Task,
		Lua:                  templater.Replace(origTask.Lua, cache),
		Label:                templater.Replace(origTask.Label, cache),
		Desc:                 templater.Replace(origTask.Desc, cache),
		Prompt:               templater.Replace(origTask.Prompt, cache),
		Summary:              templater.Replace(origTask.Summary, cache),
		Aliases:              origTask.Aliases,
		Dir:                  templater.Replace(origTask.Dir, cache),
		Set:                  origTask.Set,
		Shopt:                origTask.Shopt,
		Vars:                 vars,
		Dotenv:               templater.Replace(origTask.Dotenv, cache),
		Interactive:          origTask.Interactive,
		Internal:             origTask.Internal,
		Prefix:               templater.Replace(origTask.Prefix, cache),
		IgnoreError:          origTask.IgnoreError,
		Run:                  templater.Replace(origTask.Run, cache),
		IncludeVars:          origTask.IncludeVars,
		IncludedTaskfileVars: origTask.IncludedTaskfileVars,
		Platforms:            origTask.Platforms,
		Location:             origTask.Location,
		Requires:             requires,
		Watch:                origTask.Watch,
		Failfast:             origTask.Failfast,
		Namespace:            origTask.Namespace,
		FullName:             fullName,
	}
	new.Dir, err = execext.ExpandLiteral(new.Dir)
	if err != nil {
		return nil, err
	}
	if e.Dir != "" {
		new.Dir = filepathext.SmartJoin(e.Dir, new.Dir)
	}
	if new.Prefix == "" {
		new.Prefix = new.Task
	}
	if origTask.Transform != nil {
		new.Transform = &ast.Transform{
			Matches: templater.ReplaceGlobs(origTask.Transform.Matches, cache),
			Yields:  templater.ReplaceGlobs(origTask.Transform.Yields, cache),
			Subst:   templater.Replace(origTask.Transform.Subst, cache),
		}
		checker := fingerprint.NewTimestampChecker(e.TempDir.Fingerprint, e.Dry)
		var value any
		if timestampCache != nil {
			value, err = timestampCache.get(&new, checker)
		} else {
			value, err = checker.Value(&new)
		}
		if err != nil {
			return nil, err
		}
		vars.Set(strings.ToUpper(checker.Kind()), ast.Var{Live: value})

		// Adding new variables, requires us to refresh the templaters
		// cache of the the values manually
		cache.ResetCache()
	}

	if len(origTask.Cmds) > 0 {
		new.Cmds = make([]*ast.Cmd, 0, len(origTask.Cmds))
		for _, cmd := range origTask.Cmds {
			if cmd == nil {
				continue
			}
			// Defer commands are replaced in a lazy manner because
			// we need to include EXIT_CODE.
			if cmd.Defer {
				new.Cmds = append(new.Cmds, cmd.DeepCopy())
				continue
			}
			newCmd := cmd.DeepCopy()
			newCmd.Cmd = templater.Replace(cmd.Cmd, cache)
			newCmd.Lua = templater.Replace(cmd.Lua, cache)
			newCmd.Task = templater.Replace(cmd.Task, cache)
			newCmd.Vars = templater.ReplaceVars(cmd.Vars, cache)
			new.Cmds = append(new.Cmds, newCmd)
		}
	}
	if len(origTask.Deps) > 0 {
		new.Deps = make([]*ast.Dep, 0, len(origTask.Deps))
		for _, dep := range origTask.Deps {
			if dep == nil {
				continue
			}
			newDep := dep.DeepCopy()
			newDep.Task = templater.Replace(dep.Task, cache)
			newDep.Vars = templater.ReplaceVars(dep.Vars, cache)
			newDep.Cmd = templater.ReplaceWithExtra(dep.Cmd, cache, depCmdExtra(newDep.Vars))
			new.Deps = append(new.Deps, newDep)
		}
	}

	// We only care about templater errors if we are evaluating shell variables
	if evaluateShVars && cache.Err() != nil {
		return &new, cache.Err()
	}

	return &new, nil
}

func asAnySlice[T any](slice []T) []any {
	ret := make([]any, len(slice))
	for i, v := range slice {
		ret[i] = v
	}
	return ret
}

func resolveEnumRefs(requires *ast.Requires, cache *templater.Cache) error {
	if requires == nil || len(requires.Vars) == 0 {
		return nil
	}
	for _, v := range requires.Vars {
		if v.Enum == nil || v.Enum.Ref == "" {
			continue
		}
		resolved := templater.ResolveRef(v.Enum.Ref, cache)
		if cache.Err() != nil {
			return cache.Err()
		}
		arr, ok := resolved.([]any)
		if !ok {
			return fmt.Errorf("enum reference %q must resolve to a list", v.Enum.Ref)
		}
		strValues := make([]string, 0, len(arr))
		for _, item := range arr {
			s, ok := item.(string)
			if !ok {
				return fmt.Errorf("enum reference %q must contain only strings", v.Enum.Ref)
			}
			strValues = append(strValues, s)
		}
		v.Enum.Value = strValues
	}
	return nil
}

// depCmdExtra exposes a dependency's static vars to its cmd template.
func depCmdExtra(vars *ast.Vars) map[string]any {
	extra := make(map[string]any, vars.Len())
	for k, v := range vars.All() {
		if v.Sh == nil && v.Ref == "" {
			extra[k] = v.Value
		}
	}
	return extra
}

// globMatches returns the files matching globs, relative to dir.
func globMatches(dir string, globs []*ast.Glob) ([]string, error) {
	files, err := fingerprint.Globs(dir, globs)
	if err != nil {
		return nil, err
	}
	for i, file := range files {
		rel, err := filepath.Rel(dir, file)
		if err != nil {
			return nil, err
		}
		files[i] = filepath.ToSlash(rel)
	}
	return files, nil
}

// globYields returns the files for yield globs, relative to dir. Yields are
// outputs of the task and may not exist on disk yet, so literal (non-glob)
// patterns are used as-is instead of being globbed.
func globYields(dir string, yields []*ast.Glob) ([]string, error) {
	var literals []string
	var globs []*ast.Glob
	for _, y := range yields {
		if y.Negate || strings.ContainsAny(y.Glob, "*?[") {
			globs = append(globs, y)
		} else {
			literals = append(literals, y.Glob)
		}
	}
	files, err := globMatches(dir, globs)
	if err != nil {
		return nil, err
	}
	files = append(files, literals...)
	sort.Strings(files)
	return files, nil
}

// transformPairs returns the MATCH/YIELD pairs produced by the transform subst rule.
func transformPairs(dir string, transform *ast.Transform, location *ast.Location) ([]map[string]string, error) {
	var pairs []map[string]string
	parts := strings.SplitN(transform.Subst, ":", 2)
	if len(parts) != 2 {
		return nil, errors.TaskfileInvalidError{
			URI: location.Taskfile,
			Err: fmt.Errorf("invalid transform subst format '%s' (expected from:to)", transform.Subst),
		}
	}
	fromPattern, toPattern := parts[0], parts[1]
	wildcardIdx := strings.IndexByte(fromPattern, '%')
	prefix := fromPattern
	suffix := ""
	if wildcardIdx != -1 {
		prefix = fromPattern[:wildcardIdx]
		suffix = fromPattern[wildcardIdx+1:]
	}

	tglob := []*ast.Glob{}
	matchGlob, _ := transform.SubstToGlob()
	tglob = append(tglob, matchGlob)
	glist, err := fingerprint.Globs(dir, tglob)
	if err != nil {
		return nil, err
	}
	for _, v := range glist {
		relPath, err := filepath.Rel(dir, v)
		if err != nil {
			return nil, err
		}
		// Patterns are written with forward slashes on every platform.
		relPath = filepath.ToSlash(relPath)

		// If wildcardIdx was found, validate and extract stem text
		var yieldPath string
		if wildcardIdx != -1 {
			if !strings.HasPrefix(relPath, prefix) || !strings.HasSuffix(relPath, suffix) || len(relPath) < len(prefix)+len(suffix) {
				continue // Skip files matched by generic globs that don't match our subst rule
			}
			stem := relPath[len(prefix) : len(relPath)-len(suffix)]
			yieldPath = strings.ReplaceAll(toPattern, "%", stem)
		} else {
			if relPath != fromPattern {
				continue
			}
			yieldPath = toPattern
		}

		// Store as a mapping context dictionary
		pairs = append(pairs, map[string]string{
			"MATCH": relPath,
			"YIELD": yieldPath,
		})
	}
	return pairs, nil
}
