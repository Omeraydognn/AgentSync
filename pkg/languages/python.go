package languages

import (
	sitter "github.com/smacker/go-tree-sitter"
	"github.com/smacker/go-tree-sitter/python"

	"github.com/Omeraydognn/AgentSync/internal/ast"
)

type pythonLang struct{}

func init() {
	ast.Register(pythonLang{})
}

func (pythonLang) Name() string              { return "python" }
func (pythonLang) Extensions() []string      { return []string{".py"} }
func (pythonLang) Grammar() *sitter.Language { return python.GetLanguage() }

func (pythonLang) ExtractSymbols(root *sitter.Node, src []byte) []ast.Symbol {
	var out []ast.Symbol
	walkPython(root, src, "", &out)
	return out
}

func walkPython(node *sitter.Node, src []byte, classPrefix string, out *[]ast.Symbol) {
	if node == nil {
		return
	}
	switch node.Type() {
	case "class_definition":
		if nameNode := node.ChildByFieldName("name"); nameNode != nil {
			className := nameNode.Content(src)
			if classPrefix != "" {
				className = classPrefix + "." + className
			}
			*out = append(*out, ast.MakeSymbol(className, "class", node))
			if body := node.ChildByFieldName("body"); body != nil {
				for i := 0; i < int(body.NamedChildCount()); i++ {
					walkPython(body.NamedChild(i), src, className, out)
				}
			}
		}
		return
	case "function_definition":
		if nameNode := node.ChildByFieldName("name"); nameNode != nil {
			name := nameNode.Content(src)
			kind := "function"
			if classPrefix != "" {
				name = classPrefix + "." + name
				kind = "method"
			}
			*out = append(*out, ast.MakeSymbol(name, kind, node))
		}
		return
	}

	for i := 0; i < int(node.NamedChildCount()); i++ {
		walkPython(node.NamedChild(i), src, classPrefix, out)
	}
}
