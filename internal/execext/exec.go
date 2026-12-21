package execext

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"mvdan.cc/sh/moreinterp/coreutils"
	"mvdan.cc/sh/v3/expand"
	"mvdan.cc/sh/v3/interp"
	"mvdan.cc/sh/v3/shell"
	"mvdan.cc/sh/v3/syntax"

	"github.com/go-rivet/rivet/internal/filepathext"
	"github.com/go-rivet/rivet/pkg/rivet/errors"
)

// ErrNilOptions is returned when a nil options is given
var ErrNilOptions = errors.New("execext: nil options given")

// RunCommandOptions is the options for the [RunCommand] func.
type RunCommandOptions struct {
	Command   string
	Dir       string
	Env       []string
	PosixOpts []string
	BashOpts  []string
	Stdin     io.Reader
	Stdout    io.Writer
	Stderr    io.Writer
}

// RunCommand runs a shell command
func RunCommand(ctx context.Context, opts *RunCommandOptions) error {
	if opts == nil {
		return ErrNilOptions
	}

	// Set "-e" or "errexit" by default
	opts.PosixOpts = append(opts.PosixOpts, "e")

	// Format POSIX options into a slice that mvdan/sh understands
	var params []string
	for _, opt := range opts.PosixOpts {
		if len(opt) == 1 {
			params = append(params, fmt.Sprintf("-%s", opt))
		} else {
			params = append(params, "-o")
			params = append(params, opt)
		}
	}

	environ := opts.Env
	if len(environ) == 0 {
		environ = os.Environ()
	}

	r, err := interp.New(
		interp.Params(params...),
		interp.Env(expand.ListEnviron(environ...)),
		interp.ExecHandlers(execHandlers()...),
		interp.OpenHandler(openHandler),
		interp.StdIO(opts.Stdin, opts.Stdout, opts.Stderr),
		dirOption(opts.Dir),
	)
	if err != nil {
		return err
	}

	parser := syntax.NewParser()

	// Run any shopt commands
	if len(opts.BashOpts) > 0 {
		shoptCmdStr := fmt.Sprintf("shopt -s %s", strings.Join(opts.BashOpts, " "))
		shoptCmd, err := parser.Parse(strings.NewReader(shoptCmdStr), "")
		if err != nil {
			return err
		}
		if err := r.Run(ctx, shoptCmd); err != nil {
			return err
		}
	}

	// Run the user-defined command
	p, err := parser.Parse(strings.NewReader(opts.Command), "")
	if err != nil {
		return err
	}
	return r.Run(ctx, p)
}

var escapeReplacer = strings.NewReplacer(
	" ", `\ `,
	"&", `\&`,
	"(", `\(`,
	")", `\)`,
)

// shellSyntax lists the characters that the shell parser treats as syntax.
const shellSyntax = "\\ &()'\"$`;|<>!{}#~\t\n\r"

