package bundle

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"github.com/ktollinger/rtools/internal/audit"
	"github.com/ktollinger/rtools/internal/git"
	"github.com/ktollinger/rtools/internal/ui"
)

// Result describes the outcome of bundling one repository.
type Result struct {
	Repo    string
	File    string
	Size    int64
	Skipped bool
	Err     error
}

// Run creates .bundle backups for a single repository or all repositories when target == "--all".
func Run(ctx context.Context, w io.Writer, s ui.Style, cfg audit.Config, target string) error {
	if err := os.MkdirAll(cfg.BundleDir, 0o755); err != nil {
		return fmt.Errorf("nelze vytvořit cílovou složku %s: %w", cfg.BundleDir, err)
	}

	fmt.Fprintf(w, "%s %s\n", s.Color(s.Bold, "Cílová složka pro bundle zálohy (v iCloud Drive):"), cfg.BundleDir)

	var repos []string
	if target == "--all" {
		var err error
		repos, err = git.DiscoverRepos(cfg.ReposDir)
		if err != nil {
			return err
		}
	} else {
		dir := filepath.Join(cfg.ReposDir, target)
		if !git.IsRepo(dir) {
			return fmt.Errorf("repozitář '%s' nebyl nalezen", dir)
		}
		repos = []string{target}
	}

	results := make([]Result, len(repos))
	workers := runtime.NumCPU()
	if workers < 2 {
		workers = 2
	}
	if workers > 6 {
		workers = 6
	}
	if workers > len(repos) {
		workers = len(repos)
	}
	if workers == 0 {
		fmt.Fprintln(w, s.Color(s.Green, "✓ Zálohování do .bundle dokončeno!"))
		return nil
	}

	type job struct {
		idx  int
		repo string
	}
	jobs := make(chan job, len(repos))
	for i, r := range repos {
		jobs <- job{idx: i, repo: r}
	}
	close(jobs)

	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func() {
			defer wg.Done()
			for j := range jobs {
				results[j.idx] = bundleOne(ctx, cfg, j.repo)
			}
		}()
	}
	wg.Wait()

	var firstErr error
	for _, res := range results {
		switch {
		case res.Err != nil:
			fmt.Fprintf(w, "%s Chyba při zálohování '%s': %v\n", s.Color(s.Red, "✗"), res.Repo, res.Err)
			if firstErr == nil {
				firstErr = res.Err
			}
		case res.Skipped:
			fmt.Fprintf(w, "Přeskakuji '%s' (zatím nemá žádné commity).\n", res.Repo)
		default:
			fmt.Fprintf(w, "%s Vytvořena záloha: %s (%s)\n",
				s.Color(s.Green, "✓"),
				s.Color(s.Cyan, res.File),
				humanSize(res.Size),
			)
		}
	}

	if firstErr != nil {
		return firstErr
	}
	fmt.Fprintln(w, s.Color(s.Green, "✓ Zálohování do .bundle dokončeno!"))
	return nil
}

func bundleOne(ctx context.Context, cfg audit.Config, repo string) Result {
	dir := filepath.Join(cfg.ReposDir, repo)
	if !git.IsRepo(dir) {
		return Result{Repo: repo, Skipped: true}
	}
	if !git.HasCommits(ctx, dir) {
		return Result{Repo: repo, Skipped: true}
	}
	safeName := strings.ReplaceAll(repo, "/", "_")
	bundleFile := filepath.Join(cfg.BundleDir, safeName+".bundle")
	if err := git.CreateBundle(ctx, dir, bundleFile); err != nil {
		return Result{Repo: repo, File: bundleFile, Err: err}
	}
	var size int64
	if fi, err := os.Stat(bundleFile); err == nil {
		size = fi.Size()
	}
	return Result{Repo: repo, File: bundleFile, Size: size}
}

func humanSize(bytes int64) string {
	const (
		KB = 1024
		MB = 1024 * KB
		GB = 1024 * MB
	)
	switch {
	case bytes >= GB:
		return fmt.Sprintf("%.1fG", float64(bytes)/float64(GB))
	case bytes >= MB:
		return fmt.Sprintf("%.1fM", float64(bytes)/float64(MB))
	case bytes >= KB:
		return fmt.Sprintf("%.0fK", float64(bytes)/float64(KB))
	default:
		return fmt.Sprintf("%dB", bytes)
	}
}
