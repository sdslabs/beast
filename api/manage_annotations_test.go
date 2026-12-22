package api

import (
	"go/ast"
	"go/parser"
	"go/token"
	"strings"
	"testing"
)

func TestManagementSwaggerRoutesMatchRouter(t *testing.T) {
	fset := token.NewFileSet()
	manage, err := parser.ParseFile(fset, "manage.go", nil, parser.ParseComments)
	if err != nil {
		t.Fatal(err)
	}
	router, err := parser.ParseFile(fset, "router.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	for handler, route := range map[string]string{
		"commitChallenge": "/commit/",
		"verifyHandler":   "/challenge/verify",
	} {
		foundAnnotation, foundRoute := false, false
		for _, decl := range manage.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if ok && fn.Name.Name == handler && fn.Doc != nil {
				foundAnnotation = strings.Contains(fn.Doc.Text(), "@Router /api/manage"+route+" [post]")
			}
		}
		ast.Inspect(router, func(node ast.Node) bool {
			call, ok := node.(*ast.CallExpr)
			if !ok || len(call.Args) != 2 {
				return true
			}
			selector, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || selector.Sel.Name != "POST" {
				return true
			}
			group, ok := selector.X.(*ast.Ident)
			if !ok || group.Name != "manageGroup" {
				return true
			}
			path, pathOK := call.Args[0].(*ast.BasicLit)
			fn, fnOK := call.Args[1].(*ast.Ident)
			if pathOK && fnOK && path.Value == `"`+route+`"` && fn.Name == handler {
				foundRoute = true
			}
			return true
		})
		if !foundAnnotation || !foundRoute {
			t.Errorf("%s: Swagger annotation=%v, POST route=%v", handler, foundAnnotation, foundRoute)
		}
	}
}
