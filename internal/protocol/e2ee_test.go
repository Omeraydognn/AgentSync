package protocol

import (
	"bytes"
	"strings"
	"testing"
)

func TestE2EEEncryptDecryptAndWrongKeyRejection(t *testing.T) {
	keySSH := DeriveE2EEKey("ws-123", "git@github.com:MyOrg/PrivateApp.git", "")
	keyHTTPS := DeriveE2EEKey("ws-123", "https://github.com/myorg/privateapp.git", "")
	if len(keySSH) != 32 || !bytes.Equal(keySSH, keyHTTPS) {
		t.Fatalf("expected identical 32-byte keys for SSH and HTTPS remotes")
	}

	bundle := SecretPatchBundle{
		Content:     "const API_SECRET = \"sk-live-top-secret\"",
		UnifiedDiff: "+const API_SECRET = \"sk-live-top-secret\"",
		SymbolPatches: []SymbolPatch{
			{SymbolName: "Auth", Kind: "function", NewHash: "abc", NewSource: "func Auth() {}"},
		},
	}

	enc, err := EncryptPatchBundle(keySSH, bundle)
	if err != nil {
		t.Fatalf("EncryptPatchBundle failed: %v", err)
	}
	if strings.Contains(enc, "sk-live-top-secret") || strings.Contains(enc, "API_SECRET") {
		t.Fatalf("ciphertext leaked plaintext!")
	}

	dec, err := DecryptPatchBundle(keyHTTPS, enc)
	if err != nil {
		t.Fatalf("DecryptPatchBundle failed: %v", err)
	}
	if dec.Content != bundle.Content || dec.UnifiedDiff != bundle.UnifiedDiff || len(dec.SymbolPatches) != 1 {
		t.Fatalf("decrypted bundle mismatch: %+v", dec)
	}

	wrongKey := DeriveE2EEKey("ws-123", "https://github.com/myorg/privateapp.git", "wrong-passphrase")
	if _, err := DecryptPatchBundle(wrongKey, enc); err == nil {
		t.Fatalf("expected decryption with wrong key to fail")
	}
}

func TestInviteCodeZeroKnowledgeDerivation(t *testing.T) {
	code, err := GenerateInviteCode()
	if err != nil {
		t.Fatalf("GenerateInviteCode failed: %v", err)
	}
	if !strings.HasPrefix(code, "ASYNC-") || len(code) != 25 {
		t.Fatalf("unexpected invite code format: %q", code)
	}

	room1, key1, err := DeriveFromInviteCode(code)
	if err != nil {
		t.Fatalf("DeriveFromInviteCode failed: %v", err)
	}
	room2, key2, err := DeriveFromInviteCode(strings.ToLower("  " + code + "  "))
	if err != nil {
		t.Fatalf("DeriveFromInviteCode lowercase failed: %v", err)
	}
	if room1 != room2 || !bytes.Equal(key1, key2) {
		t.Fatalf("expected identical derivation regardless of case/whitespace")
	}
	if strings.Contains(room1, code) || len(key1) != 32 {
		t.Fatalf("roomID must be opaque and key must be 32 bytes: room=%q keyLen=%d", room1, len(key1))
	}
	if _, _, err := DeriveFromInviteCode("short"); err == nil {
		t.Fatalf("expected short invite code to be rejected")
	}
}
