package taskfile

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/url"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/Masterminds/semver/v3"
	"go.yaml.in/yaml/v3"

	"github.com/go-rivet/rivet/internal/filepathext"
	"github.com/go-rivet/rivet/pkg/rivet/errors"
	"github.com/go-rivet/rivet/pkg/rivet/taskfile/ast"
)

const (
	taskfileUntrustedPrompt = `The task you are attempting to run depends on the remote Taskfile at %q.
--- Make sure you trust the source of this Taskfile before continuing ---
Continue?`
	taskfileChangedPrompt = `The Taskfile at %q has changed since you last used it!
--- Make sure you trust the source of this Taskfile before continuing ---
Continue?`
)

type (
	// DebugFunc is a function that can be called to log debug messages.
	DebugFunc func(string)
	// PromptFunc is a function that can be called to prompt the user for input.
	PromptFunc func(string) error
	// A ReaderOption is any type that can apply a configuration to a [Reader].
	ReaderOption interface {
		ApplyToReader(*Reader)
	}
	// A Reader reads Taskfiles from a given [Node].
	Reader struct {
		insecure            bool
		download            bool
		offline             bool
		trustedHosts        []string
		tempDir             string
		cacheExpiryDuration time.Duration
		caCert              string
		cert                string
		certKey             string
		debugFunc           DebugFunc
		promptFunc          PromptFunc
		promptMutex         sync.Mutex
	}
)

// NewReader constructs a new Taskfile [Reader] using the given Node and
// options.
func NewReader(opts ...ReaderOption) *Reader {
	r := &Reader{
		insecure:            false,
		download:            false,
		offline:             false,
		trustedHosts:        nil,
		tempDir:             os.TempDir(),
		cacheExpiryDuration: 0,
		debugFunc:           nil,
		promptFunc:          nil,
		promptMutex:         sync.Mutex{},
	}
	r.Options(opts...)
	return r
}

// Options loops through the given [ReaderOption] functions and applies them to
// the [Reader].
func (r *Reader) Options(opts ...ReaderOption) {
	for _, opt := range opts {
		opt.ApplyToReader(r)
	}
}

// WithInsecure allows the [Reader] to make insecure connections when reading
// remote taskfiles. By default, insecure connections are rejected.
func WithInsecure(insecure bool) ReaderOption {
	return &insecureOption{insecure: insecure}
}

type insecureOption struct {
	insecure bool
}

func (o *insecureOption) ApplyToReader(r *Reader) {
	r.insecure = o.insecure
}

// WithDownload forces the [Reader] to download a fresh copy of the taskfile
// from the remote source.
func WithDownload(download bool) ReaderOption {
	return &downloadOption{download: download}
}

type downloadOption struct {
	download bool
}

func (o *downloadOption) ApplyToReader(r *Reader) {
	r.download = o.download
}

// WithOffline stops the [Reader] from being able to make network connections.
// It will still be able to read local files and cached copies of remote files.
func WithOffline(offline bool) ReaderOption {
	return &offlineOption{offline: offline}
}

type offlineOption struct {
	offline bool
}

func (o *offlineOption) ApplyToReader(r *Reader) {
	r.offline = o.offline
}

// WithTrustedHosts configures the [Reader] with a list of trusted hosts for remote
// Taskfiles. Hosts in this list will not prompt for user confirmation.
func WithTrustedHosts(trustedHosts []string) ReaderOption {
	return &trustedHostsOption{trustedHosts: trustedHosts}
}

type trustedHostsOption struct {
	trustedHosts []string
}

func (o *trustedHostsOption) ApplyToReader(r *Reader) {
	r.trustedHosts = o.trustedHosts
}

// WithTempDir sets the temporary directory that will be used by the [Reader].
// By default, the reader uses [os.TempDir].
func WithTempDir(tempDir string) ReaderOption {
	return &tempDirOption{tempDir: tempDir}
}

type tempDirOption struct {
	tempDir string
}

func (o *tempDirOption) ApplyToReader(r *Reader) {
	r.tempDir = o.tempDir
}

// WithCacheExpiryDuration sets the duration after which the cache is considered
// expired. By default, the cache is considered expired after 24 hours.
func WithCacheExpiryDuration(duration time.Duration) ReaderOption {
	return &cacheExpiryDurationOption{duration: duration}
}

