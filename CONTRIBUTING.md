# Contributing to AgentSync

Thank you for contributing to AgentSync! The codebase is intentionally modular so adding a **new AI coding agent** or a **new programming language (Tree-sitter)** takes just one self-contained Go file.

---

## Adding a New AI Agent (`pkg/agents/`)

1. Create a new file in `pkg/agents/<agent>.go` (e.g., `pkg/agents/roo.go`).
2. Implement the `agents.Adapter` interface:

```go
package agents

import "path/filepath"

type myAgentAdapter struct{}

func init() { Register(myAgentAdapter{}) }

func (myAgentAdapter) Name() string        { return "myagent" }
func (myAgentAdapter) DisplayName() string { return "My Agent" }

func (myAgentAdapter) Detect(workspaceRoot string) bool {
	return pathExists(filepath.Join(workspaceRoot, ".myagent"))
}

func (myAgentAdapter) Configure(workspaceRoot string, opts InitOptions) (InitResult, error) {
	if err := UpsertMCPConfig(filepath.Join(workspaceRoot, ".myagent", "mcp.json"), opts); err != nil {
		return InitResult{}, err
	}
	if err := UpsertRuleFile(filepath.Join(workspaceRoot, ".myagentrules")); err != nil {
		return InitResult{}, err
	}
	return InitResult{
		AgentName:    "myagent",
		DisplayName:  "My Agent",
		Detected:     true,
		FilesUpdated: []string{".myagent/mcp.json", ".myagentrules"},
	}, nil
}
```

3. Run `go test ./pkg/agents/...` to verify idempotent config & rule generation.

---

## Adding a New Language (`pkg/languages/`)

1. Create a new file in `pkg/languages/<lang>.go` (e.g., `pkg/languages/rust.go`).
2. Implement the `ast.LanguageDefinition` interface and call `ast.Register(...)` in `init()`:

```go
package languages

import (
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
	// Walk AST nodes (function_item, struct_item, impl_item, trait_item)
	// and append ast.MakeSymbol(name, kind, node).
	return out
}
```

3. Add a unit test in `internal/ast/extractor_test.go` covering `ExtractSymbols` and `ChangedSymbols`.

---

## Running Tests Locally

```bash
go test -v -race ./...
```

Ensure all tests pass with `-race` enabled before opening a Pull Request.
