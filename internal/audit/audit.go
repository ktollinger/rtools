package audit

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"

	"github.com/ktollinger/rtools/internal/git"
	"github.com/ktollinger/rtools/internal/stack"
	"github.com/ktollinger/rtools/internal/ui"
)

// Config holds repository paths and audit standards.
type Config struct {
	ReposDir   string
	BundleDir  string
	GitHubUser string
	EmilkaHost string
	EmilkaPort string
	EmilkaUser string
}

// DefaultConfig returns the standard local configuration.
func DefaultConfig(homeDir string) Config {
	return Config{
		ReposDir:   filepath.Join(homeDir, "repos"),
		BundleDir:  filepath.Join(homeDir, "Documents", "backup", "git-bundles"),
		GitHubUser: "ktollinger",
		EmilkaHost: "emilka.home",
		EmilkaPort: "8323",
		EmilkaUser: "kamil",
	}
}

// Level represents the visual severity of a check or cell.
type Level string

const (
	LevelOK   Level = "ok"
	LevelWarn Level = "warn"
	LevelErr  Level = "error"
	LevelDim  Level = "dim"
	LevelNone Level = "none"
)

// Cell represents one formatted table cell.
type Cell struct {
	Text  string `json:"text"`
	Level Level  `json:"level"`
}

// CheckItem represents one line in the detail checklist.
type CheckItem struct {
	Symbol   string   `json:"symbol"`
	Level    Level    `json:"level"`
	Label    string   `json:"label"`
	Value    string   `json:"value"`
	Meta     string   `json:"meta,omitempty"`
	SubLines []string `json:"sub_lines,omitempty"`
}

// ActionItem represents a recommended remediation step in the detail view.
type ActionItem struct {
	Title    string   `json:"title"`
	Commands []string `json:"commands"`
}

// RepoReport holds the complete evaluated audit result for a single repo.
type RepoReport struct {
	Name          string         `json:"name"`
	Dir           string         `json:"dir"`
	Git           git.RepoStatus `json:"git"`
	Stack         stack.Info     `json:"stack"`
	EmilkaCell    Cell           `json:"emilka_cell"`
	GitHubCell    Cell           `json:"github_cell"`
	WorktreeCell  Cell           `json:"worktree_cell"`
	RuntimeCell   Cell           `json:"runtime_cell"`
	StackCell     Cell           `json:"stack_cell"`
	BranchesCell  Cell           `json:"branches_cell"`
	Warnings      []string       `json:"warnings,omitempty"`
	Checks        []CheckItem    `json:"checks,omitempty"`
	Actions       []ActionItem   `json:"actions,omitempty"`
	FetchError    string         `json:"fetch_error,omitempty"`
}

// SummaryReport holds the full overview across all repositories.
type SummaryReport struct {
	GlobalDefaultBranch string       `json:"global_default_branch"`
	ReposDir            string       `json:"repos_dir"`
	Fetched             bool         `json:"fetched"`
	Repos               []RepoReport `json:"repos"`
	Warnings            []string     `json:"warnings,omitempty"`
}

// EvaluateAll inspects all repositories in cfg.ReposDir concurrently.
func EvaluateAll(ctx context.Context, cfg Config, fetch bool) (SummaryReport, error) {
	repos, err := git.DiscoverRepos(cfg.ReposDir)
	if err != nil {
		return SummaryReport{}, err
	}

	report := SummaryReport{
		GlobalDefaultBranch: git.GlobalDefaultBranch(ctx),
		ReposDir:            cfg.ReposDir,
		Fetched:             fetch,
		Repos:               make([]RepoReport, len(repos)),
	}

	if len(repos) == 0 {
		return report, nil
	}

	workers := runtime.NumCPU() * 2
	if workers < 4 {
		workers = 4
	}
	if workers > 12 {
		workers = 12
	}
	if workers > len(repos) {
		workers = len(repos)
	}

	type job struct {
		idx  int
		name string
	}
	jobs := make(chan job, len(repos))
	for i, name := range repos {
		jobs <- job{idx: i, name: name}
	}
	close(jobs)

	var wg sync.WaitGroup
	wg.Add(workers)
	for w := 0; w < workers; w++ {
		go func() {
			defer wg.Done()
			for j := range jobs {
				report.Repos[j.idx] = EvaluateRepo(ctx, cfg, j.name, fetch)
			}
		}()
	}
	wg.Wait()

	for _, r := range report.Repos {
		report.Warnings = append(report.Warnings, r.Warnings...)
	}

	return report, nil
}

