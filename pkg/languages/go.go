package languages

import (
	"strings"

	sitter "github.com/smacker/go-tree-sitter"
	"github.com/smacker/go-tree-sitter/golang"

	"github.com/Omeraydognn/AgentSync/internal/ast"
)

type goLang struct{}

func init() {
	ast.Register(goLang{})
}

func (goLang) Name() string              { return "go" }
func (goLang) Extensions() []string      { return []string{".go"} }
func (goLang) Grammar() *sitter.Language { return golang.GetLanguage() }

func (goLang) ExtractSymbols(root *sitter.Node, src []byte) []ast.Symbol {
	var out []ast.Symbol
	walkGo(root, src, &out)
	return out
}

func walkGo(node *sitter.Node, src []byte, out *[]ast.Symbol) {
	if node == nil {
		return
	}
	switch node.Type() {
	case "function_declaration":
		if nameNode := node.ChildByFieldName("name"); nameNode != nil {
			*out = append(*out, ast.MakeSymbol(nameNode.Content(src), "function", node))
		}
		return
	case "method_declaration":
		nameNode := node.ChildByFieldName("name")
		recvNode := node.ChildByFieldName("receiver")
		if nameNode != nil {
			name := nameNode.Content(src)
			if recvType := extractGoReceiverType(recvNode, src); recvType != "" {
				name = recvType + "." + name
			}
			*out = append(*out, ast.MakeSymbol(name, "method", node))
		}
		return
	case "type_spec":
		if nameNode := node.ChildByFieldName("name"); nameNode != nil {
			kind := "type"
			if typeNode := node.ChildByFieldName("type"); typeNode != nil {
				switch typeNode.Type() {
				case "struct_type":
					kind = "struct"
				case "interface_type":
					kind = "interface"
				}
			}
			*out = append(*out, ast.MakeSymbol(nameNode.Content(src), kind, node))
		}
		return
	}

	for i := 0; i < int(node.NamedChildCount()); i++ {
		walkGo(node.NamedChild(i), src, out)
	}
}

func extractGoReceiverType(recv *sitter.Node, src []byte) string {
	if recv == nil {
		return ""
	}
	raw := strings.TrimSpace(recv.Content(src))
	raw = strings.TrimPrefix(raw, "(")
	raw = strings.TrimSuffix(raw, ")")
	fields := strings.Fields(raw)
	if len(fields) == 0 {
		return ""
	}
	typ := fields[len(fields)-1]
	typ = strings.TrimPrefix(typ, "*")
	if idx := strings.Index(typ, "["); idx >= 0 {
		typ = typ[:idx]
	}
	return typ
}
