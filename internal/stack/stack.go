package stack

import (
	"encoding/json"
	"encoding/xml"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

var skipDirs = map[string]bool{
	".git": true, "node_modules": true, "dist": true, "build": true,
	"target": true, ".venv": true, "venv": true, "__pycache__": true,
	".next": true, ".nuxt": true, ".astro": true, ".output": true,
	".gradle": true, ".idea": true, ".vscode": true, "coverage": true,
	".cache": true, "out": true, "vendor": true, "public": true,
	"assets": true, "images": true, "img": true, ".obsidian": true,
	".svelte-kit": true, ".turbo": true,
}

var nodeLTS = map[string]string{
	"argon": "4", "boron": "6", "carbon": "8", "dubnium": "10",
	"erbium": "12", "fermium": "14", "gallium": "16", "hydrogen": "18",
	"iron": "20", "jod": "22", "krypton": "24",
}

var (
	reOldJDK          = regexp.MustCompile(`\b1\.([6789])\b`)
	reMinorVer        = regexp.MustCompile(`(\d+\.\d+)`)
	reDigits          = regexp.MustCompile(`\d+`)
	rePropRef         = regexp.MustCompile(`^\$\{([^}]+)\}$`)
	rePomJDKFallback  = regexp.MustCompile(`<(?:java\.version|maven\.compiler\.release|maven\.compiler\.source)>\s*([^<$\s]+)\s*<`)
	reSdkmanJava      = regexp.MustCompile(`(?m)^\s*java\s*=\s*(\S+)`)
	rePyRequires      = regexp.MustCompile(`requires-python\s*=\s*["']([^"']+)["']`)
	reGoModVersion    = regexp.MustCompile(`(?m)^go\s+(\d+\.\d+)`)
	reCargoRustVer    = regexp.MustCompile(`(?m)^\s*rust-version\s*=\s*["']([^"']+)["']`)
	reCargoEdition    = regexp.MustCompile(`(?m)^\s*edition\s*=\s*["']([^"']+)["']`)
	reGradleSBVer     = regexp.MustCompile(`org\.springframework\.boot['"]?\s*(?:\)\s*)?version\s*['"]([^'"]+)['"]`)
	reGradleJDKPats   = []*regexp.Regexp{
		regexp.MustCompile(`JavaLanguageVersion\.of\(\s*(\d+)\s*\)`),
		regexp.MustCompile(`jvmToolchain\(\s*(\d+)\s*\)`),
		regexp.MustCompile(`JavaVersion\.VERSION_(\d+(?:_\d+)?)`),
		regexp.MustCompile(`sourceCompatibility\s*=?\s*['"]?(\d+(?:\.\d+)?)['"]?`),
	}
)

// RuntimeInfo stores a detected runtime version and where it was found.
type RuntimeInfo struct {
	Version string `json:"version"`
	Source  string `json:"source"`
}

// DetailRow represents one formatted row in the detail TECHNOLOGIE / STACK section.
type DetailRow struct {
	Label string `json:"label"`
	Value string `json:"value"`
	Meta  string `json:"meta,omitempty"`
}

// Info holds the full detected technology stack for a repository.
type Info struct {
	RuntimeSummary string                 `json:"runtime_summary"`
	StackSummary   string                 `json:"stack_summary"`
	Runtimes       map[string]RuntimeInfo `json:"runtimes,omitempty"`
	Frameworks     map[string]string      `json:"frameworks,omitempty"`
	Bundlers       map[string]string      `json:"bundlers,omitempty"`
	PkgManagers    map[string]string      `json:"pkg_managers,omitempty"`
	BuildTools     map[string]string      `json:"build_tools,omitempty"`
	Secondary      map[string]string      `json:"secondary,omitempty"`
	LightTypes     []string               `json:"light_types,omitempty"`
	Subprojects    []string               `json:"subprojects,omitempty"`

	hasBinScripts bool
	mdCount       int
	codeCount     int
}

// MajorVer extracts a major (or major.minor) version from a raw version string.
func MajorVer(raw string, allowMinor, isJDK bool) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	low := strings.ToLower(s)
	if low == "*" || low == "latest" || low == "next" ||
		strings.HasPrefix(low, "workspace:") || strings.HasPrefix(low, "catalog:") {
		return ""
	}
	for name, num := range nodeLTS {
		if strings.Contains(low, name) {
			return num
		}
	}
	if isJDK {
		if m := reOldJDK.FindStringSubmatch(s); len(m) == 2 {
			return m[1]
		}
	}
	if allowMinor {
		if m := reMinorVer.FindStringSubmatch(s); len(m) == 2 {
			return m[1]
		}
	}
	if m := reDigits.FindString(s); m != "" {
		return m
	}
	return ""
}

