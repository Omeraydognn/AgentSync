package protocol

import (
	"bytes"
	"compress/gzip"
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
	Binary        []byte        `json:"binary,omitempty"`     // content of files that are not valid UTF-8
	Base          *string       `json:"base,omitempty"`       // text the edit started from, for three-way merging
	Executable    bool          `json:"executable,omitempty"` // file mode has the owner-execute bit
	CRLF          bool          `json:"crlf,omitempty"`       // the sender's file has CRLF line endings; the text here has LF
	UnifiedDiff   string        `json:"unified_diff,omitempty"`
	SymbolPatches []SymbolPatch `json:"symbol_patches,omitempty"`
	Deleted       bool          `json:"deleted,omitempty"`
}

// Bytes returns the file content carried by the bundle.
func (b SecretPatchBundle) Bytes() []byte {
	if len(b.Binary) > 0 {
		return b.Binary
	}
	return []byte(b.Content)
}

// maxBundleBytes bounds a decompressed bundle so a hostile payload cannot exhaust memory.
const maxBundleBytes = 32 << 20

// PatchAAD is the public metadata bound to a patch's ciphertext. Decryption fails if the
// server (or anyone else without the key) moves a payload to another file, room or sender.
func PatchAAD(p PatchRecord) []byte {
	b, _ := json.Marshal([]string{"agentsync-patch-v2", p.WorkspaceID, p.ID, p.FilePath, p.OwnerNodeID, p.BaseHash, p.ContentHash})
	return b
}

// DeriveE2EEKey derives a 32-byte AES-256 key for end-to-end encrypted patch sync.
//   - If teamKey is provided, it is mixed with workspaceID (strongest, private secret).
//   - Otherwise, if gitRemote is available, it derives from the normalized git remote URL
//     This only hides code from casual observers: anyone who can guess the remote URL
//     (always true for public repositories) can derive the same key.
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

const bundlePrefix = "v2:"

func newGCM(key []byte) (cipher.AEAD, error) {
	if len(key) != 32 {
		return nil, fmt.Errorf("invalid E2EE key length: got %d, want 32", len(key))
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// EncryptPatchBundle compresses bundle and encrypts it with AES-256-GCM under a fresh random
// nonce, authenticating aad (see PatchAAD). The result is "v2:<base64(nonce||ciphertext)>".
func EncryptPatchBundle(key []byte, bundle SecretPatchBundle, aad []byte) (string, error) {
	gcm, err := newGCM(key)
	if err != nil {
		return "", err
	}
	var plain bytes.Buffer
	zw, _ := gzip.NewWriterLevel(&plain, gzip.BestSpeed)
	if err := json.NewEncoder(zw).Encode(bundle); err != nil {
		return "", err
	}
	if err := zw.Close(); err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	sealed := gcm.Seal(nonce, nonce, plain.Bytes(), aad)
	return bundlePrefix + base64.StdEncoding.EncodeToString(sealed), nil
}

// DecryptPatchBundle reverses EncryptPatchBundle. It fails if key or aad differ.
func DecryptPatchBundle(key []byte, encoded string, aad []byte) (SecretPatchBundle, error) {
	var bundle SecretPatchBundle
	gcm, err := newGCM(key)
	if err != nil {
		return bundle, err
	}
	raw, ok := strings.CutPrefix(strings.TrimSpace(encoded), bundlePrefix)
	if !ok {
		return bundle, fmt.Errorf("unsupported payload format (the sender runs an incompatible agentsync version; everyone in a room needs 1.5 or later)")
	}
	data, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		return bundle, fmt.Errorf("decode e2ee payload: %w", err)
	}
	if len(data) < gcm.NonceSize() {
		return bundle, fmt.Errorf("e2ee payload too short")
	}
	plain, err := gcm.Open(nil, data[:gcm.NonceSize()], data[gcm.NonceSize():], aad)
	if err != nil {
		return bundle, fmt.Errorf("decrypt e2ee payload (wrong team key or altered message): %w", err)
	}
	zr, err := gzip.NewReader(bytes.NewReader(plain))
	if err != nil {
		return bundle, fmt.Errorf("decompress patch bundle: %w", err)
	}
	text, err := io.ReadAll(io.LimitReader(zr, maxBundleBytes+1))
	if err != nil {
		return bundle, fmt.Errorf("decompress patch bundle: %w", err)
	}
	if len(text) > maxBundleBytes {
		return bundle, fmt.Errorf("patch bundle exceeds %d bytes", maxBundleBytes)
	}
	if err := json.Unmarshal(text, &bundle); err != nil {
		return SecretPatchBundle{}, fmt.Errorf("unmarshal decrypted patch bundle: %w", err)
	}
	return bundle, nil
}
