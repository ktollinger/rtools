package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/ktollinger/rtools/internal/audit"
	"github.com/ktollinger/rtools/internal/bundle"
	"github.com/ktollinger/rtools/internal/git"
	"github.com/ktollinger/rtools/internal/secrets"
	"github.com/ktollinger/rtools/internal/ui"
)

var version = "dev"

type cliOptions struct {
	mode        string // "", "status", "detail", "bundle", "scan-secrets", "help", "version"
	target      string
	fetch       bool
	jsonOut     bool
	noColor     bool
	reposDir    string
	bundleDir   string
	githubUser  string
}

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	home, err := os.UserHomeDir()
	if err != nil {
		fmt.Fprintf(os.Stderr, "✗ Nelze určit domovský adresář: %v\n", err)
		return 1
	}

	cfg := audit.DefaultConfig(home)
	if v := os.Getenv("RTOOLS_REPOS_DIR"); v != "" {
		cfg.ReposDir = expandHome(v, home)
	}
	if v := os.Getenv("RTOOLS_BUNDLE_DIR"); v != "" {
		cfg.BundleDir = expandHome(v, home)
	}
	if v := os.Getenv("RTOOLS_GITHUB_USER"); v != "" {
		cfg.GitHubUser = v
	}

	opts, err := parseArgs(args)
	if err != nil {
		fmt.Fprintf(os.Stderr, "✗ %v\n", err)
		return 1
	}

	if opts.reposDir != "" {
		cfg.ReposDir = expandHome(opts.reposDir, home)
	}
	if opts.bundleDir != "" {
		cfg.BundleDir = expandHome(opts.bundleDir, home)
	}
	if opts.githubUser != "" {
		cfg.GitHubUser = opts.githubUser
	}

	style := ui.NewStyle(opts.noColor, os.Stdout)
	ctx := context.Background()

	switch opts.mode {
	case "help":
		printHelp(style)
		return 0

	case "version":
		fmt.Printf("rtools %s\n", version)
		return 0

	case "bundle":
		if err := bundle.Run(ctx, os.Stdout, style, cfg, opts.target); err != nil {
			fmt.Fprintf(os.Stderr, "%s %v\n", style.Color(style.Red, "✗"), err)
			return 1
		}
		return 0

	case "scan-secrets":
		if err := secrets.Run(ctx, os.Stdout, style, cfg, opts.target); err != nil {
			fmt.Fprintf(os.Stderr, "%s %v\n", style.Color(style.Red, "✗"), err)
			return 1
		}
		return 0

	case "detail":
		dir := filepath.Join(cfg.ReposDir, opts.target)
		if !git.IsRepo(dir) {
			fmt.Fprintf(os.Stderr, "%s Repozitář '%s' nebyl nalezen.\n", style.Color(style.Red, "✗"), dir)
			return 1
		}
		rep := audit.EvaluateRepo(ctx, cfg, opts.target, opts.fetch)
		if opts.jsonOut {
			if err := audit.RenderJSON(os.Stdout, rep); err != nil {
				fmt.Fprintf(os.Stderr, "✗ Chyba JSON výstupu: %v\n", err)
				return 1
			}
			return 0
		}
		audit.RenderDetail(os.Stdout, style, rep)
		return 0

	default: // summary / --status
		summary, err := audit.EvaluateAll(ctx, cfg, opts.fetch)
		if err != nil {
			fmt.Fprintf(os.Stderr, "%s Nelze načíst repozitáře z '%s': %v\n", style.Color(style.Red, "✗"), cfg.ReposDir, err)
			return 1
		}
		if opts.jsonOut {
			if err := audit.RenderJSON(os.Stdout, summary); err != nil {
				fmt.Fprintf(os.Stderr, "✗ Chyba JSON výstupu: %v\n", err)
				return 1
			}
			return 0
		}
		audit.RenderSummary(os.Stdout, style, summary)
		return 0
	}
}

func parseArgs(args []string) (cliOptions, error) {
	var opts cliOptions
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "-h" || arg == "--help":
			opts.mode = "help"
			return opts, nil
		case arg == "-v" || arg == "--version":
			opts.mode = "version"
			return opts, nil
		case arg == "--status":
			if opts.mode == "" {
				opts.mode = "status"
			}
		case arg == "--fetch":
			opts.fetch = true
		case arg == "--json":
			opts.jsonOut = true
		case arg == "--no-color":
			opts.noColor = true
		case arg == "--dir":
			if i+1 >= len(args) {
				return opts, fmt.Errorf("chybí hodnota pro --dir")
			}
			i++
			opts.reposDir = args[i]
		case strings.HasPrefix(arg, "--dir="):
			opts.reposDir = strings.TrimPrefix(arg, "--dir=")
		case arg == "--bundle":
			if i+1 >= len(args) {
				return opts, fmt.Errorf("použití: rtools --bundle <repo|--all>")
			}
			i++
			opts.mode = "bundle"
			opts.target = args[i]
		case arg == "--scan-secrets":
			if i+1 >= len(args) {
				return opts, fmt.Errorf("použití: rtools --scan-secrets <repo>")
			}
			i++
			opts.mode = "scan-secrets"
			opts.target = args[i]
		case strings.HasPrefix(arg, "-"):
			return opts, fmt.Errorf("neznámý přepínač '%s' (zkus rtools --help)", arg)
		default:
			if opts.target == "" {
				opts.mode = "detail"
				opts.target = arg
			} else {
				return opts, fmt.Errorf("neočekávaný argument '%s'", arg)
			}
		}
	}
	return opts, nil
}

func expandHome(path, home string) string {
	if path == "~" {
		return home
	}
	if strings.HasPrefix(path, "~/") {
		return filepath.Join(home, path[2:])
	}
	return path
}

func printHelp(s ui.Style) {
	rule := ui.Rule(80)
	fmt.Println(rule)
	fmt.Printf("%s – Diagnostický a auditovací nástroj pro Git repozitáře\n", s.Color(s.Bold, "rtools"))
	fmt.Println(rule)
	fmt.Println()
	fmt.Println(s.Color(s.Bold, "POUŽITÍ:"))
	fmt.Printf("  %s                        Přehledová tabulka všech repozitářů v ~/repos\n", s.Color(s.Cyan, "rtools"))
	fmt.Printf("  %s                 Detailní audit repozitáře a akční kroky\n", s.Color(s.Cyan, "rtools <repo>"))
	fmt.Printf("  %s  Záloha do Git bundle (do iCloud Drive)\n", s.Color(s.Cyan, "rtools --bundle <repo|--all>"))
	fmt.Printf("  %s  Bezpečnostní audit historie před nahráním na GitHub\n", s.Color(s.Cyan, "rtools --scan-secrets <repo>"))
	fmt.Println()
	fmt.Println(s.Color(s.Bold, "VOLITELNÉ PŘEPÍNAČE:"))
	fmt.Printf("  %s                         Paralelní git fetch --all --prune před auditem\n", s.Color(s.Cyan, "--fetch"))
	fmt.Printf("  %s                          Strojově čitelný JSON výstup (přehled / detail)\n", s.Color(s.Cyan, "--json"))
	fmt.Printf("  %s                      Vypne ANSI barvy (respektuje i NO_COLOR)\n", s.Color(s.Cyan, "--no-color"))
	fmt.Printf("  %s                    Přepíše kořenovou složku repozitářů (env: RTOOLS_REPOS_DIR)\n", s.Color(s.Cyan, "--dir <cesta>"))
	fmt.Printf("  %s                       Zobrazí verzi binárky\n", s.Color(s.Cyan, "--version"))
	fmt.Println()
}
