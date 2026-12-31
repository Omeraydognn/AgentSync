package daemon

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Other users of the computer must not be able to talk to the daemon.
func TestSocketDirectoryIsPrivate(t *testing.T) {
	s := NewIPCServer(DefaultSocketPath(t.TempDir()), nil)
	if err := s.Listen(); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, path := range []string{filepath.Dir(s.socketPath), s.socketPath} {
		// Well-known group IDs: Everyone, Authenticated Users, Users, Guests.
		out, err := exec.Command("powershell", "-NoProfile", "-Command",
			"(Get-Acl -LiteralPath '"+path+"').GetAccessRules($true,$true,[System.Security.Principal.SecurityIdentifier]) | ForEach-Object { $_.IdentityReference.Value }").CombinedOutput()
		if err != nil || !strings.Contains(string(out), "S-1-5-") {
			t.Fatalf("cannot read the permissions of %s: %v\n%s", path, err, out)
		}
		for _, sid := range strings.Fields(string(out)) {
			switch sid {
			case "S-1-1-0", "S-1-5-11", "S-1-5-32-545", "S-1-5-32-546":
				t.Errorf("%s is open to %s", path, sid)
			}
		}
	}
}
