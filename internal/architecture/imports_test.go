package architecture

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

func TestLayerImports(t *testing.T) {
	_, currentFile, _, _ := runtime.Caller(0)
	root := filepath.Clean(filepath.Join(filepath.Dir(currentFile), "..", ".."))
	cases := []struct {
		layer     string
		forbidden []string
	}{
		{"internal/domain", []string{"github.com/gin-gonic/gin", "oneimg/ent", "oneimg/internal/repository"}},
		{"internal/controller", []string{"oneimg/ent", "oneimg/internal/repository/ent", "github.com/jackc/pgx"}},
		{"internal/service", []string{"github.com/gin-gonic/gin", "oneimg/ent", "oneimg/internal/repository/ent", "github.com/jackc/pgx"}},
		{"internal/repository", []string{"github.com/gin-gonic/gin", "oneimg/internal/controller"}},
	}
	for _, tc := range cases {
		t.Run(tc.layer, func(t *testing.T) {
			violations, err := scanImports(filepath.Join(root, tc.layer), tc.forbidden)
			if err != nil {
				t.Fatal(err)
			}
			if len(violations) > 0 {
				t.Fatalf("forbidden imports:\n%s", strings.Join(violations, "\n"))
			}
		})
	}
}

func TestScanImportsRejectsForbiddenDependency(t *testing.T) {
	dir := t.TempDir()
	source := []byte("package service\nimport _ \"github.com/gin-gonic/gin\"\n")
	if err := os.WriteFile(filepath.Join(dir, "bad.go"), source, 0600); err != nil {
		t.Fatal(err)
	}
	violations, err := scanImports(dir, []string{"github.com/gin-gonic/gin"})
	if err != nil {
		t.Fatal(err)
	}
	if len(violations) != 1 {
		t.Fatalf("violations = %v, want one violation", violations)
	}
}

func scanImports(root string, forbidden []string) ([]string, error) {
	if _, err := os.Stat(root); err != nil {
		return nil, fmt.Errorf("required layer %s: %w", root, err)
	}
	var violations []string
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		for _, spec := range file.Imports {
			importPath, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				return err
			}
			for _, prefix := range forbidden {
				if importPath == prefix || strings.HasPrefix(importPath, prefix+"/") {
					position := fileSetPosition(path, spec)
					violations = append(violations, fmt.Sprintf("%s imports %s", position, importPath))
				}
			}
		}
		return nil
	})
	return violations, err
}

func fileSetPosition(path string, spec *ast.ImportSpec) string {
	return fmt.Sprintf("%s:%d", path, spec.Pos())
}