// EvaluateRepo audits a single repository (git + stack + rules).
func EvaluateRepo(ctx context.Context, cfg Config, repo string, fetch bool) RepoReport {
	dir := filepath.Join(cfg.ReposDir, repo)
	rep := RepoReport{
		Name: repo,
		Dir:  dir,
	}

	if fetch {
		if err := git.FetchAll(ctx, dir); err != nil {
			rep.FetchError = err.Error()
			rep.Warnings = append(rep.Warnings, fmt.Sprintf("%s: git fetch selhal (%v)", repo, err))
		}
	}

	st, _ := git.Inspect(ctx, dir)
	si := stack.Inspect(dir)
	rep.Git = st
	rep.Stack = si

	repoBase := filepath.Base(repo)
	expectedEmilka := fmt.Sprintf("ssh://git@git.%s:%s/%s/%s.git", cfg.EmilkaHost, cfg.EmilkaPort, cfg.EmilkaUser, repoBase)
	expectedGitHub := fmt.Sprintf("git@github.com:%s/%s.git", cfg.GitHubUser, repoBase)

	// 1. Main branch warnings + detail check
	switch {
	case st.HasMain && !st.HasMaster:
		rep.Checks = append(rep.Checks, CheckItem{
			Symbol: "✓", Level: LevelOK, Label: "Hlavní větev:",
			Value: "main", Meta: fmt.Sprintf("(aktivní větev: %s)", st.CurrentBranch),
		})
	case st.HasMaster && !st.HasMain:
		rep.Warnings = append(rep.Warnings, fmt.Sprintf("%s: hlavní větev je 'master' (doporučeno přejmenovat na 'main')", repo))
		rep.Checks = append(rep.Checks, CheckItem{
			Symbol: "!", Level: LevelWarn, Label: "Hlavní větev:",
			Value: "stále používá 'master' (nutno přejmenovat na 'main')",
		})
		rep.Actions = append(rep.Actions, ActionItem{
			Title: "Přejmenovat hlavní větev z 'master' na 'main' a nahrát do Gitea",
			Commands: []string{
				"git branch -m master main",
				"git push -u emilka main",
				fmt.Sprintf("# Poté v Gitea přepni Default Branch na 'main': https://git.%s:8443/%s/%s/settings/branches", cfg.EmilkaHost, cfg.EmilkaUser, repoBase),
				"git push emilka --delete master",
				"git remote set-head emilka main",
			},
		})
	case st.HasMain && st.HasMaster:
		rep.Warnings = append(rep.Warnings, fmt.Sprintf("%s: existují současně větve 'main' i 'master' (doporučeno smazat 'master')", repo))
		rep.Checks = append(rep.Checks, CheckItem{
			Symbol: "!", Level: LevelWarn, Label: "Hlavní větev:",
			Value: "existují současně 'main' i 'master' (nutno smazat 'master')",
		})
		rep.Actions = append(rep.Actions, ActionItem{
			Title: "Smazat duplicitní starou větev 'master'",
			Commands: []string{
				"git branch -d master",
				"git push origin --delete master 2>/dev/null || git push emilka --delete master 2>/dev/null || true",
			},
		})
	default:
		rep.Warnings = append(rep.Warnings, fmt.Sprintf("%s: nenalezena hlavní větev 'main' (aktivní: '%s')", repo, st.CurrentBranch))
		rep.Checks = append(rep.Checks, CheckItem{
			Symbol: "✗", Level: LevelErr, Label: "Hlavní větev:",
			Value: "nenalezena větev 'main' ani 'master'",
		})
	}

	// 2. Primary remote 'emilka'
	portToken := ":" + cfg.EmilkaPort + "/"
	emilkaURL, hasEmilka := st.Remotes["emilka"]
	origURL, hasOrigin := st.Remotes["origin"]

	switch {
	case hasEmilka:
		switch {
		case strings.Contains(emilkaURL, portToken):
			rep.Checks = append(rep.Checks, CheckItem{
				Symbol: "✓", Level: LevelOK, Label: "Primární remote (emilka):",
				Value: "nastaven", Meta: "(" + emilkaURL + ")",
			})
			switch {
			case strings.HasPrefix(st.TargetUpstream, "emilka/"):
				rep.EmilkaCell = formatSyncCell("✓ :"+cfg.EmilkaPort, st.UpstreamAhead, st.UpstreamBehind)
			case st.TargetUpstream != "":
				upRemote := strings.SplitN(st.TargetUpstream, "/", 2)[0]
				rep.EmilkaCell = Cell{Text: "! up: " + upRemote, Level: LevelWarn}
			default:
				rep.EmilkaCell = Cell{Text: "! chybí push -u", Level: LevelWarn}
			}
		case strings.Contains(emilkaURL, ":8322/"):
			rep.EmilkaCell = Cell{Text: "! port :8322", Level: LevelWarn}
			rep.Checks = append(rep.Checks, CheckItem{
				Symbol: "!", Level: LevelWarn, Label: "Primární remote (emilka):",
				Value: "používá starý port :8322", Meta: "(" + emilkaURL + ")",
			})
			newURL := strings.Replace(emilkaURL, ":8322/", portToken, 1)
			rep.Actions = append(rep.Actions, ActionItem{
				Title:    "Přepnout port u remote 'emilka' z 8322 na " + cfg.EmilkaPort,
				Commands: []string{fmt.Sprintf(`git remote set-url emilka "%s"`, newURL)},
			})
		default:
			rep.EmilkaCell = Cell{Text: "! jiná URL", Level: LevelWarn}
			rep.Checks = append(rep.Checks, CheckItem{
				Symbol: "!", Level: LevelWarn, Label: "Primární remote (emilka):",
				Value: "nestandardní URL", Meta: "(" + emilkaURL + ")",
			})
		}
	case hasOrigin && strings.Contains(origURL, cfg.EmilkaHost):
		if strings.Contains(origURL, portToken) {
			rep.EmilkaCell = Cell{Text: "! jako origin", Level: LevelWarn}
		} else if strings.Contains(origURL, ":8322/") {
			rep.EmilkaCell = Cell{Text: "! port :8322", Level: LevelWarn}
		} else {
			rep.EmilkaCell = Cell{Text: "! jiná URL", Level: LevelWarn}
		}
		rep.Checks = append(rep.Checks, CheckItem{
			Symbol: "!", Level: LevelWarn, Label: "Primární remote (emilka):",
			Value: "pojmenován jako 'origin' místo 'emilka'", Meta: "(" + origURL + ")",
		})
		rep.Actions = append(rep.Actions, ActionItem{
			Title: fmt.Sprintf("Přejmenovat remote 'origin' na 'emilka' (port %s)", cfg.EmilkaPort),
			Commands: []string{
				"git remote rename origin emilka",
				fmt.Sprintf(`git remote set-url emilka "%s"`, expectedEmilka),
			},
		})
	default:
		rep.EmilkaCell = Cell{Text: "✗ chybí", Level: LevelErr}
		rep.Checks = append(rep.Checks, CheckItem{
			Symbol: "✗", Level: LevelErr, Label: "Primární remote (emilka):",
			Value: "chybí",
		})
		rep.Actions = append(rep.Actions, ActionItem{
			Title: "Vytvořit repozitář v Gitea a přidat primární remote 'emilka'",
			Commands: []string{
				fmt.Sprintf(`git remote add emilka "%s"`, expectedEmilka),
				"git push -u emilka main",
			},
		})
	}

	// 3. Upstream tracking of main (detail view)
	if st.HasMain {
		switch {
		case st.TargetUpstream == "emilka/main":
			if st.UpstreamAhead == 0 && st.UpstreamBehind == 0 {
				rep.Checks = append(rep.Checks, CheckItem{
					Symbol: "✓", Level: LevelOK, Label: "Tracking větve main:",
					Value: "navázán na emilka/main (v synchronizaci)",
				})
			} else {
				rep.Checks = append(rep.Checks, CheckItem{
					Symbol: "!", Level: LevelWarn, Label: "Tracking větve main:",
					Value: fmt.Sprintf("navázán na emilka/main (napřed: %d, pozadu: %d)", st.UpstreamAhead, st.UpstreamBehind),
				})
				if st.UpstreamAhead > 0 {
					rep.Actions = append(rep.Actions, ActionItem{
						Title:    fmt.Sprintf("Odeslat nepushnuté lokální commity (%d) do emilka", st.UpstreamAhead),
						Commands: []string{"git push emilka main"},
					})
				}
				if st.UpstreamBehind > 0 {
					rep.Actions = append(rep.Actions, ActionItem{
						Title:    fmt.Sprintf("Stáhnout nové commity (%d) z emilka", st.UpstreamBehind),
						Commands: []string{"git pull emilka main"},
					})
				}
			}
		case st.TargetUpstream != "":
			rep.Checks = append(rep.Checks, CheckItem{
				Symbol: "!", Level: LevelWarn, Label: "Tracking větve main:",
				Value: fmt.Sprintf("trackuje '%s' místo 'emilka/main'", st.TargetUpstream),
			})
			if hasEmilka {
				rep.Actions = append(rep.Actions, ActionItem{
					Title:    "Přepnout primární tracking větve 'main' na 'emilka/main'",
					Commands: []string{"git push -u emilka main"},
				})
			}
		default:
			rep.Checks = append(rep.Checks, CheckItem{
				Symbol: "!", Level: LevelWarn, Label: "Tracking větve main:",
				Value: "není nastaven (chybí první 'git push -u emilka main')",
			})
			if hasEmilka {
				rep.Actions = append(rep.Actions, ActionItem{
					Title:    "Nahrát větev 'main' do 'emilka' a nastavit ji jako primární upstream",
					Commands: []string{"git push -u emilka main"},
				})
			}
		}
	}

	// 4. Secondary remote 'github'
	ghURL, hasGH := st.Remotes["github"]
	switch {
	case hasGH:
		switch {
		case len(st.GitHubRefs) == 0:
			rep.GitHubCell = Cell{Text: "! chybí push", Level: LevelWarn}
			rep.Checks = append(rep.Checks, CheckItem{
				Symbol: "!", Level: LevelWarn, Label: "Sekundární remote (github):",
				Value: "nastaven, ale dosud neproběhl žádný push!", Meta: "(" + ghURL + ")",
			})
			rep.Actions = append(rep.Actions, ActionItem{
				Title:    fmt.Sprintf("Nahrát hlavní větev '%s' na GitHub do stínového repozitáře", st.TargetBranch),
				Commands: []string{"git push github " + st.TargetBranch},
			})
		case st.GitHubHasTarget:
			rep.GitHubCell = formatSyncCell("✓ github", st.GitHubAhead, st.GitHubBehind)
			switch {
			case st.GitHubAhead == 0 && st.GitHubBehind == 0:
				rep.Checks = append(rep.Checks, CheckItem{
					Symbol: "✓", Level: LevelOK, Label: "Sekundární remote (github):",
					Value: fmt.Sprintf("nastaven a v synchronizaci (github/%s)", st.TargetBranch), Meta: "(" + ghURL + ")",
				})
			case st.GitHubAhead > 0 && st.GitHubBehind == 0:
				rep.Checks = append(rep.Checks, CheckItem{
					Symbol: "!", Level: LevelWarn, Label: "Sekundární remote (github):",
					Value: fmt.Sprintf("lokální větev je napřed o %d commitů (chybí push)", st.GitHubAhead), Meta: "(" + ghURL + ")",
				})
				rep.Actions = append(rep.Actions, ActionItem{
					Title:    fmt.Sprintf("Odeslat nepushnuté commity (%d) na GitHub", st.GitHubAhead),
					Commands: []string{"git push github " + st.TargetBranch},
				})
			case st.GitHubBehind > 0 && st.GitHubAhead == 0:
				rep.Checks = append(rep.Checks, CheckItem{
					Symbol: "!", Level: LevelWarn, Label: "Sekundární remote (github):",
					Value: fmt.Sprintf("lokální větev je pozadu o %d commitů za GitHubem", st.GitHubBehind), Meta: "(" + ghURL + ")",
				})
				rep.Actions = append(rep.Actions, ActionItem{
					Title:    "Stáhnout nové commity z GitHubu",
					Commands: []string{"git pull github " + st.TargetBranch},
				})
			default:
				rep.Checks = append(rep.Checks, CheckItem{
					Symbol: "!", Level: LevelWarn, Label: "Sekundární remote (github):",
					Value: fmt.Sprintf("větve divergovaly (napřed: %d, pozadu: %d)", st.GitHubAhead, st.GitHubBehind), Meta: "(" + ghURL + ")",
				})
			}
		default:
			rep.GitHubCell = Cell{Text: "! chybí " + st.TargetBranch, Level: LevelWarn}
			rep.Checks = append(rep.Checks, CheckItem{
				Symbol: "!", Level: LevelWarn, Label: "Sekundární remote (github):",
				Value: fmt.Sprintf("větev '%s' na GitHubu chybí", st.TargetBranch), Meta: "(" + ghURL + ")",
			})
			rep.Actions = append(rep.Actions, ActionItem{
				Title:    fmt.Sprintf("Odeslat větev '%s' na GitHub", st.TargetBranch),
				Commands: []string{"git push github " + st.TargetBranch},
			})
		}
	case hasOrigin && strings.Contains(origURL, "github.com"):
		rep.GitHubCell = Cell{Text: "! jako origin", Level: LevelWarn}
		rep.Checks = append(rep.Checks, CheckItem{
			Symbol: "!", Level: LevelWarn, Label: "Sekundární remote (github):",
			Value: "pojmenován jako 'origin' místo 'github'", Meta: "(" + origURL + ")",
		})
		rep.Actions = append(rep.Actions, ActionItem{
			Title:    "Přejmenovat GitHub remote z 'origin' na 'github'",
			Commands: []string{"git remote rename origin github"},
		})
	default:
		rep.GitHubCell = Cell{Text: "✗ chybí", Level: LevelErr}
		rep.Checks = append(rep.Checks, CheckItem{
			Symbol: "✗", Level: LevelErr, Label: "Sekundární remote (github):",
			Value: "chybí", Meta: "(přidat až po auditu citlivých dat)",
		})
		rep.Actions = append(rep.Actions, ActionItem{
			Title: "Přidat sekundární remote 'github' (po kontrole citlivých dat)",
			Commands: []string{
				"rtools --scan-secrets " + repo,
				"# Po vytvoření soukromého repozitáře na GitHubu:",
				fmt.Sprintf(`git remote add github "%s"`, expectedGitHub),
				"git push github main",
			},
		})
	}

	// 5. Legacy remotes (icloud, gitea_old, emilka_old)
	var legacy []string
	for _, lr := range []string{"icloud", "gitea_old", "emilka_old"} {
		if _, ok := st.Remotes[lr]; ok {
			legacy = append(legacy, lr)
		}
	}
	sort.Strings(legacy)
	if len(legacy) == 0 {
		rep.Checks = append(rep.Checks, CheckItem{
			Symbol: "✓", Level: LevelOK, Label: "Zastaralé remoty:",
			Value: "žádné (čisté)",
		})
	} else {
		rep.Warnings = append(rep.Warnings, fmt.Sprintf("%s: zastaralé remoty (%s)", repo, strings.Join(legacy, " ")))
		rep.Checks = append(rep.Checks, CheckItem{
			Symbol: "!", Level: LevelWarn, Label: "Zastaralé remoty:",
			Value: "nalezeny: " + strings.Join(legacy, " "),
		})
		cmds := make([]string, 0, len(legacy))
		for _, lr := range legacy {
			cmds = append(cmds, "git remote remove "+lr)
		}
		rep.Actions = append(rep.Actions, ActionItem{
			Title:    fmt.Sprintf("Odstranit zastaralé remoty (%s)", strings.Join(legacy, " ")),
			Commands: cmds,
		})
	}

	// 6. .git/config hygiene
	if st.HasLegacyVSCodeMergeBase {
		rep.Checks = append(rep.Checks, CheckItem{
			Symbol: "!", Level: LevelWarn, Label: "Konfigurace (.git/config):",
			Value: "obsahuje osiřelé odkazy 'vscode-merge-base = .../master'",
		})
		rep.Actions = append(rep.Actions, ActionItem{
			Title: "Vyčistit osiřelé záznamy vscode-merge-base v .git/config",
			Commands: []string{
				"git config --unset-all branch.main.vscode-merge-base 2>/dev/null || true",
				"git config --unset-all branch.master.vscode-merge-base 2>/dev/null || true",
			},
		})
	} else {
		rep.Checks = append(rep.Checks, CheckItem{
			Symbol: "✓", Level: LevelOK, Label: "Konfigurace (.git/config):",
			Value: "čistá",
		})
	}

	// 7. Working tree
	if len(st.DirtyFiles) == 0 {
		rep.WorktreeCell = Cell{Text: "✓ čistý", Level: LevelOK}
		rep.Checks = append(rep.Checks, CheckItem{
			Symbol: "✓", Level: LevelOK, Label: "Pracovní strom:",
			Value: "čistý (žádné rozpracované soubory)",
		})
	} else {
		rep.WorktreeCell = Cell{Text: fmt.Sprintf("! %d změn", len(st.DirtyFiles)), Level: LevelWarn}
		rep.Checks = append(rep.Checks, CheckItem{
			Symbol: "!", Level: LevelWarn, Label: "Pracovní strom:",
			Value:    fmt.Sprintf("%d necommitnutých změn:", len(st.DirtyFiles)),
			SubLines: st.DirtyFiles,
		})
	}

	// 8. RUNTIME & STACK cells
	rtText := ui.Truncate(si.RuntimeSummary, 17)
	rtLevel := LevelNone
	if rtText == "—" {
		rtLevel = LevelDim
	}
	rep.RuntimeCell = Cell{Text: rtText, Level: rtLevel}

	stText := ui.Truncate(si.StackSummary, 34)
	stLevel := LevelNone
	if stText == "—" {
		stLevel = LevelDim
	}
	rep.StackCell = Cell{Text: stText, Level: stLevel}

	// 9. Extra local branches
	if len(st.ExtraBranches) == 0 {
		rep.BranchesCell = Cell{Text: "✓ žádné", Level: LevelOK}
		rep.Checks = append(rep.Checks, CheckItem{
			Symbol: "✓", Level: LevelOK, Label: "Další lokální větve:",
			Value: "žádné (čistý trunk)",
		})
	} else {
		ordered := make([]string, 0, len(st.ExtraBranches))
		curInExtra := false
		for _, b := range st.ExtraBranches {
			if b == st.CurrentBranch {
				curInExtra = true
				break
			}
		}
		if curInExtra {
			ordered = append(ordered, "*"+st.CurrentBranch)
			for _, b := range st.ExtraBranches {
				if b != st.CurrentBranch {
					ordered = append(ordered, b)
				}
			}
		} else {
			ordered = append(ordered, st.ExtraBranches...)
		}
		joined := strings.Join(ordered, ", ")
		rep.BranchesCell = Cell{Text: ui.Truncate(joined, 26), Level: LevelWarn}
		rep.Checks = append(rep.Checks, CheckItem{
			Symbol: "!", Level: LevelWarn, Label: "Další lokální větve:",
			Value: strings.Join(st.ExtraBranches, ", "),
			Meta:  "(v trunk-based signál rozpracované práce)",
		})
	}

	return rep
}

