package languages

import (
	sitter "github.com/smacker/go-tree-sitter"
	"github.com/smacker/go-tree-sitter/typescript/tsx"
	"github.com/smacker/go-tree-sitter/typescript/typescript"

	"github.com/Omeraydognn/AgentSync/internal/ast"
)

type tsLang struct{}
type tsxLang struct{}

func init() {
	ast.Register(tsLang{})
	ast.Register(tsxLang{})
}

func (tsLang) Name() string              { return "typescript" }
func (tsLang) Extensions() []string      { return []string{".ts", ".mts", ".cts"} }
func (tsLang) Grammar() *sitter.Language { return typescript.GetLanguage() }

func (tsLang) ExtractSymbols(root *sitter.Node, src []byte) []ast.Symbol {
	var out []ast.Symbol
	walkTSJS(root, src, "", &out)
	return out
}

func (tsxLang) Name() string              { return "tsx" }
func (tsxLang) Extensions() []string      { return []string{".tsx"} }
func (tsxLang) Grammar() *sitter.Language { return tsx.GetLanguage() }

func (tsxLang) ExtractSymbols(root *sitter.Node, src []byte) []ast.Symbol {
	var out []ast.Symbol
	walkTSJS(root, src, "", &out)
	return out
}

func walkTSJS(node *sitter.Node, src []byte, classPrefix string, out *[]ast.Symbol) {
	if node == nil {
		return
	}
	switch node.Type() {
	case "function_declaration":
		if nameNode := node.ChildByFieldName("name"); nameNode != nil {
			*out = append(*out, ast.MakeSymbol(nameNode.Content(src), "function", node))
		}
		return
	case "class_declaration":
		if nameNode := node.ChildByFieldName("name"); nameNode != nil {
			className := nameNode.Content(src)
			*out = append(*out, ast.MakeSymbol(className, "class", node))
			if body := node.ChildByFieldName("body"); body != nil {
				for i := 0; i < int(body.NamedChildCount()); i++ {
					walkTSJS(body.NamedChild(i), src, className, out)
				}
			}
		}
		return
	case "method_definition":
		if nameNode := node.ChildByFieldName("name"); nameNode != nil {
			name := nameNode.Content(src)
			if classPrefix != "" {
				name = classPrefix + "." + name
			}
			*out = append(*out, ast.MakeSymbol(name, "method", node))
		}
		return
	case "interface_declaration":
		if nameNode := node.ChildByFieldName("name"); nameNode != nil {
			*out = append(*out, ast.MakeSymbol(nameNode.Content(src), "interface", node))
		}
		return
	case "type_alias_declaration":
		if nameNode := node.ChildByFieldName("name"); nameNode != nil {
			*out = append(*out, ast.MakeSymbol(nameNode.Content(src), "type", node))
		}
		return
	case "variable_declarator":
		nameNode := node.ChildByFieldName("name")
		valNode := node.ChildByFieldName("value")
		if nameNode != nil && valNode != nil {
			if valNode.Type() == "arrow_function" || valNode.Type() == "function" || valNode.Type() == "function_expression" {
				*out = append(*out, ast.MakeSymbol(nameNode.Content(src), "function", node))
				return
			}
		}
	}

	for i := 0; i < int(node.NamedChildCount()); i++ {
		walkTSJS(node.NamedChild(i), src, classPrefix, out)
	}
}
