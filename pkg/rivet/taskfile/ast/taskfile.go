package ast

import (
	"time"

	"github.com/Masterminds/semver/v3"
	"go.yaml.in/yaml/v3"

	"github.com/go-rivet/rivet/pkg/rivet/errors"
)

// NamespaceSeparator contains the character that separates namespaces
const NamespaceSeparator = ":"

var V42 = semver.MustParse("42")

// Taskfile is the abstract syntax tree for a Taskfile
type Taskfile struct {
	Location  string
	Version   *semver.Version
	Namespace string
	Output    Output
	Includes  *Includes
	Set       []string
	Shopt     []string
	Vars      *Vars
	Tasks     *Tasks
	Dotenv    []string
	Run       string
	Interval  time.Duration
}

func (tf *Taskfile) UnmarshalYAML(node *yaml.Node) error {
	switch node.Kind {
	case yaml.MappingNode:
		var taskfile struct {
			Version   *semver.Version
			Namespace string
			Ext       yaml.Node
			Output    Output
			Includes  *Includes
			Set       []string
			Shopt     []string
			Vars      *Vars
			Tasks     *Tasks
			Dotenv    []string
			Run       string
			Interval  time.Duration
		}
		if err := node.Decode(&taskfile); err != nil {
			return errors.NewTaskfileDecodeError(err, node)
		}
		tf.Version = taskfile.Version
		tf.Namespace = taskfile.Namespace
		tf.Output = taskfile.Output
		tf.Includes = taskfile.Includes
		tf.Set = taskfile.Set
		tf.Shopt = taskfile.Shopt
		tf.Vars = taskfile.Vars
		tf.Tasks = taskfile.Tasks
		tf.Dotenv = taskfile.Dotenv
		tf.Run = taskfile.Run
		tf.Interval = taskfile.Interval
		if tf.Includes == nil {
			tf.Includes = NewIncludes()
		}
		if tf.Vars == nil {
			tf.Vars = NewVars()
		}
		if tf.Tasks == nil {
			tf.Tasks = NewTasks()
		}
		return nil
	}

	return errors.NewTaskfileDecodeError(nil, node).WithTypeMessage("taskfile")
}
