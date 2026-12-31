package ast

import (
	"fmt"
	"sort"
	"strings"

	"github.com/Omeraydognn/AgentSync/internal/protocol"
)

// BuildSymbolPatches computes AST-level SymbolPatches between oldSrc and newSrc.
// Only symbols whose source changed (or were newly added) are included.
func BuildSymbolPatches(filePath string, oldSrc, newSrc []byte) ([]protocol.SymbolPatch, error) {
	if _, ok := ForFile(filePath); !ok {
		return nil, nil
	}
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

	var patches []protocol.SymbolPatch
	for _, ns := range newSyms {
		if int(ns.EndByte) > len(newSrc) || ns.StartByte > ns.EndByte {
			continue
		}
		key := ns.Kind + ":" + ns.Name
		oldSym, existed := oldMap[key]
		if existed && oldSym.Hash == ns.Hash {
			continue
		}
		patches = append(patches, protocol.SymbolPatch{
			SymbolName: ns.Name,
			Kind:       ns.Kind,
			OldHash:    oldSym.Hash, // empty if newly added symbol
			NewHash:    ns.Hash,
			NewSource:  string(newSrc[ns.StartByte:ns.EndByte]),
		})
	}
	return patches, nil
}

type byteReplacement struct {
	start uint32
	end   uint32
	text  string
}

// ApplySymbolPatches splices remote AST SymbolPatches into localSrc without touching
// unrelated symbols that the local developer/agent may be editing concurrently.
// Returns (mergedBytes, true, "") on clean AST merge, or (nil, false, reason) if
// any target symbol has a conflicting local modification.
func ApplySymbolPatches(filePath string, localSrc []byte, patches []protocol.SymbolPatch) ([]byte, bool, string) {
	if len(patches) == 0 {
		return nil, false, "no symbol patches provided"
	}
	if _, ok := ForFile(filePath); !ok {
		return nil, false, "unsupported language for AST merge"
	}

	localSyms, err := ExtractSymbols(filePath, localSrc)
	if err != nil {
		return nil, false, fmt.Sprintf("failed to parse local AST: %v", err)
	}

	localMap := make(map[string]Symbol, len(localSyms))
	seen := make(map[string]int, len(localSyms))
	for _, s := range localSyms {
		localMap[s.Kind+":"+s.Name] = s
		seen[s.Kind+":"+s.Name]++
	}
	for _, p := range patches {
		if seen[p.Kind+":"+p.SymbolName] > 1 {
			return nil, false, fmt.Sprintf("symbol %s is defined more than once (overloads)", p.SymbolName)
		}
	}

	var replacements []byteReplacement
	var additions []string

	for _, p := range patches {
		key := p.Kind + ":" + p.SymbolName
		localSym, exists := localMap[key]

		if p.OldHash == "" {
			// Remote added a new symbol.
			if exists {
				if localSym.Hash == p.NewHash {
					continue // already identical locally
				}
				return nil, false, fmt.Sprintf("symbol %s already exists locally with different implementation", p.SymbolName)
			}
			additions = append(additions, p.NewSource)
			continue
		}

		if !exists {
			return nil, false, fmt.Sprintf("symbol %s not found in local file", p.SymbolName)
		}
		if localSym.Hash == p.NewHash {
			continue // already has remote's exact version
		}
		if localSym.Hash != p.OldHash {
			return nil, false, fmt.Sprintf("true symbol conflict on %s (modified both locally and remotely)", p.SymbolName)
		}
		replacements = append(replacements, byteReplacement{
			start: localSym.StartByte,
			end:   localSym.EndByte,
			text:  p.NewSource,
		})
	}

	// Ensure replacement ranges do not overlap (e.g. class + method inside class).
	sort.Slice(replacements, func(i, j int) bool {
		return replacements[i].start < replacements[j].start
	})
	for i := 1; i < len(replacements); i++ {
		if replacements[i].start < replacements[i-1].end {
			return nil, false, "overlapping AST replacement ranges"
		}
	}

	// Apply replacements from end to start so byte offsets stay valid.
	out := make([]byte, len(localSrc))
	copy(out, localSrc)
	for i := len(replacements) - 1; i >= 0; i-- {
		r := replacements[i]
		if int(r.end) > len(out) || r.start > r.end {
			return nil, false, "invalid byte range during AST splice"
		}
		next := make([]byte, 0, len(out)-(int(r.end-r.start))+len(r.text))
		next = append(next, out[:r.start]...)
		next = append(next, []byte(r.text)...)
		next = append(next, out[r.end:]...)
		out = next
	}

	// Append newly added top-level symbols cleanly.
	if len(additions) > 0 {
		trimmed := strings.TrimRight(string(out), "\n")
		var b strings.Builder
		b.WriteString(trimmed)
		for _, add := range additions {
			b.WriteString("\n\n")
			b.WriteString(add)
		}
		b.WriteString("\n")
		out = []byte(b.String())
	}

	return out, true, ""
}
