package rivet

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/go-rivet/rivet/internal/env"
	"github.com/go-rivet/rivet/internal/execext"
	"github.com/go-rivet/rivet/internal/filepathext"
	"github.com/go-rivet/rivet/internal/fsext"
	"github.com/go-rivet/rivet/internal/output"
	"github.com/go-rivet/rivet/internal/prompt"
	"github.com/go-rivet/rivet/internal/stringutil"
	"github.com/go-rivet/rivet/pkg/rivet/errors"
	"github.com/go-rivet/rivet/pkg/rivet/namespace"
	"github.com/go-rivet/rivet/pkg/rivet/taskfile"
	"github.com/go-rivet/rivet/pkg/rivet/taskfile/ast"
	"github.com/go-rivet/rivet/pkg/rlog"
)

func (e *Executor) Setup(ctx context.Context) error {
	e.ctx = ctx

	node, documents, err := e.getRootNode(false)
	if err != nil {
		return err
	}

	if err := e.setupTempDir(); err != nil {
		return err
	}
	if err := e.readRootTaskfile(node, documents); err != nil {
		return err
	}
	e.setupStdFiles()
	if err := e.setupOutput(); err != nil {
		return err
	}
	if e.UserWorkingDir == "" {
		e.UserWorkingDir, err = os.Getwd()
		if err != nil {
			return err
		}
	}
	if _, err := e.v42Env(); err != nil {
		return err
	}
	e.setupDefaults()
	e.setupConcurrencyState()
	return nil
}

// FindRoot locates the root Taskfile without setting up the executor.
func (e *Executor) FindRoot(ctx context.Context) (taskfile.Node, error) {
	e.ctx = ctx
	node, _, err := e.getRootNode(true)
	return node, err
}

func (e *Executor) getRootNode(locateOnly bool) (taskfile.Node, []*ast.Taskfile, error) {
	node, err := taskfile.NewRootNode(e.Entrypoint, e.Dir, e.Insecure, e.Timeout,
		taskfile.WithCACert(e.CACert),
		taskfile.WithCert(e.Cert),
		taskfile.WithCertKey(e.CertKey),
	)
	var taskNotFoundError errors.TaskfileNotFoundError
	if errors.As(err, &taskNotFoundError) {
		taskNotFoundError.AskInit = true
		return nil, nil, taskNotFoundError
	}
	if err != nil {
		return nil, nil, err
	}
	var documents []*ast.Taskfile
	if e.Entrypoint == "" {
		node, documents = e.findV42RootNode(node, locateOnly)
	}
	e.RootDir = node.Dir()
	if len(e.Dir) == 0 {
		// Only set the executor dir if it was not already set.
		e.Dir = node.Dir()
	}
	e.Entrypoint = node.Location()
	return node, documents, nil
}

// findV42RootNode walks up from the working directory and returns the first
// version 42 Taskfile with a document that has no namespace, skipping nearer
// Taskfiles that only declare namespaces. If none is found, found is returned.
// Successfully read documents for the selected node are returned for reuse.
func (e *Executor) findV42RootNode(found taskfile.Node, locateOnly bool) (taskfile.Node, []*ast.Taskfile) {
	if _, ok := found.(*taskfile.FileNode); !ok {
		return found, nil
	}
	paths, _ := fsext.SearchAll("", e.Dir, taskfile.DefaultTaskfiles)
	ctx, cf := context.WithTimeout(e.ctx, e.Timeout)
	defer cf()
	reader := e.newTaskfileReader(ctx)
	var foundDocuments []*ast.Taskfile
	for _, path := range paths {
		candidate, err := taskfile.NewFileNode(path, "")
		if err != nil {
			continue
		}
		var documents []*ast.Taskfile
		if locateOnly {
			documents, err = reader.ReadFileDocuments(ctx, candidate)
		} else {
			documents, err = reader.ReadDocuments(ctx, candidate)
		}
		if err != nil {
			continue
		}
		if candidate.Location() == found.Location() {
			foundDocuments = documents
		}
		if root, _ := taskfile.SplitRoot(documents); root != nil && root.Version.Equal(ast.V42) {
			return candidate, documents
		}
	}
	return found, foundDocuments
}

func (e *Executor) readRootTaskfile(node taskfile.Node, documents []*ast.Taskfile) error {
	ctx, cf := context.WithTimeout(e.ctx, e.Timeout)
	defer cf()

	reader := e.newTaskfileReader(ctx)
	if documents == nil {
		var err error
		documents, err = reader.ReadDocuments(ctx, node)
		if err != nil {
			if errors.Is(err, context.DeadlineExceeded) {
				return &errors.TaskfileNetworkTimeoutError{URI: node.Location(), Timeout: e.Timeout}
			}
			return err
		}
	}
	rootTaskfile, others := taskfile.SplitRoot(documents)
	if rootTaskfile == nil {
		// A file with only namespaced documents is still a valid root.
		rootTaskfile, others = documents[0], documents[1:]
	}
	namespace.QualifyTaskNames(rootTaskfile)
	var err error
	e.TaskfileDAG, err = namespace.NewDAG(rootTaskfile)
	if err != nil {
		return err
	}
	e.Taskfile = rootTaskfile
	for _, document := range others {
		if err := e.TaskfileDAG.AddDocument(document, rootTaskfile); err != nil {
			return err
		}
	}
	return e.TaskfileDAG.Discover(ctx, reader, e.RootDir, e.Entrypoint, e.Taskfile)
}