func formatSyncCell(okText string, ahead, behind int) Cell {
	switch {
	case ahead == 0 && behind == 0:
		return Cell{Text: okText, Level: LevelOK}
	case ahead > 0 && behind == 0:
		return Cell{Text: fmt.Sprintf("! ↑%d", ahead), Level: LevelWarn}
	case behind > 0 && ahead == 0:
		return Cell{Text: fmt.Sprintf("! ↓%d", behind), Level: LevelWarn}
	default:
		return Cell{Text: fmt.Sprintf("! ↑%d ↓%d", ahead, behind), Level: LevelWarn}
	}
}

func levelColor(s ui.Style, lvl Level) string {
	switch lvl {
	case LevelOK:
		return s.Green
	case LevelWarn:
		return s.Yellow
	case LevelErr:
		return s.Red
	case LevelDim:
		return s.Dim
	default:
		return ""
	}
}

// RenderSummary prints the overview table matching cli-output-formatting standards.
func RenderSummary(w io.Writer, s ui.Style, report SummaryReport) {
	fmt.Fprintf(w, "%s %s\n\n",
		s.Color(s.Bold, "Globální init.defaultBranch:"),
		s.Color(s.Green, report.GlobalDefaultBranch),
	)

	fmt.Fprint(w, s.Bold)
	s.PrintCell(w, 15, "", "REPOZITÁŘ")
	fmt.Fprint(w, " │ ")
	s.PrintCell(w, 15, "", "EMILKA (:8323)")
	fmt.Fprint(w, " │ ")
	s.PrintCell(w, 13, "", "GITHUB")
	fmt.Fprint(w, " │ ")
	s.PrintCell(w, 11, "", "PRAC. STROM")
	fmt.Fprint(w, " │ ")
	s.PrintCell(w, 17, "", "RUNTIME")
	fmt.Fprint(w, " │ ")
	s.PrintCell(w, 34, "", "STACK")
	fmt.Fprint(w, " │ ")
	s.PrintCell(w, 26, "", "DALŠÍ VĚTVE")
	fmt.Fprintf(w, "%s\n", s.Reset)

	fmt.Fprintln(w, "────────────────┼─────────────────┼───────────────┼─────────────┼───────────────────┼────────────────────────────────────┼───────────────────────────")

	for _, r := range report.Repos {
		s.PrintCell(w, 15, s.Cyan, ui.Truncate(r.Name, 15))
		fmt.Fprint(w, " │ ")
		s.PrintCell(w, 15, levelColor(s, r.EmilkaCell.Level), r.EmilkaCell.Text)
		fmt.Fprint(w, " │ ")
		s.PrintCell(w, 13, levelColor(s, r.GitHubCell.Level), r.GitHubCell.Text)
		fmt.Fprint(w, " │ ")
		s.PrintCell(w, 11, levelColor(s, r.WorktreeCell.Level), r.WorktreeCell.Text)
		fmt.Fprint(w, " │ ")
		s.PrintCell(w, 17, levelColor(s, r.RuntimeCell.Level), r.RuntimeCell.Text)
		fmt.Fprint(w, " │ ")
		s.PrintCell(w, 34, levelColor(s, r.StackCell.Level), r.StackCell.Text)
		fmt.Fprint(w, " │ ")
		s.PrintCell(w, 26, levelColor(s, r.BranchesCell.Level), r.BranchesCell.Text)
		fmt.Fprintln(w)
	}

	if len(report.Warnings) > 0 {
		fmt.Fprintln(w)
		fmt.Fprintln(w, s.Color(s.Yellow+s.Bold, "! Upozornění (detail viz rtools <repo>):"))
		for _, warn := range report.Warnings {
			fmt.Fprintf(w, "  %s %s\n", s.Color(s.Yellow, "!"), warn)
		}
	}

	fmt.Fprintln(w)
	fmt.Fprintln(w, s.Color(s.Bold, "Další příkazy:"))
	fmt.Fprintf(w, "  • Detail a příkazy pro repo:  %s               (např. rtools qf)\n", s.Color(s.Cyan, "rtools <repo>"))
	fmt.Fprintf(w, "  • Aktualizovat remote refs:   %s               (paralelní git fetch --all --prune)\n", s.Color(s.Cyan, "rtools --fetch"))
	fmt.Fprintf(w, "  • Audit citlivých dat:        %s (před nahráním na GitHub)\n", s.Color(s.Cyan, "rtools --scan-secrets <repo>"))
	fmt.Fprintf(w, "  • Záloha do .bundle souboru:  %s (do ~/Documents/backup/git-bundles)\n", s.Color(s.Cyan, "rtools --bundle <repo|--all>"))
}