func verTuple(raw string) []int {
	matches := reDigits.FindAllString(raw, 3)
	if len(matches) == 0 {
		return []int{0}
	}
	out := make([]int, 0, len(matches))
	for _, m := range matches {
		n, _ := strconv.Atoi(m)
		out = append(out, n)
	}
	return out
}

func verGreater(a, b string) bool {
	ta, tb := verTuple(a), verTuple(b)
	n := len(ta)
	if len(tb) > n {
		n = len(tb)
	}
	for i := 0; i < n; i++ {
		va, vb := 0, 0
		if i < len(ta) {
			va = ta[i]
		}
		if i < len(tb) {
			vb = tb[i]
		}
		if va != vb {
			return va > vb
		}
	}
	return false
}

func bestVer(existing, candidate string) string {
	if existing == "" {
		return candidate
	}
	if candidate == "" {
		return existing
	}
	if verGreater(candidate, existing) {
		return candidate
	}
	return existing
}

func readText(path string, maxBytes int64) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxBytes))
	if err != nil {
		return ""
	}
	return string(data)
}

type walkDir struct {
	abs   string
	rel   string
	files []string
}

func walkLimited(root string, maxDepth int) []walkDir {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return nil
	}
	type frame struct {
		path  string
		depth int
	}
	visited := make(map[string]bool)
	stack := []frame{{path: absRoot, depth: 0}}
	var result []walkDir

	for len(stack) > 0 {
		cur := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		visited[cur.path] = true

		entries, err := os.ReadDir(cur.path)
		if err != nil {
			continue
		}
		var files []string
		var dirs []string
		for _, e := range entries {
			if e.Type()&os.ModeSymlink != 0 {
				continue
			}
			name := e.Name()
			if e.IsDir() {
				if cur.depth < maxDepth && !skipDirs[name] && !strings.HasPrefix(name, ".") {
					dirs = append(dirs, filepath.Join(cur.path, name))
				}
			} else if e.Type().IsRegular() {
				files = append(files, name)
			}
		}
		rel, err := filepath.Rel(absRoot, cur.path)
		if err != nil || rel == "." {
			rel = ""
		}
		result = append(result, walkDir{abs: cur.path, rel: rel, files: files})

		sort.Strings(dirs)
		for i := len(dirs) - 1; i >= 0; i-- {
			stack = append(stack, frame{path: dirs[i], depth: cur.depth + 1})
		}
	}

	// Quarkus Quinoa / Java webui standard subdir (depth 3)
	webui := filepath.Join(absRoot, "src", "main", "webui")
	if !visited[webui] {
		if entries, err := os.ReadDir(webui); err == nil {
			var files []string
			for _, e := range entries {
				if e.Type().IsRegular() && e.Type()&os.ModeSymlink == 0 {
					files = append(files, e.Name())
				}
			}
			result = append(result, walkDir{
				abs:   webui,
				rel:   filepath.Join("src", "main", "webui"),
				files: files,
			})
		}
	}

	return result
}

type jvmParseResult struct {
	jdk        string
	frameworks map[string]string
	tools      map[string]string
}

type pomProject struct {
	Parent struct {
		ArtifactID string `xml:"artifactId"`
		Version    string `xml:"version"`
	} `xml:"parent"`
	Properties struct {
		Entries []pomProp `xml:",any"`
	} `xml:"properties"`
}

type pomProp struct {
	XMLName xml.Name
	Value   string `xml:",chardata"`
}

