package daemon

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/Omeraydognn/AgentSync/internal/protocol"
)

// gitRepo answers the questions the sync engine has about the repository around a workspace.
// A nil *gitRepo means the workspace is not in a git repository.
type gitRepo struct {
	root   string // workspace root, which may be a subdirectory of the repository
	gitDir string
	sig    string // see signature
	branch string
	commit string
}

func openGitRepo(root string) *gitRepo {
	r := &gitRepo{root: root}
	out, err := r.git(nil, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return nil
	}
	r.gitDir = strings.TrimSpace(string(out))
	r.sig = r.signature()
	r.branch, r.commit = r.head()
	return r
}

func (r *gitRepo) git(stdin []byte, args ...string) ([]byte, error) {
	cmd := exec.Command("git", append([]string{"-C", r.root}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0")
	cmd.Stdin = bytes.NewReader(stdin)
	return cmd.Output()
}

func (r *gitRepo) head() (branch, commit string) {
	out, _ := r.git(nil, "rev-parse", "-q", "--verify", "HEAD")
	return protocol.DetectGitBranch(r.root), strings.TrimSpace(string(out))
}

// signature changes whenever HEAD moves. It is cheap enough to compute every few seconds.
func (r *gitRepo) signature() string {
	head, _ := os.ReadFile(filepath.Join(r.gitDir, "HEAD"))
	sig := string(head)
	if info, err := os.Stat(filepath.Join(r.gitDir, "logs", "HEAD")); err == nil {
		sig += fmt.Sprintf("|%d|%d", info.Size(), info.ModTime().UnixNano())
	}
	return sig
}

// busy reports that a git command is probably rewriting the working tree right now.
func (r *gitRepo) busy() bool {
	if info, err := os.Stat(filepath.Join(r.gitDir, "index.lock")); err == nil {
		return time.Since(info.ModTime()) < time.Minute // older: left behind by a crash
	}
	// git moves HEAD just after it has finished with the index.
	info, err := os.Stat(filepath.Join(r.gitDir, "index"))
	return err == nil && time.Since(info.ModTime()) < 200*time.Millisecond
}

// refresh updates branch and commit. rewritten is true if git itself changed files since the
// last call: a checkout, pull, merge, rebase or reset, but not a plain commit.
func (r *gitRepo) refresh() (branchChanged, rewritten bool) {
	sig := r.signature()
	if sig == r.sig {
		return false, false
	}
	r.sig = sig
	oldBranch, oldCommit := r.branch, r.commit
	r.branch, r.commit = r.head()
	branchChanged = r.branch != oldBranch
	if r.commit == oldCommit {
		return branchChanged, false
	}
	action, _ := r.git(nil, "reflog", "-1", "--format=%gs")
	a := string(action)
	plainCommit := a == "" || (strings.HasPrefix(a, "commit") && !strings.HasPrefix(a, "commit (merge)"))
	return branchChanged, !plainCommit
}

// headFile returns the raw content of HEAD, which names the current branch.
func (r *gitRepo) headFile() string {
	b, _ := os.ReadFile(filepath.Join(r.gitDir, "HEAD"))
	return string(b)
}

// waitForCheckout waits while git holds the index lock, for at most five seconds.
func (r *gitRepo) waitForCheckout() {
	for i := 0; i < 50; i++ {
		if _, err := os.Stat(filepath.Join(r.gitDir, "index.lock")); err != nil {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// localEdits returns the files that differ from HEAD, including untracked ones.
func (r *gitRepo) localEdits() map[string]bool {
	edits := make(map[string]bool)
	for _, args := range [][]string{
		{"diff", "--name-only", "--relative", "--no-renames", "-z", "HEAD"},
		{"ls-files", "-o", "--exclude-standard", "-z"},
	} {
		out, _ := r.git(nil, args...)
		for _, p := range strings.Split(string(out), "\x00") {
			edits[p] = true
		}
	}
	return edits
}

// everCommitted returns which of paths appear in the history of HEAD.
func (r *gitRepo) everCommitted(paths []string) map[string]bool {
	found := make(map[string]bool)
	if r == nil || len(paths) == 0 {
		return found
	}
	args := []string{"--literal-pathspecs", "log", "--format=", "--name-only", "--relative", "-z", "HEAD", "--"}
	out, _ := r.git(nil, append(args, paths...)...)
	for _, p := range strings.Split(string(out), "\x00") {
		found[strings.TrimSpace(p)] = true
	}
	return found
}

// ignored returns which of paths are excluded by .gitignore.
func (r *gitRepo) ignored(paths []string) map[string]bool {
	out := make(map[string]bool)
	if r == nil || len(paths) == 0 {
		return out
	}
	res, err := r.git([]byte(strings.Join(paths, "\x00")), "check-ignore", "--stdin", "-z")
	if exit, ok := err.(*exec.ExitError); ok && exit.ExitCode() > 1 {
		// One path git refuses to judge (inside a submodule) fails the whole call.
		if len(paths) == 1 {
			out[paths[0]] = true
			return out
		}
		mid := len(paths) / 2
		for _, half := range [][]string{paths[:mid], paths[mid:]} {
			for p := range r.ignored(half) {
				out[p] = true
			}
		}
		return out
	}
	for _, p := range strings.Split(string(res), "\x00") {
		out[p] = true
	}
	return out
}

// syncableFiles lists every file of the workspace that may be synced.
func syncableFiles(root string, repo *gitRepo) []string {
	var files []string
	if repo != nil {
		if out, err := repo.git(nil, "ls-files", "-co", "--exclude-standard", "-z"); err == nil {
			for _, p := range strings.Split(string(out), "\x00") {
				if p != "" && !neverSync(p) {
					files = append(files, p)
				}
			}
			return files
		}
	}
	_ = filepath.WalkDir(root, func(p string, entry fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if entry.IsDir() {
			if p != root && shouldIgnoreDir(entry.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if rel, err := filepath.Rel(root, p); err == nil && entry.Type().IsRegular() {
			if norm := protocol.NormalizeFilePath(rel); !neverSync(norm) {
				files = append(files, norm)
			}
		}
		return nil
	})
	return files
}
