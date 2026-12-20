// Copyright 2026 Cheetah Authors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//      http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package selective

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"
)

type importGraph struct {
	forward map[string]map[string]struct{}
	reverse map[string][]string
}

func discover(ctx context.Context, root string) (importGraph, error) {
	module, err := modulePath(filepath.Join(root, "go.mod"))
	if err != nil {
		return importGraph{}, err
	}
	g := importGraph{forward: make(map[string]map[string]struct{}), reverse: make(map[string][]string)}
	fset := token.NewFileSet()
	err = filepath.WalkDir(root, func(file string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		name := entry.Name()
		if entry.IsDir() {
			if file == filepath.Clean(root) {
				return nil
			}
			if ignoredName(name) || name == "vendor" || name == "testdata" {
				return filepath.SkipDir
			}
			// Nested modules do not belong to this module's ./... set.
			if _, err := os.Lstat(filepath.Join(file, "go.mod")); !errors.Is(err, fs.ErrNotExist) {
				if err != nil {
					return err
				}
				return filepath.SkipDir
			}
			return nil
		}
		if ignoredName(name) || !strings.HasSuffix(name, ".go") {
			return nil
		}
		if !entry.Type().IsRegular() {
			return fmt.Errorf("Go source %q is not a regular file", file)
		}
		// Include tests and all build tags so we don't miss an import used only
		// by a test or in a different build configuration.
		source, err := parser.ParseFile(fset, file, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		dir, err := filepath.Rel(root, filepath.Dir(file))
		if err != nil {
			return err
		}
		dir = filepath.ToSlash(dir)
		if dir != "." && (!validImportPath(dir) || strings.Contains(dir, "...")) {
			return fmt.Errorf("package directory %q cannot be used as an exact go test argument", dir)
		}
		imports := g.forward[dir]
		if imports == nil {
			imports = make(map[string]struct{})
			g.forward[dir] = imports
		}
		for _, spec := range source.Imports {
			importPath, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				return err
			}
			if target, ok := strings.CutPrefix(importPath, module+"/"); ok {
				imports[target] = struct{}{}
			} else if importPath == module {
				imports["."] = struct{}{}
			}
		}
		return nil
	})
	if err != nil {
		return importGraph{}, err
	}
	for dir, imports := range g.forward {
		for target := range imports {
			if _, ok := g.forward[target]; ok {
				g.reverse[target] = append(g.reverse[target], dir)
			} else {
				delete(imports, target)
			}
		}
	}
	return g, nil
}

func (g importGraph) affected(direct map[string]struct{}) map[string]struct{} {
	affected := make(map[string]struct{}, len(direct))
	pending := make([]string, 0, len(direct))
	for dir := range direct {
		affected[dir] = struct{}{}
		pending = append(pending, dir)
	}
	for len(pending) > 0 {
		last := len(pending) - 1
		dir := pending[last]
		pending = pending[:last]
		for _, importer := range g.reverse[dir] {
			if _, seen := affected[importer]; seen {
				continue
			}
			affected[importer] = struct{}{}
			pending = append(pending, importer)
		}
	}
	return affected
}

func ignoredName(name string) bool {
	return strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_")
}

func modulePath(file string) (string, error) {
	f, err := os.Open(file)
	if err != nil {
		return "", err
	}
	defer f.Close()

	var module string
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line, _, _ := strings.Cut(scanner.Text(), "//")
		line = strings.TrimSpace(line)
		end := strings.IndexFunc(line, unicode.IsSpace)
		if line != "module" && (end < 0 || line[:end] != "module") {
			continue
		}
		if module != "" || end < 0 {
			return "", errors.New("invalid or duplicate module directive in go.mod")
		}
		value := strings.TrimSpace(line[end:])
		if strings.HasPrefix(value, `"`) {
			value, err = strconv.Unquote(value)
			if err != nil {
				return "", fmt.Errorf("invalid module directive in go.mod: %w", err)
			}
		}
		if value == "." || !validImportPath(value) {
			return "", fmt.Errorf("invalid module path %q in go.mod", value)
		}
		module = value
	}
	if err := scanner.Err(); err != nil {
		return "", err
	}
	if module == "" {
		return "", errors.New("no module directive in go.mod")
	}
	return module, nil
}

func validImportPath(value string) bool {
	return fs.ValidPath(value) && strings.IndexFunc(value, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("-._~+/", r))
	}) == -1
}