func parsePom(path string) jvmParseResult {
	res := jvmParseResult{
		frameworks: make(map[string]string),
		tools:      make(map[string]string),
	}
	text := readText(path, 200000)
	if text == "" {
		return res
	}

	props := make(map[string]string)
	var proj pomProject
	if err := xml.Unmarshal([]byte(text), &proj); err == nil {
		for _, p := range proj.Properties.Entries {
			v := strings.TrimSpace(p.Value)
			if v != "" {
				props[p.XMLName.Local] = v
			}
		}
		if strings.Contains(proj.Parent.ArtifactID, "spring-boot") {
			res.frameworks["Spring"] = strings.TrimSpace(proj.Parent.Version)
		}
		resolve := func(val string) string {
			val = strings.TrimSpace(val)
			if val == "" {
				return ""
			}
			if m := rePropRef.FindStringSubmatch(val); len(m) == 2 {
				if resolved, ok := props[m[1]]; ok {
					return resolved
				}
			}
			return val
		}
		for _, key := range []string{"java.version", "maven.compiler.release", "maven.compiler.source", "maven.compiler.target", "jdk.version"} {
			if raw, ok := props[key]; ok {
				v := resolve(raw)
				if MajorVer(v, false, true) != "" {
					res.jdk = v
					break
				}
			}
		}
		if v, ok := props["spring-boot.version"]; ok {
			if _, exists := res.frameworks["Spring"]; !exists {
				res.frameworks["Spring"] = resolve(v)
			}
		}
		if v, ok := props["quarkus.platform.version"]; ok {
			res.frameworks["Quarkus"] = resolve(v)
		}
	}

	if res.jdk == "" {
		if m := rePomJDKFallback.FindStringSubmatch(text); len(m) == 2 {
			res.jdk = m[1]
		}
	}
	if strings.Contains(text, "spring-boot") {
		if _, ok := res.frameworks["Spring"]; !ok {
			res.frameworks["Spring"] = ""
		}
	}
	if strings.Contains(text, "io.quarkus") {
		if _, ok := res.frameworks["Quarkus"]; !ok {
			res.frameworks["Quarkus"] = ""
		}
	}
	if strings.Contains(text, "io.micronaut") {
		if _, ok := res.frameworks["Micronaut"]; !ok {
			res.frameworks["Micronaut"] = ""
		}
	}
	if strings.Contains(text, "junit-jupiter") {
		res.tools["JUnit 5"] = ""
	}
	return res
}

func parseGradle(path string) jvmParseResult {
	res := jvmParseResult{
		frameworks: make(map[string]string),
		tools:      make(map[string]string),
	}
	text := readText(path, 200000)
	if text == "" {
		return res
	}
	for _, pat := range reGradleJDKPats {
		if m := pat.FindStringSubmatch(text); len(m) == 2 {
			res.jdk = strings.ReplaceAll(m[1], "_", ".")
			break
		}
	}
	if m := reGradleSBVer.FindStringSubmatch(text); len(m) == 2 {
		res.frameworks["Spring"] = m[1]
	} else if strings.Contains(text, "org.springframework.boot") {
		res.frameworks["Spring"] = ""
	}
	if strings.Contains(text, "io.quarkus") {
		res.frameworks["Quarkus"] = ""
	}
	if strings.Contains(text, "io.micronaut") {
		res.frameworks["Micronaut"] = ""
	}
	if strings.Contains(text, "androidApplication") || strings.Contains(text, "com.android.application") || strings.Contains(text, "compileSdk") {
		res.frameworks["Android"] = ""
	}
	if strings.Contains(text, "kotlinCompose") || strings.Contains(text, "compose.ui") || strings.Contains(text, "androidx.compose") {
		res.frameworks["Compose"] = ""
	}
	if strings.Contains(text, "org.jetbrains.kotlin") || strings.Contains(text, "libs.plugins.kotlin") {
		res.tools["Kotlin"] = ""
	}
	return res
}

