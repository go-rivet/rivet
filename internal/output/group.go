package output

import (
	"bytes"
	"fmt"
	"io"
	"strings"
	"sync"

	"github.com/go-rivet/rivet/internal/templater"
)

type Group struct {
	Begin, End string
	ErrorOnly  bool
}

func (g Group) WrapWriter(stdOut, _ io.Writer, _ string, newCache CacheFunc) (io.Writer, io.Writer, CloseFunc, error) {
	gw := &groupWriter{writer: stdOut}
	begin, end := g.Begin, g.End
	if strings.Contains(g.Begin, "{{") || strings.Contains(g.End, "{{") {
		if newCache == nil {
			return nil, nil, nil, fmt.Errorf("task: output group templates require a templater")
		}
		cache, err := newCache()
		if err != nil {
			return nil, nil, nil, err
		}
		if cache == nil {
			return nil, nil, nil, fmt.Errorf("task: output group templater is nil")
		}
		begin = templater.Replace(begin, cache)
		end = templater.Replace(end, cache)
		if err := cache.Err(); err != nil {
			return nil, nil, nil, fmt.Errorf("task: unable to render output group: %w", err)
		}
	}
	if g.Begin != "" {
		gw.begin = begin + "\n"
	}
	if g.End != "" {
		gw.end = end + "\n"
	}
	return gw, gw, func(err error) error {
		if g.ErrorOnly && err == nil {
			return nil
		}
		return gw.close()
	}, nil
}

type groupWriter struct {
	writer     io.Writer
	buff       bytes.Buffer
	begin, end string
	mu         sync.Mutex
}

func (gw *groupWriter) Write(p []byte) (int, error) {
	gw.mu.Lock()
	defer gw.mu.Unlock()
	return gw.buff.Write(p)
}

func (gw *groupWriter) close() error {
	gw.mu.Lock()
	defer gw.mu.Unlock()

	switch {
	case gw.buff.Len() == 0:
		return nil
	case gw.begin == "" && gw.end == "":
		_, err := io.Copy(gw.writer, &gw.buff)
		return err
	default:
		_, err := io.Copy(gw.writer, gw.combinedBuff())
		return err
	}
}

func (gw *groupWriter) combinedBuff() io.Reader {
	var b bytes.Buffer
	_, _ = b.WriteString(gw.begin)
	_, _ = io.Copy(&b, &gw.buff)
	_, _ = b.WriteString(gw.end)
	return &b
}
