package languages

import (
	sitter "github.com/smacker/go-tree-sitter"
	"github.com/smacker/go-tree-sitter/javascript"

	"github.com/Omeraydognn/AgentSync/internal/ast"
)

type jsLang struct{}

func init() {
	ast.Register(jsLang{})
}

func (jsLang) Name() string              { return "javascript" }
func (jsLang) Extensions() []string      { return []string{".js", ".jsx", ".mjs", ".cjs"} }
func (jsLang) Grammar() *sitter.Language { return javascript.GetLanguage() }

func (jsLang) ExtractSymbols(root *sitter.Node, src []byte) []ast.Symbol {
	var out []ast.Symbol
	walkTSJS(root, src, "", &out)
	return out
}
