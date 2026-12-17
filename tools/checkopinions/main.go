package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

var (
	generatedRe = regexp.MustCompile(`^// Code generated .* DO NOT EDIT\.$`)
	idNameRe    = regexp.MustCompile(`^(id|.*ID|.*Id)$`)
	enumNameRe  = regexp.MustCompile(`^(Status|Kind|Type|Source|Mode|State|Engine)$`)
)

type violation struct {
	pos  token.Position
	kind string
	msg  string
}

func main() {
	roots := os.Args[1:]
	if len(roots) == 0 {
		roots = []string{"."}
	}
	files, err := collectFiles(roots)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	var out []violation
	for _, file := range files {
		vs, err := checkFile(file)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		out = append(out, vs...)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].pos.Filename != out[j].pos.Filename {
			return out[i].pos.Filename < out[j].pos.Filename
		}
		if out[i].pos.Line != out[j].pos.Line {
			return out[i].pos.Line < out[j].pos.Line
		}
		return out[i].msg < out[j].msg
	})
	for _, v := range out {
		fmt.Printf("%s:%d: %s: %s\n", v.pos.Filename, v.pos.Line, v.kind, v.msg)
	}
	if len(out) > 0 {
		fmt.Fprintf(os.Stderr, "%d opinion violations\n", len(out))
		os.Exit(1)
	}
}

func collectFiles(roots []string) ([]string, error) {
	var files []string
	for _, root := range roots {
		info, err := os.Stat(root)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			if strings.HasSuffix(root, ".go") {
				files = append(files, root)
			}
			continue
		}
		err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				name := d.Name()
				if name == ".git" || name == "vendor" || name == "node_modules" {
					return filepath.SkipDir
				}
				return nil
			}
			if strings.HasSuffix(d.Name(), ".go") {
				files = append(files, path)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	sort.Strings(files)
	return files, nil
}

func checkFile(file string) ([]violation, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, file, nil, parser.ParseComments)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	packageLine := fset.Position(f.Package).Line
	generated := false
	for _, cg := range f.Comments {
		if fset.Position(cg.Pos()).Line >= packageLine {
			continue
		}
		for _, c := range cg.List {
			if generatedRe.MatchString(strings.TrimSpace(c.Text)) {
				generated = true
			}
		}
	}
	if generated {
		return nil, nil
	}
	var out []violation
	for _, cg := range f.Comments {
		for _, c := range cg.List {
			if isDirective(c.Text) {
				continue
			}
			out = append(out, violation{
				pos:  fset.Position(c.Slash),
				kind: "comment",
				msg:  fmt.Sprintf("comments are not allowed: %q", strings.TrimSpace(c.Text)),
			})
		}
	}
	ast.Inspect(f, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.StructType:
			if x.Fields != nil {
				for _, field := range x.Fields.List {
					checkFieldList(fset, field.Names, field.Type, &out)
				}
			}
		case *ast.FuncType:
			for _, fields := range []*ast.FieldList{x.Params, x.Results} {
				if fields == nil {
					continue
				}
				for _, field := range fields.List {
					checkFieldList(fset, field.Names, field.Type, &out)
				}
			}
		}
		return true
	})
	return out, nil
}

func checkFieldList(fset *token.FileSet, names []*ast.Ident, typ ast.Expr, out *[]violation) {
	if !isPlainString(typ) {
		return
	}
	for _, name := range names {
		switch {
		case idNameRe.MatchString(name.Name):
			*out = append(*out, violation{
				pos:  fset.Position(name.Pos()),
				kind: "stringly",
				msg:  fmt.Sprintf("%s must use a named ID type, not string", name.Name),
			})
		case enumNameRe.MatchString(name.Name):
			*out = append(*out, violation{
				pos:  fset.Position(name.Pos()),
				kind: "stringly",
				msg:  fmt.Sprintf("%s must use a named enum type, not string", name.Name),
			})
		}
	}
}

func isPlainString(expr ast.Expr) bool {
	ident, ok := expr.(*ast.Ident)
	return ok && ident.Name == "string"
}

func isDirective(text string) bool {
	t := strings.TrimSpace(text)
	for _, prefix := range []string{"//go:", "//line ", "//line:", "// +build "} {
		if strings.HasPrefix(t, prefix) {
			return true
		}
	}
	return false
}
