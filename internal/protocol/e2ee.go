package protocol

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// SecretPatchBundle holds sensitive code content, diffs, and AST symbol patches
// that are encrypted client-side with AES-256-GCM before leaving the developer's machine.
// The central server NEVER sees or decrypts this payload.
type SecretPatchBundle struct {
	Content       string        `json:"content,omitempty"`
	UnifiedDiff   string        `json:"unified_diff,omitempty"`
	SymbolPatches []SymbolPatch `json:"symbol_patches,omitempty"`
	Deleted       bool          `json:"deleted,omitempty"`
}

// DeriveE2EEKey derives a 32-byte AES-256 key for end-to-end encrypted patch sync.
//   - If teamKey is provided, it is mixed with workspaceID (strongest, private secret).
//   - Otherwise, if gitRemote is available, it derives from the normalized git remote URL
//     (note: the server only sees a one-way SHA-256 hash of the remote as workspaceID,
//     so the server cannot invert workspaceID to recover the E2EE key).
//   - Returns nil if neither teamKey nor gitRemote is available (falls back to metadata-only).
func DeriveE2EEKey(workspaceID, gitRemote, teamKey string) []byte {
	tk := strings.TrimSpace(teamKey)
	if tk != "" {
		sum := sha256.Sum256([]byte("agentsync-e2ee-v1:" + strings.TrimSpace(workspaceID) + ":" + tk))
		return sum[:]
	}
	normRemote := NormalizeGitRemote(gitRemote)
	if normRemote != "" {
		sum := sha256.Sum256([]byte("agentsync-e2ee-repo-v1:" + normRemote))
		return sum[:]
	}
	return nil
}

// EncryptPatchBundle encrypts bundle with AES-256-GCM using a fresh 12-byte random nonce
// and returns a base64-encoded ciphertext ("v1:<base64(nonce||ciphertext)>").
func EncryptPatchBundle(key []byte, bundle SecretPatchBundle) (string, error) {
	if len(key) != 32 {
		return "", fmt.Errorf("invalid E2EE key length: got %d, want 32", len(key))
	}
	plain, err := json.Marshal(bundle)
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	sealed := gcm.Seal(nonce, nonce, plain, nil)
	return "v1:" + base64.StdEncoding.EncodeToString(sealed), nil
}

// DecryptPatchBundle decrypts an AES-256-GCM ciphertext produced by EncryptPatchBundle.
func DecryptPatchBundle(key []byte, encoded string) (SecretPatchBundle, error) {
	if len(key) != 32 {
		return SecretPatchBundle{}, fmt.Errorf("invalid E2EE key length: got %d, want 32", len(key))
	}
	raw := strings.TrimPrefix(strings.TrimSpace(encoded), "v1:")
	data, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		return SecretPatchBundle{}, fmt.Errorf("decode e2ee payload: %w", err)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return SecretPatchBundle{}, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return SecretPatchBundle{}, err
	}
	if len(data) < gcm.NonceSize() {
		return SecretPatchBundle{}, fmt.Errorf("e2ee payload too short")
	}
	nonce, ciphertext := data[:gcm.NonceSize()], data[gcm.NonceSize():]
	plain, err := gcm.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return SecretPatchBundle{}, fmt.Errorf("decrypt e2ee payload (wrong team key?): %w", err)
	}
	var bundle SecretPatchBundle
	if err := json.Unmarshal(plain, &bundle); err != nil {
		return SecretPatchBundle{}, fmt.Errorf("unmarshal decrypted patch bundle: %w", err)
	}
	return bundle, nil
}
