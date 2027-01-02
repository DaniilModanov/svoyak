// Package scripts holds only tests: they run the shell scripts of this folder.
package scripts

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// The tests here run pr-size.sh in temporary git repositories. origin/main is a
// plain ref, no remote is needed.

const (
	mainRef   = "refs/remotes/origin/main"
	smallFile = "a.txt"
	exitLarge = 1 // over the limit
	exitError = 2 // could not count
)

// gitRepo is a temporary repository with a pull request branch checked out.
type gitRepo struct {
	dir string
	env []string
}

// newGitRepo makes a repository where files are already in origin/main.
func newGitRepo(t *testing.T, files map[string]string) *gitRepo {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("скрипт для sh")
	}
	r := &gitRepo{dir: t.TempDir()}
	// A git hook sets GIT_DIR and the like: with them the tests would work on the real repository.
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "GIT_") && !strings.HasPrefix(kv, "PR_") {
			r.env = append(r.env, kv)
		}
	}
	r.env = append(r.env, "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
	r.git(t, "init", "-q")
	r.git(t, "checkout", "-q", "-b", "pr")
	r.commit(t, files)
	r.git(t, "update-ref", mainRef, "HEAD")
	return r
}

func (r *gitRepo) git(t *testing.T, args ...string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...) //nolint:gosec // аргументы заданы в этом же файле
	cmd.Dir, cmd.Env = r.dir, r.env
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// commit writes the files and commits everything in the folder.
func (r *gitRepo) commit(t *testing.T, files map[string]string) {
	t.Helper()
	for name, body := range files {
		path := filepath.Join(r.dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	r.git(t, "add", "-A")
	r.git(t, "commit", "-q", "--allow-empty", "-m", "c")
}

// check runs the script and compares its exit code and parts of its output.
func (r *gitRepo) check(t *testing.T, env []string, code int, want ...string) {
	t.Helper()
	script, err := filepath.Abs("pr-size.sh")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), script) //nolint:gosec // путь к скрипту из этой же папки
	cmd.Dir, cmd.Env = r.dir, slices.Concat(r.env, env)
	out, err := cmd.CombinedOutput()
	if exit := (*exec.ExitError)(nil); err != nil && !errors.As(err, &exit) {
		t.Fatal(err)
	}
	if got := cmd.ProcessState.ExitCode(); got != code {
		t.Errorf("код %d, нужен %d", got, code)
	}
	for _, s := range want {
		if !strings.Contains(string(out), s) {
			t.Errorf("в выводе нет %q", s)
		}
	}
	if t.Failed() {
		t.Logf("вывод:\n%s", out)
	}
}

// lines returns n different lines that start with prefix.
func lines(prefix string, n int) string {
	var b strings.Builder
	for i := range n {
		b.WriteString(prefix + strings.Repeat("x", i%7) + string(rune('a'+i%26)) + "\n")
	}
	return b.String()
}

func TestPRSizeLimit(t *testing.T) {
	t.Parallel()
	r := newGitRepo(t, map[string]string{"old.txt": lines("old", 1500)})
	r.commit(t, map[string]string{"old.txt": "", "docs/new.md": lines("new", 2500)})
	r.check(t, nil, 0, "изменено строк: 4000, предел 4000")

	r.commit(t, map[string]string{"small_test.go": "1\n"})
	r.check(t, nil, exitLarge, "изменено строк: 4001, предел 4000",
		"2500\t+2500 −0\tdocs/new.md\n  1500\t+0 −1500\told.txt\n  1\t+1 −0\tsmall_test.go\n", "Разбейте задачу")
}

func TestPRSizeNoChanges(t *testing.T) {
	t.Parallel()
	newGitRepo(t, nil).check(t, nil, 0, "изменено строк: 0,")
}

// A moved file counts only for its changed lines, whatever the user's git settings are.
func TestPRSizeRename(t *testing.T) {
	t.Parallel()
	a, b := lines("a", 5000), lines("b", 5000)
	r := newGitRepo(t, map[string]string{smallFile: a, "b.txt": b})
	r.git(t, "config", "diff.renames", "false")
	r.git(t, "config", "diff.renameLimit", "1")
	r.git(t, "rm", "-q", smallFile, "b.txt")
	r.commit(t, map[string]string{"dir/a.txt": a + "1\n", "dir/b.txt": b + "1\n2\n"})
	r.check(t, nil, 0, "изменено строк: 3,")
}

