package loader

import (
	"os"
	"path/filepath"
	"testing"

	"kora/internal/diag"
)

func hasCode(bag *diag.Bag, code string) bool {
	for _, d := range bag.All() {
		if d.Code == code {
			return true
		}
	}
	return false
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestLoaderHappyPath(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "math", "vec.kora"), `
pub struct Vec2 {
    x: i64
    y: i64
}

fn secret() -> i64 {
    return 10
}

pub fn sum(v: Vec2) -> i64 {
    return v.x + v.y + secret()
}
`)
	mainPath := filepath.Join(dir, "main.kora")
	writeFile(t, mainPath, `
import "math/vec" as v

fn main() {
    let p = v.Vec2 { x: 1, y: 2 }
    println(v.sum(p))
}
`)
	var diags diag.Bag
	res, err := Load(mainPath, &diags, Options{ProjectRoot: dir})
	if err != nil {
		t.Fatalf("Load error: %v", err)
	}
	if diags.HasErrors() {
		t.Fatalf("unexpected diagnostics: %v", diags.All())
	}
	if len(res.Modules) != 2 {
		t.Fatalf("modules = %d, want 2", len(res.Modules))
	}
}

func TestLoaderErrors(t *testing.T) {
	t.Run("missing_module_E3002", func(t *testing.T) {
		dir := t.TempDir()
		mainPath := filepath.Join(dir, "main.kora")
		writeFile(t, mainPath, "import \"nope\"\nfn main() {}\n")
		var diags diag.Bag
		if _, err := Load(mainPath, &diags, Options{}); err != nil {
			t.Fatal(err)
		}
		if !hasCode(&diags, "E3002") {
			t.Fatalf("expected E3002, got %+v", diags.All())
		}
	})

	t.Run("cycle_E3001", func(t *testing.T) {
		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, "a.kora"), "import \"b\"\nfn main() {}\n")
		writeFile(t, filepath.Join(dir, "b.kora"), "import \"a\"\npub fn f() {}\n")
		var diags diag.Bag
		if _, err := Load(filepath.Join(dir, "a.kora"), &diags, Options{}); err != nil {
			t.Fatal(err)
		}
		if !hasCode(&diags, "E3001") {
			t.Fatalf("expected E3001, got %+v", diags.All())
		}
	})

	t.Run("private_item_E3003", func(t *testing.T) {
		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, "lib.kora"), "fn hidden() -> i64 { return 1 }\n")
		writeFile(t, filepath.Join(dir, "main.kora"), "import \"lib\"\nfn main() {\n    println(lib.hidden())\n}\n")
		var diags diag.Bag
		if _, err := Load(filepath.Join(dir, "main.kora"), &diags, Options{}); err != nil {
			t.Fatal(err)
		}
		if !hasCode(&diags, "E3003") {
			t.Fatalf("expected E3003, got %+v", diags.All())
		}
	})

	t.Run("dup_alias_E3004", func(t *testing.T) {
		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, "a.kora"), "pub fn f() {}\n")
		writeFile(t, filepath.Join(dir, "b.kora"), "pub fn g() {}\n")
		writeFile(t, filepath.Join(dir, "main.kora"), "import \"a\" as x\nimport \"b\" as x\nfn main() {}\n")
		var diags diag.Bag
		if _, err := Load(filepath.Join(dir, "main.kora"), &diags, Options{}); err != nil {
			t.Fatal(err)
		}
		if !hasCode(&diags, "E3004") {
			t.Fatalf("expected E3004, got %+v", diags.All())
		}
	})
}
