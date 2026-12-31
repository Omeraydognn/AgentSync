package ast

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	sitter "github.com/smacker/go-tree-sitter"
)

// Symbol represents an AST-level code unit (function, method, class, struct, interface, etc.).
type Symbol struct {
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	StartLine uint32 `json:"start_line"` // 1-indexed
	EndLine   uint32 `json:"end_line"`   // 1-indexed
	StartByte uint32 `json:"start_byte"`
	EndByte   uint32 `json:"end_byte"`
	Hash      string `json:"hash,omitempty"`
}

// LanguageDefinition is implemented by each language adapter in pkg/languages/.
// Contributors can add support for a new language by implementing this interface
// and calling ast.Register(...) in an init() function.
type LanguageDefinition interface {
	Name() string
	Extensions() []string
	Grammar() *sitter.Language
	ExtractSymbols(root *sitter.Node, src []byte) []Symbol
}

var (
	regMu  sync.RWMutex
	byExt  = make(map[string]LanguageDefinition)
	byName = make(map[string]LanguageDefinition)
)

// Register registers a language definition for all of its file extensions.
func Register(def LanguageDefinition) {
	regMu.Lock()
	defer regMu.Unlock()
	byName[strings.ToLower(def.Name())] = def
	for _, ext := range def.Extensions() {
		byExt[strings.ToLower(ext)] = def
	}
}

// ForFile returns the LanguageDefinition matching the file's extension.
func ForFile(filePath string) (LanguageDefinition, bool) {
	ext := strings.ToLower(filepath.Ext(filePath))
	regMu.RLock()
	defer regMu.RUnlock()
	def, ok := byExt[ext]
	return def, ok
}

// SupportedLanguages returns the sorted list of registered language names.
func SupportedLanguages() []string {
	regMu.RLock()
	defer regMu.RUnlock()
	out := make([]string, 0, len(byName))
	for name := range byName {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// ExtractSymbols parses src with the Tree-sitter grammar registered for filePath
// and returns all top-level and member symbols with content hashes.
func ExtractSymbols(filePath string, src []byte) ([]Symbol, error) {
	def, ok := ForFile(filePath)
	if !ok {
		return nil, nil
	}

	parser := sitter.NewParser()
	defer parser.Close()
	parser.SetLanguage(def.Grammar())

	tree, err := parser.ParseCtx(context.Background(), nil, src)
	if err != nil {
		return nil, fmt.Errorf("tree-sitter parse %s: %w", filePath, err)
	}
	if tree == nil {
		return nil, nil
	}
	defer tree.Close()

	symbols := def.ExtractSymbols(tree.RootNode(), src)
	for i := range symbols {
		if symbols[i].StartByte <= symbols[i].EndByte && int(symbols[i].EndByte) <= len(src) {
			sum := sha256.Sum256(src[symbols[i].StartByte:symbols[i].EndByte])
			symbols[i].Hash = hex.EncodeToString(sum[:8])
		}
	}
	return symbols, nil
}

// ParsesCleanly reports whether filePath's language is supported and src has no syntax errors.
func ParsesCleanly(filePath string, src []byte) bool {
	def, ok := ForFile(filePath)
	if !ok {
		return false
	}
	parser := sitter.NewParser()
	defer parser.Close()
	parser.SetLanguage(def.Grammar())
	tree, err := parser.ParseCtx(context.Background(), nil, src)
	if err != nil || tree == nil {
		return false
	}
	defer tree.Close()
	return !tree.RootNode().HasError()
}

// ChangedSymbols compares oldSrc and newSrc using Tree-sitter AST parsing and returns
// the symbols that were added, modified, or removed.
func ChangedSymbols(filePath string, oldSrc, newSrc []byte) ([]Symbol, error) {
	oldSyms, err := ExtractSymbols(filePath, oldSrc)
	if err != nil {
		return nil, err
	}
	newSyms, err := ExtractSymbols(filePath, newSrc)
	if err != nil {
		return nil, err
	}

	oldMap := make(map[string]Symbol, len(oldSyms))
	for _, s := range oldSyms {
		oldMap[s.Kind+":"+s.Name] = s
	}
	newMap := make(map[string]Symbol, len(newSyms))
	for _, s := range newSyms {
		newMap[s.Kind+":"+s.Name] = s
	}

	var changed []Symbol
	for key, ns := range newMap {
		os, existed := oldMap[key]
		if !existed || os.Hash != ns.Hash {
			changed = append(changed, ns)
		}
	}
	for key, os := range oldMap {
		if _, exists := newMap[key]; !exists {
			changed = append(changed, os)
		}
	}

	sort.Slice(changed, func(i, j int) bool {
		if changed[i].StartLine == changed[j].StartLine {
			return changed[i].Name < changed[j].Name
		}
		return changed[i].StartLine < changed[j].StartLine
	})
	return changed, nil
}

// MakeSymbol builds a Symbol from a Tree-sitter node.
func MakeSymbol(name, kind string, node *sitter.Node) Symbol {
	return Symbol{
		Name:      name,
		Kind:      kind,
		StartLine: node.StartPoint().Row + 1,
		EndLine:   node.EndPoint().Row + 1,
		StartByte: node.StartByte(),
		EndByte:   node.EndByte(),
	}
}
