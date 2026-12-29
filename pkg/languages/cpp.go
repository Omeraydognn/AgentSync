package languages

import (
	"strings"

	sitter "github.com/smacker/go-tree-sitter"
	"github.com/smacker/go-tree-sitter/c"
	"github.com/smacker/go-tree-sitter/cpp"

	"github.com/Omeraydognn/AgentSync/internal/ast"
)

type cLang struct{}
type cppLang struct{}

func init() {
	ast.Register(cLang{})
	ast.Register(cppLang{})
}

func (cLang) Name() string              { return "c" }
func (cLang) Extensions() []string      { return []string{".c", ".h"} }
func (cLang) Grammar() *sitter.Language { return c.GetLanguage() }

func (cLang) ExtractSymbols(root *sitter.Node, src []byte) []ast.Symbol {
	var out []ast.Symbol
	walkCCpp(root, src, "", &out)
	return out
}

func (cppLang) Name() string              { return "cpp" }
func (cppLang) Extensions() []string      { return []string{".cpp", ".cc", ".cxx", ".hpp", ".hh"} }
func (cppLang) Grammar() *sitter.Language { return cpp.GetLanguage() }

func (cppLang) ExtractSymbols(root *sitter.Node, src []byte) []ast.Symbol {
	var out []ast.Symbol
	walkCCpp(root, src, "", &out)
	return out
}

func walkCCpp(node *sitter.Node, src []byte, prefix string, out *[]ast.Symbol) {
	if node == nil {
		return
	}
	switch node.Type() {
	case "function_definition":
		if decl := node.ChildByFieldName("declarator"); decl != nil {
			name := extractCFunctionName(decl, src)
			if name != "" {
				kind := "function"
				if prefix != "" && !strings.Contains(name, "::") {
					name = prefix + "::" + name
					kind = "method"
				}
				*out = append(*out, ast.MakeSymbol(name, kind, node))
			}
		}
		return
	case "struct_specifier", "class_specifier":
		if nameNode := node.ChildByFieldName("name"); nameNode != nil {
			name := nameNode.Content(src)
			kind := "struct"
			if node.Type() == "class_specifier" {
				kind = "class"
			}
			*out = append(*out, ast.MakeSymbol(name, kind, node))
			if body := node.ChildByFieldName("body"); body != nil {
				for i := 0; i < int(body.NamedChildCount()); i++ {
					walkCCpp(body.NamedChild(i), src, name, out)
				}
			}
			return
		}
	}
	for i := 0; i < int(node.NamedChildCount()); i++ {
		walkCCpp(node.NamedChild(i), src, prefix, out)
	}
}

func extractCFunctionName(node *sitter.Node, src []byte) string {
	if node == nil {
		return ""
	}
	switch node.Type() {
	case "identifier", "field_identifier", "qualified_identifier":
		return strings.TrimSpace(node.Content(src))
	}
	if d := node.ChildByFieldName("declarator"); d != nil {
		return extractCFunctionName(d, src)
	}
	for i := 0; i < int(node.NamedChildCount()); i++ {
		if n := extractCFunctionName(node.NamedChild(i), src); n != "" {
			return n
		}
	}
	return ""
}
