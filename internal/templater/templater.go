//go:generate go run ../../cmd/docgen templater
package templater

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"strings"
	"sync"

	"text/template"

	"github.com/go-rivet/rivet/internal/deepcopy"
	"github.com/go-rivet/rivet/internal/templater/sprig"
	"github.com/go-rivet/rivet/internal/templater/task"
	"github.com/go-rivet/rivet/pkg/rivet/taskfile/ast"
)

var funcs = template.FuncMap{}

// lookupRe matches a lone '{{ ... }}' expression, used by resolveDirectLookup.
// Compiled once since regexp.MustCompile is expensive to run per call.
var lookupRe = regexp.MustCompile(`^\{\{(.+)\}\}$`)

// templateCache holds parsed templates keyed by their source text, avoiding
// re-parsing (which allocates a lexer/AST) for strings seen more than once,
// e.g. the same command template rendered for each item in a loop.
var templateCache sync.Map // map[string]*template.Template

// bufPool reuses bytes.Buffers across template executions to cut down on
// per-call allocations.
var bufPool = sync.Pool{
	New: func() any { return new(bytes.Buffer) },
}

// parseTemplate returns a cached *template.Template for s, parsing and
// caching it on first use.
func parseTemplate(s string) (*template.Template, error) {
	if t, ok := templateCache.Load(s); ok {
		return t.(*template.Template), nil
	}
	tpl, err := template.New("").Funcs(funcs).Parse(s)
	if err != nil {
		return nil, err
	}
	// If another goroutine raced us, keep whichever was stored first.
	actual, _ := templateCache.LoadOrStore(s, tpl)
	return actual.(*template.Template), nil
}

func init() {
	maps.Copy(funcs, sprig.SprigFuncs)
	maps.Copy(funcs, task.TaskFuncs)

	// aliases
	funcs["q"] = task.TaskFuncs["shellQuote"]
	funcs["FromSlash"] = task.TaskFuncs["fromSlash"]
	funcs["ToSlash"] = task.TaskFuncs["toSlash"]
	funcs["ExeExt"] = task.TaskFuncs["exeExt"]
}

// Cache is a help struct that allow us to call "replaceX" funcs multiple
// times, without having to check for error each time. The first error that
// happen will be assigned to r.err, and consecutive calls to funcs will just
// return the zero value. A Cache must not be used concurrently.
type Cache struct {
	Vars *ast.Vars
	// LoadValues, when set, supplies the template values instead of Vars.
	// It is called lazily and again after ResetCache.
	LoadValues func() map[string]any
	// Namespaced, when set, resolves namespaced var references on demand.
	Namespaced NamespacedResolver

	cacheMap map[string]any
	err      error
}

func (r *Cache) ResetCache() {
	r.cacheMap = nil
}

func (r *Cache) values() map[string]any {
	if r.cacheMap == nil {
		if r.LoadValues != nil {
			r.cacheMap = r.LoadValues()
		} else {
			r.cacheMap = r.Vars.ToCacheMap()
		}
	}
	return r.cacheMap
}

// SetVar updates the cache's variable map in place, mirroring ast.Vars.ToCacheMap's
// per-entry rules, so that a newly resolved var is visible to later template
// lookups without forcing a full ast.Vars -> map rebuild. It is a no-op until
// the cache map has been lazily built by a prior lookup.
func (r *Cache) SetVar(key string, v ast.Var) {
	if r.cacheMap == nil {
		return
	}
	if v.Sh != nil && *v.Sh != "" {
		return
	}
	if v.Live != nil {
		r.cacheMap[key] = v.Live
	} else {
		r.cacheMap[key] = v.Value
	}
}

func (r *Cache) Err() error {
	return r.err
}

func ResolveRef(ref string, cache *Cache) any {
	if cache.err != nil {
		return nil
	}

	cache.values()

	if ref == "." {
		return cache.cacheMap
	}

	// Variable to intercept and store the actual typed value
	var resolvedValue any

	// The "resolve" function captures the argument and returns an empty string
	// so it doesn't mess up standard template execution outputs.
	resolve := func(v any) string {
		resolvedValue = v
		return ""
	}

	// Wrap the user's reference inside our interceptor function: {{resolve (ref)}}
	tmplString := fmt.Sprintf("{{resolve (%s)}}", ref)

	// Register the global funcs first, then layer the single-entry closure map
	// on top; this avoids copying the whole global funcs map into a throwaway
	// map on every call.
	t, err := template.New("resolver").Funcs(funcs).Funcs(template.FuncMap{"resolve": resolve}).Parse(tmplString)
	if err != nil {
		cache.err = err
		return nil
	}

	// Execute the template into a discard buffer.
	// This forces the template to evaluate, triggers our function, and populates resolvedValue.
	buf := bufPool.Get().(*bytes.Buffer)
	buf.Reset()
	defer bufPool.Put(buf)
	err = t.Execute(buf, cache.cacheMap)
	if err != nil {
		cache.err = err
		return nil
	}

	return resolvedValue
}

func resolveDirectLookup(text string, cache *Cache) any {
	// If there is already an error, do nothing
	if cache.err != nil {
		return nil
	}

	// Initialize the cache map if it's not already initialized
	cache.values()

	// Lookup should be in the form '{{.LOOKUP}}'.
	// Captures everything inside the brackets so we can rewrite it.
	match := lookupRe.FindStringSubmatch(text)
	if len(match) != 2 {
		return text
	}
	innerRef := match[1]

	// Variable to intercept and store the actual typed value
	var resolvedValue any

	resolve := func(v any) string {
		resolvedValue = v
		return ""
	}

	// Wrap the inner expression: {{resolve (.LOOKUP)}}
	tmplString := fmt.Sprintf("{{resolve (%s)}}", innerRef)

	// Register the global funcs first, then layer the single-entry closure map
	// on top; this avoids copying the whole global funcs map into a throwaway
	// map on every call.
	t, err := template.New("resolver").Funcs(funcs).Funcs(template.FuncMap{"resolve": resolve}).Parse(tmplString)
	if err != nil {
		cache.err = err
		return nil
	}

	// Execute the template to trigger the function evaluation
	buf := bufPool.Get().(*bytes.Buffer)
	buf.Reset()
	defer bufPool.Put(buf)
	err = t.Execute(buf, cache.cacheMap)
	if err != nil {
		cache.err = err
		return nil
	}

	return resolvedValue
}

