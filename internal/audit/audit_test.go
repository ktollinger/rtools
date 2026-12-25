package audit

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestFormatSyncCell(t *testing.T) {
	cases := []struct {
		ahead  int
		behind int
		want   string
		level  Level
	}{
		{0, 0, "✓ :8323", LevelOK},
		{2, 0, "! ↑2", LevelWarn},
		{0, 3, "! ↓3", LevelWarn},
		{2, 1, "! ↑2 ↓1", LevelWarn},
	}
	for _, tc := range cases {
		got := formatSyncCell("✓ :8323", tc.ahead, tc.behind)
		if got.Text != tc.want || got.Level != tc.level {
			t.Errorf("formatSyncCell(%d,%d) = %+v, want {%q, %q}", tc.ahead, tc.behind, got, tc.want, tc.level)
		}
	}
}

func TestEvaluateRepoLocalGit(t *testing.T) {
	root := t.TempDir()
	repoDir := filepath.Join(root, "sample")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}

	runGit(t, repoDir, "init", "-b", "main")
	runGit(t, repoDir, "config", "user.email", "test@example.com")
	runGit(t, repoDir, "config", "user.name", "Test")
	if err := os.WriteFile(filepath.Join(repoDir, "go.mod"), []byte("module example.com/sample\n\ngo 1.24\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, repoDir, "add", ".")
	runGit(t, repoDir, "commit", "-m", "init")
	runGit(t, repoDir, "remote", "add", "emilka", "ssh://git@git.emilka.home:8323/kamil/sample.git")
	runGit(t, repoDir, "remote", "add", "icloud", "/tmp/old")
	// Create an untracked file to test dirty state
	if err := os.WriteFile(filepath.Join(repoDir, "dirty.txt"), []byte("wip"), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := DefaultConfig(root)
	cfg.ReposDir = root

	rep := EvaluateRepo(context.Background(), cfg, "sample", false)
	if rep.EmilkaCell.Text != "! chybí push -u" {
		t.Errorf("EmilkaCell = %+v, want '! chybí push -u'", rep.EmilkaCell)
	}
	if rep.GitHubCell.Text != "✗ chybí" {
		t.Errorf("GitHubCell = %+v, want '✗ chybí'", rep.GitHubCell)
	}
	if rep.WorktreeCell.Text != "! 1 změn" {
		t.Errorf("WorktreeCell = %+v, want '! 1 změn'", rep.WorktreeCell)
	}
	if rep.RuntimeCell.Text != "Go 1.24" {
		t.Errorf("RuntimeCell = %+v, want 'Go 1.24'", rep.RuntimeCell)
	}
	if len(rep.Warnings) != 1 {
		t.Errorf("expected 1 warning for legacy remote icloud, got %v", rep.Warnings)
	}
}

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, out)
	}
}