// Inspect scans repoDir (root + up to 2 directory levels, plus src/main/webui)
// and detects runtimes, frameworks, bundlers, package managers, and tooling.
func Inspect(repoDir string) Info {
	runtimes := make(map[string]RuntimeInfo)
	frameworks := make(map[string]string)
	bundlers := make(map[string]string)
	pkgManagers := make(map[string]string)
	buildTools := make(map[string]string)
	secondary := make(map[string]string)
	lightSet := make(map[string]bool)
	subprojSet := make(map[string]bool)

	var (
		hasNodePkg    bool
		hasJavaProj   bool
		hasPyProj     bool
		hasGoProj     bool
		hasGoCmd      bool
		hasRustProj   bool
		hasBash       bool
		hasZsh        bool
		hasPyScripts  bool
		hasBinScripts bool
		hasDocker     bool
		mdCount       int
		codeCount     int
	)

	if st, err := os.Stat(filepath.Join(repoDir, ".obsidian")); err == nil && st.IsDir() {
		lightSet["Obsidian"] = true
	}

	setRuntime := func(name, ver, src string) {
		cur, exists := runtimes[name]
		if !exists {
			runtimes[name] = RuntimeInfo{Version: ver, Source: src}
			return
		}
		if (cur.Version == "" && ver != "") || (ver != "" && cur.Version != "" && verGreater(ver, cur.Version)) {
			runtimes[name] = RuntimeInfo{Version: ver, Source: src}
		}
	}

	addVer := func(m map[string]string, name, ver string) {
		if existing, exists := m[name]; exists {
			m[name] = bestVer(existing, ver)
		} else {
			m[name] = ver
		}
	}

	firstLine := func(path string) string {
		txt := strings.TrimSpace(readText(path, 200))
		if txt == "" {
			return ""
		}
		if idx := strings.IndexByte(txt, '\n'); idx >= 0 {
			return strings.TrimSpace(txt[:idx])
		}
		return txt
	}

	for _, w := range walkLimited(repoDir, 2) {
		fset := make(map[string]bool, len(w.files))
		for _, fn := range w.files {
			fset[fn] = true
		}
		prefix := ""
		if w.rel != "" {
			prefix = filepath.ToSlash(w.rel) + "/"
		}
		if w.rel == "cmd" || strings.HasPrefix(filepath.ToSlash(w.rel), "cmd/") {
			hasGoCmd = true
		}

		// Runtime version files
		if fset[".java-version"] {
			if v := firstLine(filepath.Join(w.abs, ".java-version")); v != "" {
				setRuntime("JDK", v, prefix+".java-version")
			}
		}
		if fset[".sdkmanrc"] {
			txt := readText(filepath.Join(w.abs, ".sdkmanrc"), 2000)
			if m := reSdkmanJava.FindStringSubmatch(txt); len(m) == 2 {
				setRuntime("JDK", m[1], prefix+".sdkmanrc")
			}
		}
		if fset[".nvmrc"] {
			if v := firstLine(filepath.Join(w.abs, ".nvmrc")); v != "" {
				setRuntime("Node", v, prefix+".nvmrc")
			}
		}
		if fset[".node-version"] {
			if v := firstLine(filepath.Join(w.abs, ".node-version")); v != "" {
				setRuntime("Node", v, prefix+".node-version")
			}
		}
		if fset[".python-version"] {
			if v := firstLine(filepath.Join(w.abs, ".python-version")); v != "" {
				setRuntime("Py", v, prefix+".python-version")
			}
		}
		if fset[".tool-versions"] {
			txt := readText(filepath.Join(w.abs, ".tool-versions"), 2000)
			for _, line := range strings.Split(txt, "\n") {
				parts := strings.Fields(line)
				if len(parts) < 2 {
					continue
				}
				switch parts[0] {
				case "java":
					setRuntime("JDK", parts[1], prefix+".tool-versions")
				case "nodejs", "node":
					setRuntime("Node", parts[1], prefix+".tool-versions")
				case "python":
					setRuntime("Py", parts[1], prefix+".tool-versions")
				case "golang", "go":
					setRuntime("Go", parts[1], prefix+".tool-versions")
				case "rust":
					setRuntime("Rust", parts[1], prefix+".tool-versions")
				}
			}
		}

		// Java: Maven / Gradle
		if fset["pom.xml"] {
			hasJavaProj = true
			if w.rel != "" {
				subprojSet[filepath.ToSlash(w.rel)] = true
			}
			addVer(buildTools, "Maven", "")
			pom := parsePom(filepath.Join(w.abs, "pom.xml"))
			if pom.jdk != "" {
				setRuntime("JDK", pom.jdk, prefix+"pom.xml")
			}
			for k, v := range pom.frameworks {
				addVer(frameworks, k, v)
			}
			for k, v := range pom.tools {
				addVer(secondary, k, v)
			}
		}
		for _, gf := range []string{"build.gradle", "build.gradle.kts"} {
			if fset[gf] {
				hasJavaProj = true
				if w.rel != "" {
					subprojSet[filepath.ToSlash(w.rel)] = true
				}
				addVer(buildTools, "Gradle", "")
				gr := parseGradle(filepath.Join(w.abs, gf))
				if gr.jdk != "" {
					setRuntime("JDK", gr.jdk, prefix+gf)
				}
				for k, v := range gr.frameworks {
					addVer(frameworks, k, v)
				}
				for k, v := range gr.tools {
					addVer(secondary, k, v)
				}
			}
		}

		// Node: lockfiles & package.json
		if fset["pnpm-lock.yaml"] || fset["pnpm-workspace.yaml"] {
			addVer(pkgManagers, "pnpm", "")
		}
		if fset["bun.lockb"] || fset["bun.lock"] {
			addVer(pkgManagers, "bun", "")
		}
		if fset["yarn.lock"] {
			addVer(pkgManagers, "yarn", "")
		}
		if fset["package-lock.json"] {
			addVer(pkgManagers, "npm", "")
		}

		if fset["package.json"] {
			hasNodePkg = true
			if w.rel != "" {
				subprojSet[filepath.ToSlash(w.rel)] = true
			}
			var pkg struct {
				Engines        map[string]string `json:"engines"`
				Volta          map[string]string `json:"volta"`
				PackageManager string            `json:"packageManager"`
				Dependencies   map[string]string `json:"dependencies"`
				DevDeps        map[string]string `json:"devDependencies"`
				PeerDeps       map[string]string `json:"peerDependencies"`
			}
			if err := json.Unmarshal([]byte(readText(filepath.Join(w.abs, "package.json"), 200000)), &pkg); err == nil {
				if v := pkg.Engines["node"]; v != "" {
					setRuntime("Node", v, prefix+"package.json")
				}
				if v := pkg.Volta["node"]; v != "" {
					setRuntime("Node", v, prefix+"package.json")
				}
				if idx := strings.IndexByte(pkg.PackageManager, '@'); idx > 0 {
					pmName := pkg.PackageManager[:idx]
					pmVer := pkg.PackageManager[idx+1:]
					if plus := strings.IndexByte(pmVer, '+'); plus >= 0 {
						pmVer = pmVer[:plus]
					}
					switch pmName {
					case "pnpm", "npm", "yarn", "bun":
						addVer(pkgManagers, pmName, pmVer)
					}
				}

				deps := make(map[string]string)
				for _, sec := range []map[string]string{pkg.PeerDeps, pkg.DevDeps, pkg.Dependencies} {
					for k, v := range sec {
						deps[k] = v
					}
				}

				fwMap := [][2]string{
					{"@angular/core", "Angular"},
					{"nuxt", "Nuxt"},
					{"vue", "Vue"},
					{"next", "Next"},
					{"react", "React"},
					{"svelte", "Svelte"},
					{"astro", "Astro"},
					{"@11ty/eleventy", "11ty"},
					{"@slidev/cli", "Slidev"},
					{"vitepress", "VitePress"},
					{"@nestjs/core", "NestJS"},
					{"fastify", "Fastify"},
					{"hono", "Hono"},
					{"express", "Express"},
				}
				for _, kv := range fwMap {
					if v, ok := deps[kv[0]]; ok {
						addVer(frameworks, kv[1], v)
					}
				}

				bundlerMap := [][2]string{
					{"vite", "Vite"},
					{"webpack", "Webpack"},
					{"esbuild", "esbuild"},
					{"rollup", "Rollup"},
				}
				for _, kv := range bundlerMap {
					if v, ok := deps[kv[0]]; ok {
						addVer(bundlers, kv[1], v)
					}
				}

				secMap := [][2]string{
					{"typescript", "TypeScript"},
					{"tailwindcss", "Tailwind CSS"},
					{"vitest", "Vitest"},
					{"jest", "Jest"},
					{"@playwright/test", "Playwright"},
					{"playwright", "Playwright"},
					{"cypress", "Cypress"},
					{"pinia", "Pinia"},
					{"vue-router", "Vue Router"},
					{"eslint", "ESLint"},
					{"prettier", "Prettier"},
					{"prisma", "Prisma"},
					{"drizzle-orm", "Drizzle"},
					{"storybook", "Storybook"},
				}
				for _, kv := range secMap {
					if v, ok := deps[kv[0]]; ok {
						addVer(secondary, kv[1], v)
					}
				}
			}
		}

		// Python
		if fset["pyproject.toml"] {
			hasPyProj = true
			if w.rel != "" {
				subprojSet[filepath.ToSlash(w.rel)] = true
			}
			txt := readText(filepath.Join(w.abs, "pyproject.toml"), 200000)
			if m := rePyRequires.FindStringSubmatch(txt); len(m) == 2 {
				setRuntime("Py", m[1], prefix+"pyproject.toml")
			}
			low := strings.ToLower(txt)
			for _, kv := range [][2]string{{"fastapi", "FastAPI"}, {"django", "Django"}, {"flask", "Flask"}} {
				if strings.Contains(low, kv[0]) {
					addVer(frameworks, kv[1], "")
				}
			}
			if strings.Contains(low, "pytest") {
				addVer(secondary, "pytest", "")
			}
		}
		if fset["requirements.txt"] {
			hasPyProj = true
			low := strings.ToLower(readText(filepath.Join(w.abs, "requirements.txt"), 200000))
			for _, kv := range [][2]string{{"fastapi", "FastAPI"}, {"django", "Django"}, {"flask", "Flask"}} {
				if strings.Contains(low, kv[0]) {
					addVer(frameworks, kv[1], "")
				}
			}
		}

		// Go
		if fset["go.mod"] {
			hasGoProj = true
			if w.rel != "" {
				subprojSet[filepath.ToSlash(w.rel)] = true
			}
			txt := readText(filepath.Join(w.abs, "go.mod"), 20000)
			ver := ""
			if m := reGoModVersion.FindStringSubmatch(txt); len(m) == 2 {
				ver = m[1]
			}
			setRuntime("Go", ver, prefix+"go.mod")
			for _, kv := range [][2]string{
				{"github.com/spf13/cobra", "Cobra"},
				{"github.com/gin-gonic/gin", "Gin"},
				{"github.com/labstack/echo", "Echo"},
				{"github.com/gofiber/fiber", "Fiber"},
				{"github.com/go-chi/chi", "Chi"},
			} {
				if strings.Contains(txt, kv[0]) {
					addVer(frameworks, kv[1], "")
				}
			}
		}

		// Rust
		if fset["Cargo.toml"] {
			hasRustProj = true
			if w.rel != "" {
				subprojSet[filepath.ToSlash(w.rel)] = true
			}
			txt := readText(filepath.Join(w.abs, "Cargo.toml"), 20000)
			ver := ""
			if m := reCargoRustVer.FindStringSubmatch(txt); len(m) == 2 {
				ver = m[1]
			} else if m := reCargoEdition.FindStringSubmatch(txt); len(m) == 2 {
				ver = m[1]
			}
			setRuntime("Rust", ver, prefix+"Cargo.toml")
			low := strings.ToLower(txt)
			for _, kv := range [][2]string{
				{"axum", "Axum"},
				{"actix-web", "Actix"},
				{"rocket", "Rocket"},
				{"clap", "Clap"},
			} {
				if strings.Contains(low, kv[0]) {
					addVer(frameworks, kv[1], "")
				}
			}
			if strings.Contains(low, "tokio") {
				addVer(secondary, "Tokio", "")
			}
		}

		// Docker
		if fset["Dockerfile"] || fset["docker-compose.yml"] || fset["docker-compose.yaml"] ||
			fset["compose.yml"] || fset["compose.yaml"] {
			hasDocker = true
			addVer(buildTools, "Docker", "")
		}

		// Lightweight file-type checks
		for _, fn := range w.files {
			low := strings.ToLower(fn)
			switch {
			case strings.HasSuffix(low, ".typ"):
				lightSet["Typst"] = true
			case strings.HasSuffix(low, ".tex"):
				lightSet["LaTeX"] = true
			case strings.HasSuffix(low, ".md"):
				mdCount++
			case strings.HasSuffix(low, ".zsh") || fn == ".zshrc" || fn == ".zshenv" || fn == ".zprofile":
				hasZsh = true
				if fn == ".zshrc" || fn == ".zshenv" || fn == ".zprofile" {
					lightSet["Dotfiles"] = true
				}
			case strings.HasSuffix(low, ".sh"):
				hasBash = true
				codeCount++
			case strings.HasSuffix(low, ".py"):
				hasPyScripts = true
				codeCount++
			case w.rel == "bin" && !strings.Contains(fn, "."):
				sb := firstLine(filepath.Join(w.abs, fn))
				if strings.HasPrefix(sb, "#!") {
					hasBinScripts = true
					switch {
					case strings.Contains(sb, "python"):
						hasPyScripts = true
					case strings.Contains(sb, "zsh"):
						hasZsh = true
					case strings.Contains(sb, "bash") || strings.Contains(sb, "/sh"):
						hasBash = true
					}
				}
			}
		}
	}

	// Fallbacks for runtimes without explicit version files
	if hasJavaProj {
		if _, ok := runtimes["JDK"]; !ok {
			setRuntime("JDK", "", "pom/gradle")
		}
	}
	if hasNodePkg {
		if _, ok := runtimes["Node"]; !ok {
			setRuntime("Node", "", "package.json")
		}
	}
	if hasPyProj || hasPyScripts {
		if _, ok := runtimes["Py"]; !ok {
			setRuntime("Py", "3", "Python")
		}
	}

	hasAppRuntime := false
	for _, k := range []string{"JDK", "Node", "Go", "Rust"} {
		if _, ok := runtimes[k]; ok {
			hasAppRuntime = true
			break
		}
	}
	if !hasAppRuntime {
		if hasBash {
			setRuntime("Bash", "", "scripts")
		}
		if hasZsh {
			setRuntime("Zsh", "", "scripts")
		}
	}

	// Deduplicate meta-frameworks for overview
	overviewFW := make(map[string]string, len(frameworks))
	for k, v := range frameworks {
		overviewFW[k] = v
	}
	if _, hasNuxt := overviewFW["Nuxt"]; hasNuxt {
		delete(overviewFW, "Vue")
	}
	if _, hasNext := overviewFW["Next"]; hasNext {
		delete(overviewFW, "React")
	}
	if _, hasVP := overviewFW["VitePress"]; hasVP {
		for _, appFE := range []string{"Angular", "Nuxt", "Vue", "Next", "React", "Svelte", "Astro"} {
			if _, ok := overviewFW[appFE]; ok {
				delete(overviewFW, "VitePress")
				break
			}
		}
	}

	// Build overview RUNTIME string
	var rtParts []string
	for _, k := range []string{"JDK", "Node", "Go", "Rust", "Py", "Bash", "Zsh"} {
		if rt, ok := runtimes[k]; ok {
			mv := MajorVer(rt.Version, k == "Go", k == "JDK")
			if mv != "" {
				rtParts = append(rtParts, k+" "+mv)
			} else {
				rtParts = append(rtParts, k)
			}
		}
	}
	runtimeSummary := "—"
	if len(rtParts) > 0 {
		runtimeSummary = strings.Join(rtParts, ", ")
	}

	// Build overview STACK string
	var stParts []string
	fwOrder := []string{
		"Android", "Compose",
		"Spring", "Quarkus", "Micronaut", "FastAPI", "Django", "Flask",
		"NestJS", "Fastify", "Hono", "Express",
		"Gin", "Echo", "Fiber", "Chi", "Cobra",
		"Axum", "Actix", "Rocket", "Clap",
		"Angular", "Nuxt", "Vue", "Next", "React", "Svelte", "Astro",
		"11ty", "Slidev", "VitePress",
	}
	for _, fw := range fwOrder {
		if v, ok := overviewFW[fw]; ok {
			mv := MajorVer(v, false, false)
			if mv != "" {
				stParts = append(stParts, fw+" "+mv)
			} else {
				stParts = append(stParts, fw)
			}
		}
	}

	for _, b := range []string{"Vite", "Webpack", "esbuild", "Rollup"} {
		if v, ok := bundlers[b]; ok {
			mv := MajorVer(v, false, false)
			if mv != "" {
				stParts = append(stParts, b+" "+mv)
			} else {
				stParts = append(stParts, b)
			}
			break
		}
	}

	if hasJavaProj {
		hasJavaFW := false
		for _, f := range []string{"Spring", "Quarkus", "Micronaut", "Android"} {
			if _, ok := overviewFW[f]; ok {
				hasJavaFW = true
				break
			}
		}
		if !hasJavaFW {
			for _, bt := range []string{"Maven", "Gradle"} {
				if _, ok := buildTools[bt]; ok {
					stParts = append(stParts, bt)
				}
			}
		}
	}

	for _, pm := range []string{"pnpm", "bun", "yarn", "npm"} {
		if _, ok := pkgManagers[pm]; ok {
			stParts = append(stParts, pm)
			break
		}
	}

	// Go / Rust stdlib / CLI fallback when no frameworks detected
	if len(stParts) == 0 && hasGoProj {
		if hasGoCmd {
			stParts = append(stParts, "CLI", "stdlib")
		} else {
			stParts = append(stParts, "stdlib")
		}
	}
	if len(stParts) == 0 && hasRustProj {
		stParts = append(stParts, "Cargo")
	}

	// Lightweight / non-app fallbacks
	if len(stParts) == 0 {
		if hasDocker {
			stParts = append(stParts, "Docker")
		}
		for _, lt := range []string{"Typst", "LaTeX", "Obsidian", "Dotfiles"} {
			if lightSet[lt] {
				stParts = append(stParts, lt)
			}
		}
		if hasBinScripts && len(stParts) == 0 {
			stParts = append(stParts, "CLI scripts")
		} else if mdCount > 0 && codeCount == 0 && len(stParts) == 0 {
			stParts = append(stParts, "Markdown")
		}
	}

	stackSummary := "—"
	if len(stParts) > 0 {
		stackSummary = strings.Join(stParts, ", ")
	}

	lightTypes := sortedKeysBool(lightSet)
	subprojects := sortedKeysBool(subprojSet)

	return Info{
		RuntimeSummary: runtimeSummary,
		StackSummary:   stackSummary,
		Runtimes:       runtimes,
		Frameworks:     frameworks,
		Bundlers:       bundlers,
		PkgManagers:    pkgManagers,
		BuildTools:     buildTools,
		Secondary:      secondary,
		LightTypes:     lightTypes,
		Subprojects:    subprojects,
		hasBinScripts:  hasBinScripts,
		mdCount:        mdCount,
		codeCount:      codeCount,
	}
}