func Replace[T any](v T, cache *Cache) T {
	return ReplaceWithExtra(v, cache, nil)
}

func ReplaceWithExtra[T any](v T, cache *Cache, extra map[string]any) T {
	// If there is already an error, do nothing
	if cache.err != nil {
		return v
	}

	// Optimization: If it's a plain string with no templates, exit immediately.
	// No map initialization, no deepcopy traversal overhead.
	if s, ok := any(v).(string); ok {
		if !strings.Contains(s, "{{") {
			return v
		}
	}

	// DEFERRED INITIALIZATION STATE:
	// We do NOT call ToCacheMap or maps.Clone here. We wait until we are certain
	// that a template string actually exists deeper within the structure.
	var data map[string]any
	var initialized bool

	// Traverse structural or complex types (like slices, structs, pointers)
	copy, err := deepcopy.TraverseStringsFunc(v, func(str string) (string, error) {
		// If an individual string inside the structure isn't a template, skip it.
		// This keeps static, structural strings completely allocation-free!
		if !strings.Contains(str, "{{") {
			return str, nil
		}

		// LAZY ON-DEMAND INITIALIZATION:
		// Triggered only on the very first text fragment that needs rendering.
		if !initialized {
			if len(extra) > 0 {
				data = maps.Clone(cache.values())
				maps.Copy(data, extra)
			} else {
				data = cache.values()
			}
			initialized = true
		}

		str, execData, err := withNamespaced(str, data, cache.Namespaced)
		if err != nil {
			return str, err
		}
		tpl, err := parseTemplate(str)
		if err != nil {
			return str, err
		}

		buf := bufPool.Get().(*bytes.Buffer)
		buf.Reset()
		defer bufPool.Put(buf)

		if err := tpl.Execute(buf, execData); err != nil {
			return str, err
		}
		return strings.ReplaceAll(buf.String(), "<no value>", ""), nil
	})

	if err != nil {
		cache.err = err
		return v
	}

	return copy
}

func ReplaceGlobs(globs []*ast.Glob, cache *Cache) []*ast.Glob {
	if cache.err != nil || len(globs) == 0 {
		return nil
	}

	// Optimize baseline memory layout: allocate matching capacity to prevent resize loops
	result := make([]*ast.Glob, 0, len(globs))

	for _, g := range globs {
		if cache.err != nil {
			return nil
		}

		_glob := resolveDirectLookup(g.Glob, cache)
		switch glob := _glob.(type) {
		case string:
			// If resolveDirectLookup didn't modify it, check if it contains a template
			// or simply forward it to the JSON interpreter directly.
			if strings.Contains(glob, "{{") {
				glob = Replace(glob, cache)
			}

			var jv any
			if err := json.Unmarshal([]byte(glob), &jv); err == nil {
				switch val := jv.(type) {
				case []any:
					for _, v := range val {
						if s, ok := v.(string); ok {
							result = append(result, &ast.Glob{
								Glob:   s,
								Negate: g.Negate,
							})
						}
					}
				case string:
					result = append(result, &ast.Glob{
						Glob:   val,
						Negate: g.Negate,
					})
				}
			} else {
				result = append(result, &ast.Glob{
					Glob:   glob,
					Negate: g.Negate,
				})
			}

		case []any:
			for _, v := range glob {
				if s, ok := v.(string); ok {
					result = append(result, &ast.Glob{
						Glob:   Replace(s, cache),
						Negate: g.Negate,
					})
				}
			}

		default:
			// Defensive typing: safely evaluate type conversions instead of direct panicking assertions
			if str, ok := glob.(string); ok {
				result = append(result, &ast.Glob{
					Glob:   Replace(str, cache),
					Negate: g.Negate,
				})
			} else {
				// Fallback string conversion for primitive values (int, bool)
				result = append(result, &ast.Glob{
					Glob:   Replace(fmt.Sprint(glob), cache),
					Negate: g.Negate,
				})
			}
		}
	}
	return result
}

func ReplaceVar(v ast.Var, cache *Cache) ast.Var {
	return ReplaceVarWithExtra(v, cache, nil)
}

func ReplaceVarWithExtra(v ast.Var, cache *Cache, extra map[string]any) ast.Var {
	if v.Ref != "" {
		return ast.Var{Value: ResolveRef(v.Ref, cache)}
	}
	return ast.Var{
		Value: ReplaceWithExtra(v.Value, cache, extra),
		Sh:    ReplaceWithExtra(v.Sh, cache, extra),
		Live:  v.Live,
		Ref:   v.Ref,
		Dir:   v.Dir,
	}
}

func ReplaceVars(vars *ast.Vars, cache *Cache) *ast.Vars {
	return ReplaceVarsWithExtra(vars, cache, nil)
}

func ReplaceVarsWithExtra(vars *ast.Vars, cache *Cache, extra map[string]any) *ast.Vars {
	if cache.err != nil || vars.Len() == 0 {
		return nil
	}

	newVars := ast.NewVarsWithCapacity(vars.Len())
	for k, v := range vars.All() {
		newVars.Set(k, ReplaceVarWithExtra(v, cache, extra))
	}

	return newVars
}
