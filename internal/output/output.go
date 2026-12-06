package output

import (
	"fmt"
	"io"

	"github.com/go-rivet/rivet/internal/templater"
	"github.com/go-rivet/rivet/pkg/rivet/taskfile/ast"
)

type Output interface {
	WrapWriter(stdOut, stdErr io.Writer, prefix string, newCache CacheFunc) (io.Writer, io.Writer, CloseFunc, error)
}

// CacheFunc creates a template cache when an output wrapper needs one.
type CacheFunc func() (*templater.Cache, error)

type CloseFunc func(err error) error

// Build the Output for the requested ast.Output.
func BuildFor(o *ast.Output) (Output, error) {
	// if rlog.Outf(ctx, rlog.IsStructured() {
	// 	// Capture stdout/stderr for structured logging.
	// 	return Logger{}, nil
	// }
	// FIXME: capture for structured logging
	switch o.Name {
	case "interleaved", "":
		if err := checkOutputGroupUnset(o); err != nil {
			return nil, err
		}
		return NewInterleaved(), nil
	case "passthrough":
		if err := checkOutputGroupUnset(o); err != nil {
			return nil, err
		}
		return Passthrough{}, nil
	case "group":
		return Group{
			Begin:     o.Group.Begin,
			End:       o.Group.End,
			ErrorOnly: o.Group.ErrorOnly,
		}, nil
	case "prefixed":
		if err := checkOutputGroupUnset(o); err != nil {
			return nil, err
		}
		return NewPrefixed(), nil
	default:
		return nil, fmt.Errorf(`task: output style %q not recognized`, o.Name)
	}
}

func checkOutputGroupUnset(o *ast.Output) error {
	if o.Group.IsSet() {
		return fmt.Errorf("task: output style %q does not support the group begin/end parameter", o.Name)
	}
	return nil
}
