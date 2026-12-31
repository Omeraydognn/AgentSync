package protocol

import "testing"

func TestVectorClockCausalOrder(t *testing.T) {
	a := NewVectorClock()
	b := NewVectorClock()

	if a.Compare(b) != CausalEqual {
		t.Fatalf("expected equal, got %v", a.Compare(b))
	}

	a.Tick("alice")
	if !b.HappensBefore(a) || a.Compare(b) != CausalAfter {
		t.Fatalf("expected b < a, got a vs b = %v", a.Compare(b))
	}

	b.Tick("bob")
	if a.Compare(b) != CausalConcurrent {
		t.Fatalf("expected concurrent, got %v", a.Compare(b))
	}

	b.Merge(a)
	b.Tick("bob")
	if !a.HappensBefore(b) {
		t.Fatalf("expected a happens-before b after merge+tick, got %v", a.Compare(b))
	}
}

func TestLocksConflict(t *testing.T) {
	cases := []struct {
		f1, s1, f2, s2 string
		want           bool
	}{
		{"internal/auth.go", "VerifyToken", "internal/auth.go", "VerifyToken", true},
		{"internal/auth.go", "VerifyToken", "internal/auth.go", "RefreshToken", false},
		{"internal/auth.go", "*", "internal/auth.go", "VerifyToken", true},
		{"internal/auth.go", "", "internal/auth.go", "VerifyToken", true},
		{"internal/auth.go", "VerifyToken", "internal/user.go", "VerifyToken", false},
		{"./internal/auth.go", "VerifyToken", "internal/auth.go", "VerifyToken", true},
	}
	for _, tc := range cases {
		if got := LocksConflict(tc.f1, tc.s1, tc.f2, tc.s2); got != tc.want {
			t.Errorf("LocksConflict(%q,%q,%q,%q) = %v, want %v", tc.f1, tc.s1, tc.f2, tc.s2, got, tc.want)
		}
	}
}

func TestSafeRelativePath(t *testing.T) {
	valid := []struct {
		in, want string
	}{
		{"src/auth.go", "src/auth.go"},
		{"./src/auth.go", "src/auth.go"},
		{`src\auth.go`, "src/auth.go"},
	}
	for _, tc := range valid {
		got, err := SafeRelativePath(tc.in)
		if err != nil || got != tc.want {
			t.Errorf("SafeRelativePath(%q) = (%q, %v), want (%q, nil)", tc.in, got, err, tc.want)
		}
	}

	invalid := []string{
		"",
		"../secret.txt",
		"src/../../etc/passwd",
		"/etc/passwd",
		"C:\\Windows\\System32",
		".git/config",
		".agentsync/config.json",
		".GIT/hooks/pre-commit",
		"sub/.git/hooks/pre-commit",
		".git./config",
		"foo\x00bar.go",
	}
	for _, in := range invalid {
		if got, err := SafeRelativePath(in); err == nil {
			t.Errorf("SafeRelativePath(%q) = %q, expected error", in, got)
		}
	}
}

func TestScopedWorkspaceID(t *testing.T) {
	if got := ScopedWorkspaceID("myapp", "feat/auth", true); got != "myapp@feat/auth" {
		t.Fatalf("got %q, want myapp@feat/auth", got)
	}
	if got := ScopedWorkspaceID("myapp", "feat/auth", false); got != "myapp" {
		t.Fatalf("got %q, want myapp", got)
	}
}

func TestNormalizeGitRemoteMatchesSSHAndHTTPS(t *testing.T) {
	sshURL := "git@github.com:MyOrg/SecretRepo.git"
	httpsURL := "https://github.com/myorg/secretrepo.git"
	plainURL := "https://github.com/MyOrg/SecretRepo/"

	a := NormalizeGitRemote(sshURL)
	b := NormalizeGitRemote(httpsURL)
	c := NormalizeGitRemote(plainURL)
	if a != "github.com/myorg/secretrepo" || a != b || b != c {
		t.Fatalf("expected identical normalized remotes, got a=%q b=%q c=%q", a, b, c)
	}
}
