package languages

import (
	"strings"

	sitter "github.com/smacker/go-tree-sitter"
	"github.com/smacker/go-tree-sitter/rust"

	"github.com/Omeraydognn/AgentSync/internal/ast"
)

type rustLang struct{}

func init() { ast.Register(rustLang{}) }

func (rustLang) Name() string              { return "rust" }
func (rustLang) Extensions() []string      { return []string{".rs"} }
func (rustLang) Grammar() *sitter.Language { return rust.GetLanguage() }

func (rustLang) ExtractSymbols(root *sitter.Node, src []byte) []ast.Symbol {
	var out []ast.Symbol
	walkRust(root, src, "", &out)
	return out
}

func walkRust(node *sitter.Node, src []byte, implPrefix string, out *[]ast.Symbol) {
	if node == nil {
		return
	}
	switch node.Type() {
	case "function_item":
		if nameNode := node.ChildByFieldName("name"); nameNode != nil {
			name := nameNode.Content(src)
			kind := "function"
			if implPrefix != "" {
				name = implPrefix + "::" + name
				kind = "method"
			}
			*out = append(*out, ast.MakeSymbol(name, kind, node))
		}
		return
	case "struct_item":
		if nameNode := node.ChildByFieldName("name"); nameNode != nil {
			*out = append(*out, ast.MakeSymbol(nameNode.Content(src), "struct", node))
		}
		return
	case "enum_item":
		if nameNode := node.ChildByFieldName("name"); nameNode != nil {
			*out = append(*out, ast.MakeSymbol(nameNode.Content(src), "enum", node))
		}
		return
	case "trait_item":
		if nameNode := node.ChildByFieldName("name"); nameNode != nil {
			*out = append(*out, ast.MakeSymbol(nameNode.Content(src), "trait", node))
		}
		return
	case "impl_item":
		prefix := implPrefix
		if typeNode := node.ChildByFieldName("type"); typeNode != nil {
			prefix = strings.TrimSpace(typeNode.Content(src))
		}
		if body := node.ChildByFieldName("body"); body != nil {
			for i := 0; i < int(body.NamedChildCount()); i++ {
				walkRust(body.NamedChild(i), src, prefix, out)
			}
		}
		return
	}
	for i := 0; i < int(node.NamedChildCount()); i++ {
		walkRust(node.NamedChild(i), src, implPrefix, out)
	}
}