type cacheExpiryDurationOption struct {
	duration time.Duration
}

func (o *cacheExpiryDurationOption) ApplyToReader(r *Reader) {
	r.cacheExpiryDuration = o.duration
}

// WithDebugFunc sets the debug function to be used by the [Reader]. If set,
// this function will be called with debug messages. This can be useful if the
// caller wants to log debug messages from the [Reader]. By default, no debug
// function is set and the logs are not written.
func WithDebugFunc(debugFunc DebugFunc) ReaderOption {
	return &debugFuncOption{debugFunc: debugFunc}
}

type debugFuncOption struct {
	debugFunc DebugFunc
}

func (o *debugFuncOption) ApplyToReader(r *Reader) {
	r.debugFunc = o.debugFunc
}

// WithPromptFunc sets the prompt function to be used by the [Reader]. If set,
// this function will be called with prompt messages. The function should
// optionally log the message to the user and return nil if the prompt is
// accepted and the execution should continue. Otherwise, it should return an
// error which describes why the prompt was rejected. This can then be caught
// and used later when calling the [Reader.Read] method. By default, no prompt
// function is set and all prompts are automatically accepted.
func WithPromptFunc(promptFunc PromptFunc) ReaderOption {
	return &promptFuncOption{promptFunc: promptFunc}
}

type promptFuncOption struct {
	promptFunc PromptFunc
}

func (o *promptFuncOption) ApplyToReader(r *Reader) {
	r.promptFunc = o.promptFunc
}

// WithReaderCACert sets the path to a custom CA certificate for TLS connections.
func WithReaderCACert(caCert string) ReaderOption {
	return &readerCACertOption{caCert: caCert}
}

type readerCACertOption struct {
	caCert string
}

func (o *readerCACertOption) ApplyToReader(r *Reader) {
	r.caCert = o.caCert
}

// WithReaderCert sets the path to a client certificate for TLS connections.
func WithReaderCert(cert string) ReaderOption {
	return &readerCertOption{cert: cert}
}

type readerCertOption struct {
	cert string
}

func (o *readerCertOption) ApplyToReader(r *Reader) {
	r.cert = o.cert
}

// WithReaderCertKey sets the path to a client certificate key for TLS connections.
func WithReaderCertKey(certKey string) ReaderOption {
	return &readerCertKeyOption{certKey: certKey}
}

type readerCertKeyOption struct {
	certKey string
}

func (o *readerCertKeyOption) ApplyToReader(r *Reader) {
	r.certKey = o.certKey
}

// ReadRoot reads and parses node without following its includes.
func (r *Reader) ReadRoot(ctx context.Context, node Node) (*ast.Taskfile, error) {
	defer func() {
		_ = CleanGitCache()
	}()
	return r.readNode(ctx, node)
}

// ReadDocuments reads node without following its includes and returns one
// Taskfile per YAML document. The first is the node's primary Taskfile.
func (r *Reader) ReadDocuments(ctx context.Context, node Node) ([]*ast.Taskfile, error) {
	defer func() {
		_ = CleanGitCache()
	}()
	return r.readDocuments(ctx, node)
}

// ReadFileDocuments reads a local Taskfile without cleaning the Git cache.
func (r *Reader) ReadFileDocuments(ctx context.Context, node *FileNode) ([]*ast.Taskfile, error) {
	return r.readDocuments(ctx, node)
}

func (r *Reader) debugf(format string, a ...any) {
	if r.debugFunc != nil {
		r.debugFunc(fmt.Sprintf(format, a...))
	}
}

func (r *Reader) promptf(format string, a ...any) error {
	if r.promptFunc != nil {
		return r.promptFunc(fmt.Sprintf(format, a...))
	}
	return nil
}

// isTrusted checks if a URI's host matches any of the trusted hosts patterns.
func (r *Reader) isTrusted(uri string) bool {
	if len(r.trustedHosts) == 0 {
		return false
	}

	// Parse the URI to extract the host
	parsedURL, err := url.Parse(uri)
	if err != nil {
		return false
	}
	host := parsedURL.Host

	// Check against each trusted pattern (exact match including port if provided)
	return slices.Contains(r.trustedHosts, host)
}

