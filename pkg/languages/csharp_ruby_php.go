package languages

import (
	sitter "github.com/smacker/go-tree-sitter"
	"github.com/smacker/go-tree-sitter/csharp"
	"github.com/smacker/go-tree-sitter/php"
	"github.com/smacker/go-tree-sitter/ruby"

	"github.com/Omeraydognn/AgentSync/internal/ast"
)

type csharpLang struct{}
type rubyLang struct{}
type phpLang struct{}

func init() {
	ast.Register(csharpLang{})
	ast.Register(rubyLang{})
	ast.Register(phpLang{})
}

func (csharpLang) Name() string              { return "csharp" }
func (csharpLang) Extensions() []string      { return []string{".cs"} }
func (csharpLang) Grammar() *sitter.Language { return csharp.GetLanguage() }

func (csharpLang) ExtractSymbols(root *sitter.Node, src []byte) []ast.Symbol {
	var out []ast.Symbol
	walkCSharp(root, src, "", &out)
	return out
}

func walkCSharp(node *sitter.Node, src []byte, prefix string, out *[]ast.Symbol) {
	if node == nil {
		return
	}
	switch node.Type() {
	case "class_declaration", "struct_declaration", "interface_declaration":
		if nameNode := node.ChildByFieldName("name"); nameNode != nil {
			name := nameNode.Content(src)
			if prefix != "" {
				name = prefix + "." + name
			}
			kind := "class"
			if node.Type() == "struct_declaration" {
				kind = "struct"
			} else if node.Type() == "interface_declaration" {
				kind = "interface"
			}
			*out = append(*out, ast.MakeSymbol(name, kind, node))
			if body := node.ChildByFieldName("body"); body != nil {
				for i := 0; i < int(body.NamedChildCount()); i++ {
					walkCSharp(body.NamedChild(i), src, name, out)
				}
			}
		}
		return
	case "method_declaration":
		if nameNode := node.ChildByFieldName("name"); nameNode != nil {
			name := nameNode.Content(src)
			if prefix != "" {
				name = prefix + "." + name
			}
			*out = append(*out, ast.MakeSymbol(name, "method", node))
		}
		return
	}
	for i := 0; i < int(node.NamedChildCount()); i++ {
		walkCSharp(node.NamedChild(i), src, prefix, out)
	}
}

func (rubyLang) Name() string              { return "ruby" }
func (rubyLang) Extensions() []string      { return []string{".rb"} }
func (rubyLang) Grammar() *sitter.Language { return ruby.GetLanguage() }

func (rubyLang) ExtractSymbols(root *sitter.Node, src []byte) []ast.Symbol {
	var out []ast.Symbol
	walkRuby(root, src, "", &out)
	return out
}

func walkRuby(node *sitter.Node, src []byte, prefix string, out *[]ast.Symbol) {
	if node == nil {
		return
	}
	switch node.Type() {
	case "class", "module":
		if nameNode := node.ChildByFieldName("name"); nameNode != nil {
			name := nameNode.Content(src)
			if prefix != "" {
				name = prefix + "::" + name
			}
			*out = append(*out, ast.MakeSymbol(name, node.Type(), node))
			if body := node.ChildByFieldName("body"); body != nil {
				for i := 0; i < int(body.NamedChildCount()); i++ {
					walkRuby(body.NamedChild(i), src, name, out)
				}
			}
		}
		return
	case "method", "singleton_method":
		if nameNode := node.ChildByFieldName("name"); nameNode != nil {
			name := nameNode.Content(src)
			kind := "function"
			if prefix != "" {
				name = prefix + "#" + name
				kind = "method"
			}
			*out = append(*out, ast.MakeSymbol(name, kind, node))
		}
		return
	}
	for i := 0; i < int(node.NamedChildCount()); i++ {
		walkRuby(node.NamedChild(i), src, prefix, out)
	}
}

func (phpLang) Name() string              { return "php" }
func (phpLang) Extensions() []string      { return []string{".php"} }
func (phpLang) Grammar() *sitter.Language { return php.GetLanguage() }

func (phpLang) ExtractSymbols(root *sitter.Node, src []byte) []ast.Symbol {
	var out []ast.Symbol
	walkPHP(root, src, "", &out)
	return out
}

func walkPHP(node *sitter.Node, src []byte, prefix string, out *[]ast.Symbol) {
	if node == nil {
		return
	}
	switch node.Type() {
	case "class_declaration", "interface_declaration":
		if nameNode := node.ChildByFieldName("name"); nameNode != nil {
			name := nameNode.Content(src)
			kind := "class"
			if node.Type() == "interface_declaration" {
				kind = "interface"
			}
			*out = append(*out, ast.MakeSymbol(name, kind, node))
			if body := node.ChildByFieldName("body"); body != nil {
				for i := 0; i < int(body.NamedChildCount()); i++ {
					walkPHP(body.NamedChild(i), src, name, out)
				}
			}
		}
		return
	case "function_definition", "method_declaration":
		if nameNode := node.ChildByFieldName("name"); nameNode != nil {
			name := nameNode.Content(src)
			kind := "function"
			if prefix != "" {
				name = prefix + "::" + name
				kind = "method"
			}
			*out = append(*out, ast.MakeSymbol(name, kind, node))
		}
		return
	}
	for i := 0; i < int(node.NamedChildCount()); i++ {
		walkPHP(node.NamedChild(i), src, prefix, out)
	}
}
