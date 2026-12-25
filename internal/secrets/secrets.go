package secrets

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/ktollinger/rtools/internal/audit"
	"github.com/ktollinger/rtools/internal/git"
	"github.com/ktollinger/rtools/internal/ui"
)

var reSensitiveFile = regexp.MustCompile(`(?i)(\.env($|\.)|\.sql$|\.dump$|\.csv$|\.key$|\.pem$|\.p12$|\.pfx$|\.jks$|\.keystore$|\.db$|\.sqlite|secret|password|heslo|export|vypis|credential|id_rsa)`)

const secretKeywordPattern = `(password|passwd|secret|api_key|private_key|jdbc:postgresql|Authorization:[[:space:]]*token|IBAN|CZ[0-9]{2}[0-9]{16,20})`

type blobEntry struct {
	size int64
	path string
}

// Run performs a 4-stage security audit of a repository's Git history before GitHub publication.
func Run(ctx context.Context, w io.Writer, s ui.Style, cfg audit.Config, repo string) error {
	dir := filepath.Join(cfg.ReposDir, repo)
	if !git.IsRepo(dir) {
		return fmt.Errorf("repozitář '%s' nebyl nalezen", dir)
	}

	rule := ui.Rule(80)
	fmt.Fprintln(w, rule)
	fmt.Fprintf(w, "%s %s\n",
		s.Color(s.Bold, "BEZPEČNOSTNÍ AUDIT HISTORIE PŘED GITHUBEM:"),
		s.Color(s.Cyan+s.Bold, repo),
	)
	fmt.Fprintln(w, rule)

	// 1. Sensitive filenames in history
	fmt.Fprintln(w, s.Color(s.Bold, "1. Hledám potenciálně citlivé soubory v celé historii commitů (.env, .sql, .dump, .csv, .key, .pem, .p12, .db, hesla)..."))
	sensitiveFiles := findSensitiveFiles(ctx, dir)
	if len(sensitiveFiles) == 0 {
		fmt.Fprintf(w, "   %s\n", s.Color(s.Green, "✓ Žádné podezřelé názvy souborů v historii nalezeny nebyly."))
	} else {
		fmt.Fprintf(w, "   %s\n", s.Color(s.Yellow, "! V historii Gitu byly nalezeny tyto soubory (i pokud jsou dnes smazané, v commitech zůstávají):"))
		for _, f := range sensitiveFiles {
			fmt.Fprintf(w, "      - %s\n", f)
		}
	}

	// 2. Top 10 largest blobs
	fmt.Fprintln(w)
	fmt.Fprintln(w, s.Color(s.Bold, "2. Hledám 10 největších souborů v historii (často zapomenuté databázové dumpy, archivy nebo exporty)..."))
	blobs := findLargestBlobs(ctx, dir, 10)
	for _, b := range blobs {
		fmt.Fprintf(w, "      %8.1f KB  %s\n", float64(b.size)/1024.0, b.path)
	}

	// 3. Sensitive keywords in commit diffs
	fmt.Fprintln(w)
	fmt.Fprintln(w, s.Color(s.Bold, "3. Hledám klíčová slova v obsahu commitů (password, passwd, secret, token, jdbc:, IBAN, číslo účtu)..."))
	matches := findSecretCommits(ctx, dir)
	if len(matches) == 0 {
		fmt.Fprintf(w, "   %s\n", s.Color(s.Green, "✓ Žádné zjevné výskyty hesel nebo tokenů nebyly nalezeny."))
	} else {
		fmt.Fprintf(w, "   %s\n", s.Color(s.Yellow, "! Commity, ve kterých se měnily řádky s citlivými klíčovými slovy (nejnovějších 25):"))
		for _, m := range matches {
			fmt.Fprintf(w, "      %s\n", m)
		}
		fmt.Fprintln(w)
		fmt.Fprintf(w, "   Pro prohlédnutí konkrétního commitu spusť: %s\n",
			s.Color(s.Cyan, fmt.Sprintf(`git -C "%s" show <hash>`, dir)),
		)
	}

	// 4. gitleaks deep scan
	fmt.Fprintln(w)
	if gitleaksPath, err := exec.LookPath("gitleaks"); err == nil {
		fmt.Fprintln(w, s.Color(s.Bold, "4. Spouštím hloubkový sken pomocí 'gitleaks'..."))
		cmd := exec.CommandContext(ctx, gitleaksPath, "detect", "--source", dir, "--no-banner", "-v")
		cmd.Stdout = w
		cmd.Stderr = w
		_ = cmd.Run()
	} else {
		fmt.Fprintln(w, "Tip: Pro profesionální přepsání/vyčištění historie před nahráním na GitHub lze použít:")
		fmt.Fprintln(w, "  brew install git-filter-repo gitleaks")
		fmt.Fprintln(w, "  # Příklad trvalého vymazání souboru z celé historie:")
		fmt.Fprintln(w, "  git filter-repo --path <cesta/k/souboru.sql> --invert-paths")
	}
	fmt.Fprintln(w)
	return nil
}

func findSensitiveFiles(ctx context.Context, dir string) []string {
	out, err := git.Run(ctx, dir, "log", "--all", "--full-history", "--pretty=format:", "--name-only")
	if err != nil || out == "" {
		return nil
	}
	seen := make(map[string]bool)
	var files []string
	for _, line := range strings.Split(out, "\n") {
		f := strings.TrimSpace(line)
		if f == "" || seen[f] {
			continue
		}
		if reSensitiveFile.MatchString(f) {
			seen[f] = true
			files = append(files, f)
		}
	}
	sort.Strings(files)
	return files
}

func findLargestBlobs(ctx context.Context, dir string, limit int) []blobEntry {
	revCmd := exec.CommandContext(ctx, "git", "-C", dir, "rev-list", "--objects", "--all")
	revOut, err := revCmd.Output()
	if err != nil || len(revOut) == 0 {
		return nil
	}

	catCmd := exec.CommandContext(ctx, "git", "-C", dir, "cat-file", "--batch-check=%(objecttype) %(objectname) %(objectsize) %(rest)")
	catCmd.Stdin = bytes.NewReader(revOut)
	catOut, err := catCmd.Output()
	if err != nil {
		return nil
	}

	var blobs []blobEntry
	scanner := bufio.NewScanner(bytes.NewReader(catOut))
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "blob ") {
			continue
		}
		// Format: blob <hash> <size> <path...>
		parts := strings.SplitN(line, " ", 4)
		if len(parts) < 3 {
			continue
		}
		sz, err := strconv.ParseInt(parts[2], 10, 64)
		if err != nil {
			continue
		}
		path := ""
		if len(parts) == 4 {
			path = parts[3]
		}
		blobs = append(blobs, blobEntry{size: sz, path: path})
	}

	sort.Slice(blobs, func(i, j int) bool {
		if blobs[i].size != blobs[j].size {
			return blobs[i].size > blobs[j].size
		}
		return blobs[i].path < blobs[j].path
	})
	if len(blobs) > limit {
		blobs = blobs[:limit]
	}
	return blobs
}

func findSecretCommits(ctx context.Context, dir string) []string {
	out, err := git.Run(ctx, dir, "log", "--all", "-G"+secretKeywordPattern, "--oneline", "-n", "25")
	if err != nil || out == "" {
		return nil
	}
	var lines []string
	for _, line := range strings.Split(out, "\n") {
		if strings.TrimSpace(line) != "" {
			lines = append(lines, line)
		}
	}
	return lines
}
