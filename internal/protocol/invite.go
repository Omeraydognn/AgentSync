package protocol

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
)

// Unambiguous Base32 alphabet (no 0/O/1/I) for human-friendly team invite codes.
const inviteAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"

// GenerateInviteCode generates a cryptographically random team invite code
// formatted as "ASYNC-XXXX-XXXX-XXXX-XXXX" (80 bits of CSPRNG entropy).
func GenerateInviteCode() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("generate invite code: %w", err)
	}
	chars := make([]byte, 16)
	for i, b := range raw {
		chars[i] = inviteAlphabet[int(b)%len(inviteAlphabet)]
	}
	return fmt.Sprintf("ASYNC-%s-%s-%s-%s",
		string(chars[0:4]),
		string(chars[4:8]),
		string(chars[8:12]),
		string(chars[12:16]),
	), nil
}

// NormalizeInviteCode trims and uppercases an invite code and checks its format.
// Only generated codes are accepted: the server sees a hash of the code (the room ID), so a
// short or human-chosen code could be guessed offline by whoever runs the server.
func NormalizeInviteCode(raw string) (string, error) {
	clean := strings.ToUpper(strings.TrimSpace(raw))
	groups := strings.Split(clean, "-")
	valid := len(groups) == 5 && groups[0] == "ASYNC"
	for i := 1; valid && i < len(groups); i++ {
		valid = len(groups[i]) == 4 && strings.Trim(groups[i], inviteAlphabet) == ""
	}
	if !valid {
		return "", fmt.Errorf("invalid invite code: expected the form ASYNC-XXXX-XXXX-XXXX-XXXX printed by `agentsync create` (0, 1, I and O are never used)")
	}
	return clean, nil
}

// DeriveFromInviteCode performs domain-separated zero-knowledge key derivation from a single team invite code:
//   - roomID:  "room-" + sha256("agentsync-room-v1:" + code)[:16]  (opaque room identifier sent to server)
//   - e2eeKey: sha256("agentsync-e2ee-v1:" + code)                 (32-byte AES-256-GCM key, NEVER leaves client)
//
// Even if the central server is compromised, knowing roomID cannot reveal the invite code or e2eeKey.
func DeriveFromInviteCode(code string) (roomID string, e2eeKey []byte, err error) {
	norm, err := NormalizeInviteCode(code)
	if err != nil {
		return "", nil, err
	}
	roomSum := sha256.Sum256([]byte("agentsync-room-v1:" + norm))
	keySum := sha256.Sum256([]byte("agentsync-e2ee-v1:" + norm))
	return "room-" + hex.EncodeToString(roomSum[:8]), keySum[:], nil
}