func (r *Reader) readNode(ctx context.Context, node Node) (*ast.Taskfile, error) {
	tfs, err := r.readDocuments(ctx, node)
	if err != nil {
		return nil, err
	}
	if root, _ := SplitRoot(tfs); root != nil {
		return root, nil
	}
	return tfs[0], nil
}

// SplitRoot separates the root Taskfile from the namespaced documents read
// from one file. The root is the first document that declares no namespace;
// any later documents without a namespace are discarded. The root is nil when
// the file has no such document, in which case no documents are returned: a
// namespaced document is only loaded when a root is identified.
func SplitRoot(tfs []*ast.Taskfile) (*ast.Taskfile, []*ast.Taskfile) {
	var root *ast.Taskfile
	var namespaced []*ast.Taskfile
	for _, tf := range tfs {
		switch {
		case tf.Namespace != "":
			namespaced = append(namespaced, tf)
		case root == nil:
			root = tf
		}
	}
	if root == nil {
		return nil, nil
	}
	return root, namespaced
}

// readDocuments reads node and returns one Taskfile per YAML document. Every
// document must be a version 42 Taskfile.
func (r *Reader) readDocuments(ctx context.Context, node Node) ([]*ast.Taskfile, error) {
	b, err := r.readNodeContent(ctx, node)
	if err != nil {
		return nil, err
	}

	documents, err := decodeDocuments(b)
	if err != nil {
		return nil, r.taskfileDecodeError(err, node, b)
	}
	if len(documents) == 0 {
		return nil, &errors.TaskfileVersionCheckError{URI: node.Location()}
	}

	taskfiles := make([]*ast.Taskfile, 0, len(documents))
	for _, doc := range documents {
		version, err := taskfileSchemaVersion(doc)
		if err != nil {
			return nil, r.taskfileDecodeError(errors.NewTaskfileDecodeError(err, doc), node, b)
		}
		if version == nil {
			return nil, &errors.TaskfileVersionCheckError{URI: node.Location()}
		}
		if !version.Equal(ast.V42) {
			return nil, &errors.TaskfileVersionCheckError{
				URI:           node.Location(),
				SchemaVersion: version,
				Message:       "is not supported. Please use v42",
			}
		}

		tf, err := ast.Parse(doc)
		if err != nil {
			return nil, r.taskfileDecodeError(err, node, b)
		}

		// Set the taskfile/task's locations
		tf.Location = node.Location()
		for task := range tf.Tasks.Values(nil) {
			// If the task is not defined, create a new one
			if task == nil {
				task = &ast.Task{}
			}
			// Set the location of the taskfile for each task
			if task.Location.Taskfile == "" {
				task.Location.Taskfile = tf.Location
			}
		}
		taskfiles = append(taskfiles, tf)
	}

	return taskfiles, nil
}

// decodeDocuments decodes every YAML document in b. Documents decoded before an
// error are still returned.
func decodeDocuments(b []byte) ([]*yaml.Node, error) {
	decoder := yaml.NewDecoder(bytes.NewReader(b))
	var documents []*yaml.Node
	for {
		var document yaml.Node
		err := decoder.Decode(&document)
		if err == io.EOF {
			return documents, nil
		}
		if err != nil {
			return documents, err
		}
		documents = append(documents, &document)
	}
}

func (r *Reader) taskfileDecodeError(err error, node Node, content []byte) error {
	// Decode the taskfile and add the file info to any errors.
	taskfileDecodeErr := &errors.TaskfileDecodeError{}
	if errors.As(err, &taskfileDecodeErr) {
		snippetStr := GenerateSnippet(content, taskfileDecodeErr.Line, 2)
		return taskfileDecodeErr.WithFileInfo(node.Location(), snippetStr)
	}
	return &errors.TaskfileInvalidError{URI: filepathext.TryAbsToRel(node.Location()), Err: err}
}

func taskfileSchemaVersion(node *yaml.Node) (*semver.Version, error) {
	if node.Kind == yaml.DocumentNode && len(node.Content) > 0 {
		node = node.Content[0]
	}
	if node.Kind != yaml.MappingNode {
		return nil, nil
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		keyNode := node.Content[i]
		if keyNode.Value != "version" {
			continue
		}
		var version *semver.Version
		if err := node.Content[i+1].Decode(&version); err != nil {
			return nil, err
		}
		return version, nil
	}
	return nil, nil
}

