package output

import (
	"io"
)

type Passthrough struct{}

func (Passthrough) WrapWriter(stdOut, stdErr io.Writer, _ string, _ CacheFunc) (io.Writer, io.Writer, CloseFunc, error) {
	return stdOut, stdErr, func(error) error { return nil }, nil
}