func TestPRSizeExcludedFiles(t *testing.T) {
	t.Parallel()
	big := lines("x", 5000)
	r := newGitRepo(t, nil)
	r.commit(t, map[string]string{
		"package-lock.json": big, "go.sum": big, "web/package-lock.json": big, "tools/go.sum": big,
		"my-go.sum": "1\n", "go.sum.txt": "1\n", "package.json": "1\n",
	})
	r.check(t, nil, 0, "изменено строк: 3,")
	// From a subfolder the whole pull request still counts.
	sub := &gitRepo{dir: filepath.Join(r.dir, "web"), env: r.env}
	sub.check(t, nil, 0, "изменено строк: 3,")
}

func TestPRSizeOddNames(t *testing.T) {
	t.Parallel()
	r := newGitRepo(t, nil)
	r.commit(t, map[string]string{
		"с пробелом.txt": lines("x", 4000), "tab\tname": "1\n", "line\n9999\t9999\tname": "1\n",
		`"quoted" $(touch pwned) \`: "1\n", "-rf": "1\n", ":(exclude)*": "1\n", "a => b": "1\n",
	})
	r.check(t, nil, exitLarge, "изменено строк: 4006,", "\tс пробелом.txt\n", `"line\n9999\t9999\tname"`)
	if _, err := os.Stat(filepath.Join(r.dir, "pwned")); err == nil {
		t.Error("имя файла выполнилось как команда")
	}
}

func TestPRSizeBinary(t *testing.T) {
	t.Parallel()
	r := newGitRepo(t, nil)
	r.commit(t, map[string]string{"image.png": "\x00" + lines("x", 5000), smallFile: "1\n"})
	r.check(t, nil, 0, "изменено строк: 1,")
}

// A pull request cannot hide text by calling it binary in .gitattributes.
func TestPRSizeIgnoresAttributes(t *testing.T) {
	t.Parallel()
	r := newGitRepo(t, nil)
	if exec.CommandContext(t.Context(), "git", "--attr-source=HEAD", "version").Run() != nil {
		t.Skip("git старше 2.41")
	}
	r.commit(t, map[string]string{".gitattributes": "*.txt binary\n", smallFile: lines("x", 4000)})
	r.check(t, nil, exitLarge, "изменено строк: 4001,")
}

// New commits in main do not count, also after they are merged into the branch.
func TestPRSizeMainMovesAhead(t *testing.T) {
	t.Parallel()
	r := newGitRepo(t, map[string]string{smallFile: "1\n"})
	r.commit(t, map[string]string{"pr.txt": "1\n2\n"})
	r.git(t, "checkout", "-q", "--detach", mainRef)
	r.commit(t, map[string]string{"main.txt": lines("x", 5000)})
	r.git(t, "update-ref", mainRef, "HEAD")
	r.check(t, []string{"PR_BASE=" + mainRef, "PR_HEAD=pr"}, 0, "изменено строк: 2,")

	r.git(t, "checkout", "-q", "pr")
	r.git(t, "merge", "-q", "--no-edit", mainRef)
	r.check(t, nil, 0, "изменено строк: 2,")
}

func TestPRSizeFailsWhenNotCounted(t *testing.T) {
	t.Parallel()
	r := newGitRepo(t, map[string]string{smallFile: "1\n"})
	r.commit(t, map[string]string{smallFile: "2\n"})
	const failed = "не удалось посчитать"
	r.check(t, []string{"PR_BASE=refs/remotes/origin/none"}, exitError, failed, "origin/none")
	r.check(t, []string{"PR_BASE="}, exitError, failed)
	r.check(t, []string{"PR_HEAD="}, exitError, failed)
	r.check(t, []string{"PR_HEAD=--all"}, exitError, failed)

	shallow := &gitRepo{dir: t.TempDir(), env: r.env}
	shallow.git(t, "clone", "-q", "--depth=1", "file://"+r.dir, ".")
	shallow.check(t, []string{"PR_BASE=HEAD"}, exitError, failed, "shallow")

	noRepo := &gitRepo{dir: t.TempDir(), env: r.env}
	noRepo.check(t, nil, exitError, failed)

	r.git(t, "checkout", "-q", "--orphan", "unrelated")
	r.commit(t, nil)
	r.check(t, nil, exitError, failed, "нет общего коммита")
}

// A git error in the count itself: the tree of the last commit is gone.
func TestPRSizeFailsOnGitError(t *testing.T) {
	t.Parallel()
	r := newGitRepo(t, map[string]string{smallFile: "1\n"})
	r.commit(t, map[string]string{smallFile: "2\n"})
	cmd := exec.CommandContext(t.Context(), "git", "rev-parse", "HEAD^{tree}")
	cmd.Dir, cmd.Env = r.dir, r.env
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	tree := strings.TrimSpace(string(out))
	if err := os.Remove(filepath.Join(r.dir, ".git", "objects", tree[:2], tree[2:])); err != nil {
		t.Fatal(err)
	}
	r.check(t, nil, exitError, "ошибка git diff-tree")
}