func (e *Executor) newTaskfileReader(ctx context.Context) *taskfile.Reader {
	debugFunc := func(s string) {
		rlog.Debug(ctx, s)
	}
	promptFunc := func(s string) error {
		return prompt.Prompt(ctx, s, "n", false, true, "y", "yes")
	}
	return taskfile.NewReader(
		taskfile.WithInsecure(e.Insecure),
		taskfile.WithDownload(e.Download),
		taskfile.WithOffline(e.Offline),
		taskfile.WithTrustedHosts(e.TrustedHosts),
		taskfile.WithTempDir(e.TempDir.Remote),
		taskfile.WithCacheExpiryDuration(e.CacheExpiryDuration),
		taskfile.WithReaderCACert(e.CACert),
		taskfile.WithReaderCert(e.Cert),
		taskfile.WithReaderCertKey(e.CertKey),
		taskfile.WithDebugFunc(debugFunc),
		taskfile.WithPromptFunc(promptFunc),
	)
}

func (e *Executor) setupFuzzyModel() {
	if e.Taskfile == nil {
		return
	}

	model := stringutil.NewModel()

	var words []string
	for name, task := range e.Taskfile.Tasks.All(nil) {
		if task.Internal {
			continue
		}
		words = append(words, name)
		words = slices.Concat(words, task.Aliases)
	}

	model.Train(words)
	e.fuzzyModel = model
}

func (e *Executor) setupTempDir() error {
	if e.TempDir != (TempDir{}) {
		return nil
	}

	tempDir := env.GetTaskEnv("TEMP_DIR")
	if tempDir == "" {
		e.TempDir = TempDir{
			Remote:      filepathext.SmartJoin(e.Dir, ".task"),
			Fingerprint: filepathext.SmartJoin(e.Dir, ".task"),
		}
	} else if filepath.IsAbs(tempDir) || strings.HasPrefix(tempDir, "~") {
		tempDir, err := execext.ExpandLiteral(tempDir)
		if err != nil {
			return err
		}
		projectDir, _ := filepath.Abs(e.Dir)
		projectName := filepath.Base(projectDir)
		e.TempDir = TempDir{
			Remote:      tempDir,
			Fingerprint: filepathext.SmartJoin(tempDir, projectName),
		}

	} else {
		e.TempDir = TempDir{
			Remote:      filepathext.SmartJoin(e.Dir, tempDir),
			Fingerprint: filepathext.SmartJoin(e.Dir, tempDir),
		}
	}

	// RemoteCacheDir from env can override the remote cache directory
	if e.RemoteCacheDir != "" {
		if filepath.IsAbs(e.RemoteCacheDir) || strings.HasPrefix(e.RemoteCacheDir, "~") {
			remoteCacheDir, err := execext.ExpandLiteral(e.RemoteCacheDir)
			if err != nil {
				return err
			}
			e.TempDir.Remote = remoteCacheDir
		} else {
			e.TempDir.Remote = filepathext.SmartJoin(e.Dir, e.RemoteCacheDir)
		}
	}

	return nil
}

func (e *Executor) setupStdFiles() {
	if e.Stdin == nil {
		e.Stdin = os.Stdin
	}
	if e.Stdout == nil {
		e.Stdout = os.Stdout
	}
	if e.Stderr == nil {
		e.Stderr = os.Stderr
	}
}

func (e *Executor) setupOutput() error {
	if !e.OutputStyle.IsSet() {
		e.OutputStyle = e.Taskfile.Output
	}

	var err error
	e.Output, err = output.BuildFor(&e.OutputStyle)
	return err
}

func (e *Executor) setupDefaults() {
	if e.Taskfile.Run == "" {
		e.Taskfile.Run = "always"
	}
}

func (e *Executor) setupConcurrencyState() {
	numTasks := e.Taskfile.Tasks.Len()
	e.executionHashes = make(map[string]context.Context, numTasks)
	e.taskCallCount = make(map[string]*int32, numTasks)
	e.mkdirMutexMap = make(map[string]*sync.Mutex, numTasks)

	countersPool := make([]int32, numTasks)
	mutexesPool := make([]sync.Mutex, numTasks)
	idx := 0
	for k := range e.Taskfile.Tasks.Keys(nil) {
		e.taskCallCount[k] = &countersPool[idx]
		e.mkdirMutexMap[k] = &mutexesPool[idx]
		idx++
	}

	if e.Concurrency > 0 {
		e.concurrencySemaphore = make(chan struct{}, e.Concurrency)
	}
}
