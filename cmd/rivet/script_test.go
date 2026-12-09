// SPDX-FileCopyrightText: 2026 Timothy Rule
// SPDX-License-Identifier: MIT

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/rogpeppe/go-internal/testscript"
)

func TestMain(m *testing.M) {
	testscript.Main(m, map[string]func(){
		"rivet": main,
	})
}

// TestScript runs the end-to-end scripts in each subdirectory of testdata/script
// against the rivet command.
func TestScript(t *testing.T) {
	root := "testdata/script"
	var dirs []string
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.IsDir() {
			if entry.Name() == "lua" && !cgoEnabled {
				continue
			}
			dirs = append(dirs, filepath.Join(root, entry.Name()))
		}
	}
	for _, dir := range dirs {
		t.Run(filepath.Base(dir), func(t *testing.T) {
			testscript.Run(t, testscript.Params{
				Dir: dir,
				Condition: func(cond string) (bool, error) {
					if cond == "docker-integration" {
						return os.Getenv("RIVET_TEST_DOCKER_IMAGE") != "", nil
					}
					return false, fmt.Errorf("unknown condition %q", cond)
				},
				Setup: func(env *testscript.Env) error {
					env.Setenv("NO_COLOR", "1")
					env.Setenv("RIVET_TEST_DOCKER_IMAGE", os.Getenv("RIVET_TEST_DOCKER_IMAGE"))
					return nil
				},
			})
		})
	}
}
