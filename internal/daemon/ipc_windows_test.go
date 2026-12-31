package daemon

import (
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

// Other users of the computer must not be able to talk to the daemon.
func TestSocketDirectoryIsPrivate(t *testing.T) {
	s := NewIPCServer(DefaultSocketPath(t.TempDir()), nil)
	if err := s.Listen(); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, path := range []string{filepath.Dir(s.socketPath), s.socketPath} {
		sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
		if err != nil {
			t.Fatal(err)
		}
		acl := sd.String()
		if !strings.Contains(acl, "(A;") {
			t.Fatalf("%s has no access list: %q", path, acl)
		}
		// Everyone, Authenticated Users, Users, Guests, Interactive.
		for _, group := range []string{"WD", "AU", "BU", "BG", "IU"} {
			if strings.Contains(acl, ";;;"+group+")") {
				t.Errorf("%s is open to %s: %s", path, group, acl)
			}
		}
	}
}
