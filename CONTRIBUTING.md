# Contributing to AgentSync

Thank you for contributing! For anything larger than a bug fix, please open an issue first so we can agree on the approach. [docs/architecture.md](docs/architecture.md) explains how the parts fit together. Participants follow the [Code of Conduct](CODE_OF_CONDUCT.md); security problems are [reported privately](SECURITY.md).

## Setup

You need Go 1.24 or newer, git, and a C compiler (Tree-sitter uses cgo): Xcode command line tools on macOS, `gcc` on Linux, MinGW-w64 on Windows.

```bash
make build      # ./agentsync
make check      # formatting, vet and all tests with the race detector; required for a pull request
make loadtest   # 1000 clients against a local server
```

To try a change by hand, start `./agentsync server`, then run `./agentsync create --server ws://localhost:8765/ws` in one clone of some repository and the printed `join` command in another.

**Tests for syncing** belong in `internal/daemon/*_test.go`. They run a real server and real daemons on temporary folders; please do not replace them with mocks. A bug fix comes with a test that fails without it.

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

## Pull requests

Keep them small and about one thing. Describe what changes for the user, and add a line to `CHANGELOG.md`. A change to the messages between daemon and server must say how older versions react to it.

## Releases (maintainers)

1. Set the version in `cmd/agentsync/main.go` and the date in `CHANGELOG.md`, and merge.
2. Update the servers.
3. Push a tag: `git tag v1.5.0 && git push origin v1.5.0`. The release workflow tests, builds all binaries and the container image, and publishes them.