func newEscaper(chars string) *strings.Replacer {
	var pairs []string
	for _, c := range chars {
		if isGlobSpace(c) {
			// A backslash before a newline is a line continuation, so quote whitespace.
			pairs = append(pairs, string(c), "'"+string(c)+"'")
		} else {
			pairs = append(pairs, string(c), `\`+string(c))
		}
	}
	return strings.NewReplacer(pairs...)
}

var (
	// dirEscaper makes a directory literal, including its glob characters.
	dirEscaper = newEscaper(shellSyntax + "*?[")
	// patternEscaper makes a pattern literal, except for its glob characters.
	patternEscaper = newEscaper(shellSyntax)
)

// GlobPatterns resolves the shell syntax of the glob g (quotes, escapes and
// variables) into literal patterns. Quotes only group text: wildcards in quoted
// text are still wildcards.
func GlobPatterns(g string) ([]string, error) {
	return shell.Fields(PrepareGlob(g), nil)
}

// JoinPattern joins a directory and a pattern from [GlobPatterns] into a string
// for shell parsing in which only the wildcards of the pattern are active.
func JoinPattern(dir, p string) string {
	p = patternEscaper.Replace(p)
	if filepathext.IsAbs(p) || dir == "" {
		return p
	}
	return dirEscaper.Replace(filepath.ToSlash(dir)) + "/" + p
}

// PrepareGlob makes a glob safe for shell parsing: unquoted whitespace is kept
// as part of the pattern and, on Windows, path separators become '/'.
func PrepareGlob(g string) string {
	return prepareGlob(g, filepath.Separator == '\\')
}

// JoinGlob joins a directory and a glob into a string for shell parsing. The
// directory is a literal path, so its shell syntax (e.g. "Program Files (x86)")
// is escaped. The glob is prepared with [PrepareGlob].
func JoinGlob(dir, g string) string {
	g = PrepareGlob(g)
	if filepathext.IsAbs(g) || dir == "" {
		return g
	}
	return dirEscaper.Replace(filepath.ToSlash(dir)) + "/" + g
}

func escape(s string) string {
	s = filepath.ToSlash(s)
	return escapeReplacer.Replace(s)
}

// ExpandLiteral is a wrapper around [expand.Literal]. It will escape the input
// string, expand any shell symbols (such as '~') and resolve any environment
// variables.
func ExpandLiteral(s string) (string, error) {
	if s == "" {
		return "", nil
	}
	p := syntax.NewParser()
	word, err := p.Document(strings.NewReader(s))
	if err != nil {
		return "", err
	}
	cfg := &expand.Config{
		Env:      expand.FuncEnviron(os.Getenv),
		ReadDir2: os.ReadDir,
		GlobStar: true,
	}
	return expand.Literal(cfg, word)
}

// ExpandGlobPatterns applies shell field expansion to the glob g without
// expanding filesystem globs, leaving the resulting patterns for a glob
// matcher. Relative patterns are joined to dir, which is never parsed.
func ExpandGlobPatterns(dir, g string) ([]string, error) {
	fields, err := GlobPatterns(g)
	if err != nil {
		return nil, err
	}
	for i, field := range fields {
		fields[i] = filepath.ToSlash(filepathext.SmartJoin(dir, field))
	}
	return fields, nil
}

func isGlobSpace(c rune) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r'
}

// prepareGlob makes a glob safe for field splitting. Unquoted, unescaped
// whitespace is part of the pattern, so it is quoted; quoted text and escape
// sequences are left alone. With winSep, a backslash is a path separator
// (converted to '/') unless it escapes whitespace.
func prepareGlob(g string, winSep bool) string {
	var b strings.Builder
	var quote rune
	rs := []rune(g)
	for i := 0; i < len(rs); i++ {
		c := rs[i]
		switch {
		case c == '\\' && winSep:
			if quote == 0 && i+1 < len(rs) && isGlobSpace(rs[i+1]) {
				b.WriteRune(c)
				i++
				b.WriteRune(rs[i])
			} else {
				b.WriteByte('/')
			}
		case c == '\\' && quote != '\'':
			b.WriteRune(c)
			if i+1 < len(rs) {
				i++
				b.WriteRune(rs[i])
			}
		case quote != 0:
			if c == quote {
				quote = 0
			}
			b.WriteRune(c)
		case c == '\'' || c == '"':
			quote = c
			b.WriteRune(c)
		case isGlobSpace(c):
			b.WriteString("'" + string(c) + "'")
		default:
			b.WriteRune(c)
		}
	}
	return b.String()
}

// ExpandFields is a wrapper around [expand.Fields]. It will escape the input
// string, expand any shell symbols (such as '~') and resolve any environment
// variables. It also expands brace expressions ({a.b}) and globs (*/**) and
// returns the results as a list of strings.
func ExpandFields(s string) ([]string, error) {
	s = escape(s)
	p := syntax.NewParser()
	var words []*syntax.Word
	for w, err := range p.WordsSeq(strings.NewReader(s)) {
		if err != nil {
			return nil, err
		}
		words = append(words, w)
	}
	cfg := &expand.Config{
		Env:      expand.FuncEnviron(os.Getenv),
		ReadDir2: os.ReadDir,
		GlobStar: true,
		NullGlob: true,
	}
	return expand.Fields(cfg, words...)
}

func execHandlers() (handlers []func(next interp.ExecHandlerFunc) interp.ExecHandlerFunc) {
	if useGoCoreUtils {
		handlers = append(handlers, coreutils.ExecHandler)
	}
	return handlers
}

func openHandler(ctx context.Context, path string, flag int, perm os.FileMode) (io.ReadWriteCloser, error) {
	if path == "/dev/null" {
		return devNull{}, nil
	}
	return interp.DefaultOpenHandler()(ctx, path, flag, perm)
}

func dirOption(path string) interp.RunnerOption {
	return func(r *interp.Runner) error {
		err := interp.Dir(path)(r)
		if err == nil {
			return nil
		}

		// If the specified directory doesn't exist, it will be created later.
		// Therefore, even if `interp.Dir` method returns an error, the
		// directory path should be set only when the directory cannot be found.
		if absPath, _ := filepath.Abs(path); absPath != "" {
			if _, err := os.Stat(absPath); os.IsNotExist(err) {
				r.Dir = absPath
				return nil
			}
		}

		return err
	}
}
