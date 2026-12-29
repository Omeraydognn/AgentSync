package languages

import (
	sitter "github.com/smacker/go-tree-sitter"
	"github.com/smacker/go-tree-sitter/java"

	"github.com/Omeraydognn/AgentSync/internal/ast"
)

type javaLang struct{}

func init() { ast.Register(javaLang{}) }

func (javaLang) Name() string              { return "java" }
func (javaLang) Extensions() []string      { return []string{".java"} }
func (javaLang) Grammar() *sitter.Language { return java.GetLanguage() }

func (javaLang) ExtractSymbols(root *sitter.Node, src []byte) []ast.Symbol {
	var out []ast.Symbol
	walkJava(root, src, "", &out)
	return out
}

func walkJava(node *sitter.Node, src []byte, classPrefix string, out *[]ast.Symbol) {
	if node == nil {
		return
	}
	switch node.Type() {
	case "class_declaration", "interface_declaration", "enum_declaration":
		if nameNode := node.ChildByFieldName("name"); nameNode != nil {
			name := nameNode.Content(src)
			if classPrefix != "" {
				name = classPrefix + "." + name
			}
			kind := "class"
			if node.Type() == "interface_declaration" {
				kind = "interface"
			} else if node.Type() == "enum_declaration" {
				kind = "enum"
			}
			*out = append(*out, ast.MakeSymbol(name, kind, node))
			if body := node.ChildByFieldName("body"); body != nil {
				for i := 0; i < int(body.NamedChildCount()); i++ {
					walkJava(body.NamedChild(i), src, name, out)
				}
			}
		}
		return
	case "method_declaration", "constructor_declaration":
		if nameNode := node.ChildByFieldName("name"); nameNode != nil {
			name := nameNode.Content(src)
			if classPrefix != "" {
				name = classPrefix + "." + name
			}
			*out = append(*out, ast.MakeSymbol(name, "method", node))
		}
		return
	}
	for i := 0; i < int(node.NamedChildCount()); i++ {
		walkJava(node.NamedChild(i), src, classPrefix, out)
	}
}
