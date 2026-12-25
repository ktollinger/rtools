package git

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

var reLegacyVSCode = regexp.MustCompile(`vscode-merge-base\s*=\s*.*master`)

// RepoStatus captures the local Git state of a single repository.
type RepoStatus struct {
	HasMain                  bool              `json:"has_main"`
	HasMaster                bool              `json:"has_master"`
	TargetBranch             string            `json:"target_branch"`
	CurrentBranch            string            `json:"current_branch"`
	Branches                 []string          `json:"branches"`
	ExtraBranches            []string          `json:"extra_branches"`
	Remotes                  map[string]string `json:"remotes"`
	TargetUpstream           string            `json:"target_upstream,omitempty"`
	UpstreamAhead            int               `json:"upstream_ahead"`
	UpstreamBehind           int               `json:"upstream_behind"`
	GitHubRefs               []string          `json:"github_refs,omitempty"`
	GitHubHasTarget          bool              `json:"github_has_target"`
	GitHubAhead              int               `json:"github_ahead"`
	GitHubBehind             int               `json:"github_behind"`
	DirtyFiles               []string          `json:"dirty_files,omitempty"`
	HasLegacyVSCodeMergeBase bool              `json:"has_legacy_vscode_merge_base"`
}

// Run executes git in dir and returns trimmed stdout.
func Run(ctx context.Context, dir string, args ...string) (string, error) {
	fullArgs := make([]string, 0, len(args)+2)
	if dir != "" {
		fullArgs = append(fullArgs, "-C", dir)
	}
	fullArgs = append(fullArgs, args...)

	cmd := exec.CommandContext(ctx, "git", fullArgs...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git %s: %w (%s)", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimRight(stdout.String(), "\r\n"), nil
}

// DiscoverRepos returns sorted names of immediate subdirectories in reposDir
// that contain a .git directory or file.
func DiscoverRepos(reposDir string) ([]string, error) {
	entries, err := os.ReadDir(reposDir)
	if err != nil {
		return nil, err
	}
	var repos []string
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		gitPath := filepath.Join(reposDir, e.Name(), ".git")
		if _, err := os.Stat(gitPath); err == nil {
			repos = append(repos, e.Name())
		}
	}
	sort.Strings(repos)
	return repos, nil
}

// IsRepo reports whether dir contains a .git directory or file.
func IsRepo(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, ".git"))
	return err == nil
}

// GlobalDefaultBranch reads git's global init.defaultBranch setting.
func GlobalDefaultBranch(ctx context.Context) string {
	out, err := Run(ctx, "", "config", "--global", "--get", "init.defaultBranch")
	if err != nil || strings.TrimSpace(out) == "" {
		return "nenastaveno"
	}
	return strings.TrimSpace(out)
}

// FetchAll runs git fetch --all --prune --quiet in dir.
func FetchAll(ctx context.Context, dir string) error {
	_, err := Run(ctx, dir, "fetch", "--all", "--prune", "--quiet")
	return err
}

// HasCommits reports whether HEAD points to a valid commit.
func HasCommits(ctx context.Context, dir string) bool {
	_, err := Run(ctx, dir, "rev-parse", "--verify", "HEAD")
	return err == nil
}

// CreateBundle writes a full --all Git bundle to outPath.
func CreateBundle(ctx context.Context, dir, outPath string) error {
	_, err := Run(ctx, dir, "bundle", "create", outPath, "--all")
	return err
}

// Inspect collects all local Git metadata for a repository without hitting the network.
func Inspect(ctx context.Context, dir string) (RepoStatus, error) {
	st := RepoStatus{
		Remotes: make(map[string]string),
	}

	// 1. Local branches
	if out, err := Run(ctx, dir, "for-each-ref", "--format=%(refname:short)", "refs/heads/"); err == nil && out != "" {
		for _, line := range strings.Split(out, "\n") {
			b := strings.TrimSpace(line)
			if b == "" {
				continue
			}
			st.Branches = append(st.Branches, b)
			switch b {
			case "main":
				st.HasMain = true
			case "master":
				st.HasMaster = true
			default:
				st.ExtraBranches = append(st.ExtraBranches, b)
			}
		}
	}

	if st.HasMain {
		st.TargetBranch = "main"
	} else {
		st.TargetBranch = "master"
	}

	// 2. Current branch
	cur, err := Run(ctx, dir, "branch", "--show-current")
	if err != nil || strings.TrimSpace(cur) == "" {
		cur, _ = Run(ctx, dir, "symbolic-ref", "--short", "HEAD")
	}
	cur = strings.TrimSpace(cur)
	if cur == "" {
		cur = "main"
	}
	st.CurrentBranch = cur

	// 3. Remotes (fetch URLs)
	if out, err := Run(ctx, dir, "remote", "-v"); err == nil && out != "" {
		for _, line := range strings.Split(out, "\n") {
			fields := strings.Fields(line)
			if len(fields) < 2 {
				continue
			}
			name, url := fields[0], fields[1]
			if _, exists := st.Remotes[name]; !exists || (len(fields) >= 3 && fields[2] == "(fetch)") {
				st.Remotes[name] = url
			}
		}
	}

	// 4. Target branch upstream & ahead/behind
	if st.HasMain || st.HasMaster {
		if up, err := Run(ctx, dir, "rev-parse", "--abbrev-ref", st.TargetBranch+"@{upstream}"); err == nil {
			up = strings.TrimSpace(up)
			st.TargetUpstream = up
			if up != "" {
				st.UpstreamBehind, st.UpstreamAhead = revListCounts(ctx, dir, up+"..."+st.TargetBranch)
			}
		}
	}

	// 5. GitHub remote refs & ahead/behind
	if _, hasGH := st.Remotes["github"]; hasGH {
		if out, err := Run(ctx, dir, "for-each-ref", "--format=%(refname:short)", "refs/remotes/github/"); err == nil && out != "" {
			targetRef := "github/" + st.TargetBranch
			for _, line := range strings.Split(out, "\n") {
				ref := strings.TrimSpace(line)
				if ref == "" {
					continue
				}
				st.GitHubRefs = append(st.GitHubRefs, ref)
				if ref == targetRef {
					st.GitHubHasTarget = true
				}
			}
			if st.GitHubHasTarget && (st.HasMain || st.HasMaster) {
				st.GitHubBehind, st.GitHubAhead = revListCounts(ctx, dir, targetRef+"..."+st.TargetBranch)
			}
		}
	}

	// 6. Working tree status
	if out, err := Run(ctx, dir, "status", "--porcelain"); err == nil && out != "" {
		for _, line := range strings.Split(out, "\n") {
			if line != "" {
				st.DirtyFiles = append(st.DirtyFiles, line)
			}
		}
	}

	// 7. Check .git/config for orphaned vscode-merge-base = .../master
	if cfgBytes, err := os.ReadFile(filepath.Join(dir, ".git", "config")); err == nil {
		st.HasLegacyVSCodeMergeBase = reLegacyVSCode.Match(cfgBytes)
	}

	return st, nil
}

func revListCounts(ctx context.Context, dir, spec string) (behind, ahead int) {
	out, err := Run(ctx, dir, "rev-list", "--left-right", "--count", spec)
	if err != nil {
		return 0, 0
	}
	fields := strings.Fields(out)
	if len(fields) != 2 {
		return 0, 0
	}
	b, err1 := strconv.Atoi(fields[0])
	a, err2 := strconv.Atoi(fields[1])
	if err1 != nil || err2 != nil {
		return 0, 0
	}
	return b, a
}