// DetailRows formats the detailed TECHNOLOGIE / STACK checklist rows.
func (info Info) DetailRows() []DetailRow {
	var rows []DetailRow

	// Runtime line
	var rtItems, rtSrcs []string
	seenSrc := make(map[string]bool)
	for _, k := range []string{"JDK", "Node", "Go", "Rust", "Py", "Bash", "Zsh"} {
		if rt, ok := info.Runtimes[k]; ok {
			if rt.Version != "" {
				rtItems = append(rtItems, k+" "+rt.Version)
			} else {
				rtItems = append(rtItems, k)
			}
			if rt.Source != "" && rt.Source != "scripts" && rt.Source != "Python" && !seenSrc[rt.Source] {
				seenSrc[rt.Source] = true
				rtSrcs = append(rtSrcs, rt.Source)
			}
		}
	}
	if len(rtItems) > 0 {
		meta := ""
		if len(rtSrcs) > 0 {
			meta = "(" + strings.Join(rtSrcs, ", ") + ")"
		}
		rows = append(rows, DetailRow{
			Label: "Runtime:",
			Value: strings.Join(rtItems, ", "),
			Meta:  meta,
		})
	}

	// Frameworks
	if len(info.Frameworks) > 0 {
		rows = append(rows, DetailRow{
			Label: "Frameworky:",
			Value: formatMapItems(info.Frameworks),
		})
	}

	// Build & tooling
	var btItems []string
	btItems = append(btItems, mapItemsSlice(info.Bundlers)...)
	btItems = append(btItems, mapItemsSlice(info.PkgManagers)...)
	btItems = append(btItems, mapItemsSlice(info.BuildTools)...)
	if len(btItems) > 0 {
		rows = append(rows, DetailRow{
			Label: "Build & tooling:",
			Value: strings.Join(btItems, ", "),
		})
	}

	// Secondary libs & quality
	if len(info.Secondary) > 0 {
		rows = append(rows, DetailRow{
			Label: "Knihovny & kvalita:",
			Value: formatMapItems(info.Secondary),
		})
	}

	// Lightweight types
	if len(info.Frameworks) == 0 && len(btItems) == 0 {
		ltList := append([]string(nil), info.LightTypes...)
		if info.hasBinScripts {
			ltList = append(ltList, "CLI scripts")
		} else if info.mdCount > 0 && info.codeCount == 0 && len(ltList) == 0 {
			ltList = append(ltList, "Markdown")
		}
		if len(ltList) > 0 {
			rows = append(rows, DetailRow{
				Label: "Typ projektu:",
				Value: strings.Join(ltList, ", "),
			})
		}
	}

	if len(info.Subprojects) > 0 {
		rows = append(rows, DetailRow{
			Label: "Podprojekty:",
			Value: strings.Join(info.Subprojects, ", "),
		})
	}

	return rows
}

func sortedKeysBool(m map[string]bool) []string {
	if len(m) == 0 {
		return nil
	}
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func mapItemsSlice(m map[string]string) []string {
	if len(m) == 0 {
		return nil
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		if m[k] != "" {
			out = append(out, k+" "+m[k])
		} else {
			out = append(out, k)
		}
	}
	return out
}

func formatMapItems(m map[string]string) string {
	return strings.Join(mapItemsSlice(m), ", ")
}
