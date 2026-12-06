package output

import (
	"bytes"
	"io"
)

type Logger struct{}

func (l Logger) WrapWriter(stdOut, stdErr io.Writer, _ string, _ CacheFunc) (io.Writer, io.Writer, CloseFunc, error) {
	lwOut := &LoggerWriter{writer: stdOut}
	lwErr := &LoggerWriter{writer: stdErr}
	return lwOut, lwErr, func(error) error { return nil }, nil
}

type LoggerWriter struct {
	writer io.Writer
	Buffer bytes.Buffer
}

func (lw *LoggerWriter) Write(p []byte) (int, error) {
	return lw.Buffer.Write(p)
}
