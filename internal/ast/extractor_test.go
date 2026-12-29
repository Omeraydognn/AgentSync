package ast_test

import (
	"strings"
	"testing"

	"github.com/Omeraydognn/AgentSync/internal/ast"
	_ "github.com/Omeraydognn/AgentSync/pkg/languages"
)

func TestExtractAndDiffGoSymbols(t *testing.T) {
	oldSrc := []byte(`package auth

type Service struct{}

func VerifyToken(tok string) bool {
	return tok != ""
}

func (s *Service) RefreshToken(tok string) string {
	return tok
}
`)
	newSrc := []byte(`package auth

type Service struct{}

func VerifyToken(tok string) bool {
	return len(tok) > 10
}

func (s *Service) RefreshToken(tok string) string {
	return tok
}
`)

	syms, err := ast.ExtractSymbols("internal/auth/auth.go", oldSrc)
	if err != nil {
		t.Fatalf("ExtractSymbols failed: %v", err)
	}
	if len(syms) != 3 {
		t.Fatalf("expected 3 Go symbols, got %d: %+v", len(syms), syms)
	}

	changed, err := ast.ChangedSymbols("internal/auth/auth.go", oldSrc, newSrc)
	if err != nil {
		t.Fatalf("ChangedSymbols failed: %v", err)
	}
	if len(changed) != 1 || changed[0].Name != "VerifyToken" {
		t.Fatalf("expected only VerifyToken to change, got %+v", changed)
	}
}

func TestASTSymbolLevelMerge(t *testing.T) {
	base := []byte(`package svc

func FuncA() string {
	return "baseA"
}

func FuncB() string {
	return "baseB"
}
`)
	aliceEdit := []byte(`package svc

func FuncA() string {
	return "aliceA"
}

func FuncB() string {
	return "baseB"
}
`)
	bobEdit := []byte(`package svc

func FuncA() string {
	return "baseA"
}

func FuncB() string {
	return "bobB"
}
`)

	patches, err := ast.BuildSymbolPatches("svc.go", base, aliceEdit)
	if err != nil || len(patches) != 1 {
		t.Fatalf("expected 1 symbol patch for FuncA, got %d (err=%v)", len(patches), err)
	}

	merged, ok, reason := ast.ApplySymbolPatches("svc.go", bobEdit, patches)
	if !ok {
		t.Fatalf("expected clean AST splice into Bob's file, got conflict: %s", reason)
	}
	if !strings.Contains(string(merged), `"aliceA"`) || !strings.Contains(string(merged), `"bobB"`) {
		t.Fatalf("merged file missing Alice or Bob edits:\n%s", string(merged))
	}

	// True same-symbol conflict: both Alice and Bob modified FuncA.
	bobConflict := []byte(`package svc

func FuncA() string {
	return "bob-conflict-A"
}

func FuncB() string {
	return "baseB"
}
`)
	if _, ok, _ := ast.ApplySymbolPatches("svc.go", bobConflict, patches); ok {
		t.Fatalf("expected true same-symbol conflict on FuncA to be rejected")
	}
}

func TestMultiLanguageSymbolExtraction(t *testing.T) {
	cases := []struct {
		file     string
		src      string
		minSyms  int
	}{
		{"billing/pay.py", "class Payment:\n    def charge(self):\n        return 1\ndef helper():\n    return 2\n", 3},
		{"src/users.ts", "export interface User { id: string }\nexport class Repo { get() {} }\nexport const fmt = (x: string) => x;\n", 4},
		{"src/lib.rs", "struct Cache {}\nimpl Cache { fn get(&self) {} }\nfn main() {}\n", 3},
		{"src/App.java", "public class App { public void run() {} }\n", 2},
		{"src/math.cpp", "class Vec { void norm() {} };\nint add(int a, int b) { return a + b; }\n", 3},
		{"src/Order.cs", "class Order { void Save() {} }\n", 2},
		{"lib/worker.rb", "class Worker\n  def perform\n  end\nend\n", 2},
		{"src/Auth.php", "<?php\nclass Auth { public function login() {} }\n", 2},
	}

	for _, tc := range cases {
		syms, err := ast.ExtractSymbols(tc.file, []byte(tc.src))
		if err != nil {
			t.Errorf("%s: ExtractSymbols error: %v", tc.file, err)
			continue
		}
		if len(syms) < tc.minSyms {
			t.Errorf("%s: expected >= %d symbols, got %d: %+v", tc.file, tc.minSyms, len(syms), syms)
		}
	}
}