func (r *Reader) readNodeContent(ctx context.Context, node Node) ([]byte, error) {
	if node, isRemote := node.(RemoteNode); isRemote {
		return r.readRemoteNodeContent(ctx, node)
	}

	// Read the Taskfile
	b, err := node.Read()
	if err != nil {
		return nil, err
	}

	// If the given checksum doesn't match the sum pinned in the Taskfile
	checksum := checksum(b)
	if !node.Verify(checksum) {
		return nil, &errors.TaskfileDoesNotMatchChecksum{
			URI:              node.Location(),
			ExpectedChecksum: node.Checksum(),
			ActualChecksum:   checksum,
		}
	}

	return b, nil
}

func (r *Reader) readRemoteNodeContent(ctx context.Context, node RemoteNode) ([]byte, error) {
	cache := NewCacheNode(node, r.tempDir)
	now := time.Now().UTC()
	timestamp := cache.ReadTimestamp()
	expiry := timestamp.Add(r.cacheExpiryDuration)
	cacheValid := now.Before(expiry)
	var cacheFound bool

	r.debugf("checking cache for %q in %q\n", node.Location(), cache.Location())
	cachedBytes, err := cache.Read()
	switch {
	// If the cache doesn't exist, we need to download the file
	case errors.Is(err, os.ErrNotExist):
		r.debugf("no cache found\n")
		// If we couldn't find a cached copy, and we are offline, we can't do anything
		if r.offline {
			return nil, &errors.TaskfileCacheNotFoundError{
				URI: node.Location(),
			}
		}

	// If the cache is expired
	case !cacheValid:
		r.debugf("cache expired at %s\n", expiry.Format(time.RFC3339))
		cacheFound = true
		// If we can't fetch a fresh copy, we should use the cache anyway
		if r.offline {
			r.debugf("in offline mode, using expired cache\n")
			return cachedBytes, nil
		}

	// Some other error
	case err != nil:
		return nil, err

	// Found valid cache
	default:
		r.debugf("cache found\n")
		// Not being forced to redownload, return cache
		if !r.download {
			return cachedBytes, nil
		}
		cacheFound = true
	}

	// Try to read the remote file
	r.debugf("downloading remote file: %s\n", node.Location())
	downloadedBytes, err := node.ReadContext(ctx)
	if err != nil {
		// If the context timed out or was cancelled, but we found a cached version, use that
		if ctx.Err() != nil && cacheFound {
			if cacheValid {
				r.debugf("failed to fetch remote file: %s: using cache\n", ctx.Err().Error())
			} else {
				r.debugf("failed to fetch remote file: %s: using expired cache\n", ctx.Err().Error())
			}
			return cachedBytes, nil
		}
		return nil, err
	}

	r.debugf("found remote file at %q\n", node.Location())

	// If the given checksum doesn't match the sum pinned in the Taskfile
	checksum := checksum(downloadedBytes)
	if !node.Verify(checksum) {
		return nil, &errors.TaskfileDoesNotMatchChecksum{
			URI:              node.Location(),
			ExpectedChecksum: node.Checksum(),
			ActualChecksum:   checksum,
		}
	}

	// If there is no manual checksum pin, run the automatic checks
	if node.Checksum() == "" {
		// Prompt the user if required (unless host is trusted)
		prompt := cache.ChecksumPrompt(checksum)
		if prompt != "" && !r.isTrusted(node.Location()) {
			if err := func() error {
				r.promptMutex.Lock()
				defer r.promptMutex.Unlock()
				return r.promptf(prompt, node.Location())
			}(); err != nil {
				return nil, &errors.TaskfileNotTrustedError{URI: node.Location()}
			}
		}
	}

	// Store the checksum
	if err := cache.WriteChecksum(checksum); err != nil {
		return nil, err
	}

	// Store the timestamp
	if err := cache.WriteTimestamp(now); err != nil {
		return nil, err
	}

	// Cache the file
	r.debugf("caching %q to %q\n", node.Location(), cache.Location())
	if err = cache.Write(downloadedBytes); err != nil {
		return nil, err
	}

	return downloadedBytes, nil
}
