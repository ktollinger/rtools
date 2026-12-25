package stack

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMajorVer(t *testing.T) {
	cases := []struct {
		raw        string
		allowMinor bool
		isJDK      bool
		want       string
	}{
		{"1.8", false, true, "8"},
		{"21.0.3", false, true, "21"},
		{"lts/jod", false, false, "22"},
		{"^3.5.13", false, false, "3"},
		{"1.24.2", true, false, "1.24"},
		{"workspace:*", false, false, ""},
		{"latest", false, false, ""},
	}
	for _, tc := range cases {
		if got := MajorVer(tc.raw, tc.allowMinor, tc.isJDK); got != tc.want {
			t.Errorf("MajorVer(%q, %v, %v) = %q, want %q", tc.raw, tc.allowMinor, tc.isJDK, got, tc.want)
		}
	}
}

func TestInspectGoRepo(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "go.mod"), "module example.com/demo\n\ngo 1.24\n")
	writeTestFile(t, filepath.Join(dir, "cmd", "demo", "main.go"), "package main\nfunc main() {}\n")

	info := Inspect(dir)
	if info.RuntimeSummary != "Go 1.24" {
		t.Fatalf("RuntimeSummary = %q, want %q", info.RuntimeSummary, "Go 1.24")
	}
	if info.StackSummary != "CLI, stdlib" {
		t.Fatalf("StackSummary = %q, want %q", info.StackSummary, "CLI, stdlib")
	}
}

func TestInspectRustRepo(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "Cargo.toml"), "[package]\nname = \"demo\"\nedition = \"2024\"\n[dependencies]\naxum = \"0.8\"\ntokio = \"1\"\n")

	info := Inspect(dir)
	if info.RuntimeSummary != "Rust 2024" {
		t.Fatalf("RuntimeSummary = %q, want %q", info.RuntimeSummary, "Rust 2024")
	}
	if info.StackSummary != "Axum" {
		t.Fatalf("StackSummary = %q, want %q", info.StackSummary, "Axum")
	}
	if _, ok := info.Secondary["Tokio"]; !ok {
		t.Fatalf("expected Tokio in Secondary, got %v", info.Secondary)
	}
}

func TestInspectFullStackNodeAndJava(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, ".nvmrc"), "22.12.0\n")
	writeTestFile(t, filepath.Join(dir, "pnpm-lock.yaml"), "lockfileVersion: '9.0'\n")
	writeTestFile(t, filepath.Join(dir, "frontend", "package.json"), `{
  "packageManager": "pnpm@9.15.0",
  "dependencies": { "vue": "^3.5.13" },
  "devDependencies": { "vite": "^6.1.0", "typescript": "^5.7.2" }
}`)
	writeTestFile(t, filepath.Join(dir, "backend", "pom.xml"), `<project>
  <parent>
    <artifactId>spring-boot-starter-parent</artifactId>
    <version>3.4.1</version>
  </parent>
  <properties>
    <java.version>21</java.version>
  </properties>
</project>`)

	info := Inspect(dir)
	if info.RuntimeSummary != "JDK 21, Node 22" {
		t.Fatalf("RuntimeSummary = %q, want %q", info.RuntimeSummary, "JDK 21, Node 22")
	}
	if info.StackSummary != "Spring 3, Vue 3, Vite 6, pnpm" {
		t.Fatalf("StackSummary = %q, want %q", info.StackSummary, "Spring 3, Vue 3, Vite 6, pnpm")
	}
}

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