// RenderDetail prints the detailed audit view for a single repository.
func RenderDetail(w io.Writer, s ui.Style, rep RepoReport) {
	rule := ui.Rule(80)
	fmt.Fprintln(w, rule)
	fmt.Fprintf(w, "%s %s %s\n",
		s.Color(s.Bold, "AUDIT REPOZITÁŘE:"),
		s.Color(s.Cyan+s.Bold, rep.Name),
		s.Color(s.Dim, "("+rep.Dir+")"),
	)
	fmt.Fprintln(w, rule)
	fmt.Fprintln(w)
	fmt.Fprintln(w, s.Color(s.Bold, "KONTROLNÍ SEZNAM (STAV):"))

	for _, c := range rep.Checks {
		col := levelColor(s, c.Level)
		val := s.Color(col, c.Value)
		if c.Meta != "" {
			val += " " + s.Color(s.Dim, c.Meta)
		}
		s.PrintCheck(w, col, c.Symbol, c.Label, val)
		for _, sub := range c.SubLines {
			fmt.Fprintf(w, "      %s\n", s.Color(s.Dim, sub))
		}
	}

	fmt.Fprintln(w)
	fmt.Fprintln(w, s.Color(s.Bold, "TECHNOLOGIE / STACK:"))
	techRows := rep.Stack.DetailRows()
	if len(techRows) == 0 {
		s.PrintCheck(w, s.Dim, "•", "Detekce:", s.Color(s.Dim, "— (ne-kódový nebo nerozpoznaný repozitář)"))
	} else {
		for _, tr := range techRows {
			val := tr.Value
			if tr.Meta != "" {
				val += " " + s.Color(s.Dim, tr.Meta)
			}
			s.PrintCheck(w, s.Cyan, "•", tr.Label, val)
		}
	}

	fmt.Fprintln(w)
	fmt.Fprintln(w, rule)
	if len(rep.Actions) == 0 {
		fmt.Fprintln(w, s.Color(s.Green+s.Bold, "✓ VŠE JE V POŘÁDKU! Tento repozitář nevyžaduje žádnou akci."))
	} else {
		fmt.Fprintln(w, s.Color(s.Yellow+s.Bold, fmt.Sprintf("! CO JE POTŘEBA UDĚLAT (%d kroků):", len(rep.Actions))))
		fmt.Fprintln(w, rule)
		fmt.Fprintln(w)
		fmt.Fprintf(w, "  %s\n", s.Color(s.Dim, "# 0. Přepnutí do složky repozitáře:"))
		fmt.Fprintf(w, "  %s\n", s.Color(s.Cyan, fmt.Sprintf(`cd "%s"`, rep.Dir)))

		for i, act := range rep.Actions {
			fmt.Fprintln(w)
			fmt.Fprintf(w, "  %s\n", s.Color(s.Yellow+s.Bold, fmt.Sprintf("%d. %s:", i+1, act.Title)))
			for _, cmd := range act.Commands {
				if strings.HasPrefix(cmd, "#") {
					fmt.Fprintf(w, "  %s\n", s.Color(s.Dim, cmd))
				} else {
					fmt.Fprintf(w, "  %s\n", s.Color(s.Cyan, cmd))
				}
			}
		}
	}
	fmt.Fprintln(w, rule)
	fmt.Fprintln(w)
}

// RenderJSON encodes v as indented JSON to w.
func RenderJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}
