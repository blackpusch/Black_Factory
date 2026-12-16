package bfcore

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const testBCSXRule = `{
	"id":"BCSX-R01", "nombre":"Niveles", "enunciado":"Se leen de la base.",
	"origen":"AM7", "archivos":["pkg/levels.go"], "pruebas":["TestLevels"]
}`

const testBCSXRegistry = `{"version":1,"reglas":[` + testBCSXRule + `]}`

func TestParseBCSXRegistry(t *testing.T) {
	reg, err := ParseBCSXRegistry([]byte(testBCSXRegistry))
	if err != nil || reg.Version != 1 || len(reg.Reglas) != 1 {
		t.Fatalf("registro válido: %+v, error: %v", reg, err)
	}
	r := reg.Reglas[0]
	if r.ID != "BCSX-R01" || r.Nombre != "Niveles" || r.Enunciado != "Se leen de la base." ||
		r.Origen != "AM7" || !slices.Equal(r.Archivos, []string{"pkg/levels.go"}) ||
		!slices.Equal(r.Pruebas, []string{"TestLevels"}) {
		t.Fatalf("regla inesperada: %+v", r)
	}

	other := strings.Replace(testBCSXRule, "Niveles", "Otra regla", 1)
	pair := strings.Replace(testBCSXRegistry, testBCSXRule, testBCSXRule+","+other, 1)
	if _, err := ParseBCSXRegistry([]byte(pair)); err == nil {
		t.Error("se aceptaron dos reglas con el mismo id")
	}
	pair = strings.Replace(pair, "BCSX-R01", "BCSX-R02", 1)
	if got, err := ParseBCSXRegistry([]byte(pair)); err != nil || len(got.Reglas) != 2 {
		t.Errorf("dos reglas distintas sobre el mismo archivo: %+v, error: %v", got, err)
	}

	for _, tc := range []struct{ name, old, replacement string }{
		{"versión", `"version":1`, `"version":2`},
		{"sin lista de reglas", `"reglas"`, `"otra"`},
		{"id corto", "BCSX-R01", "BCSX-R1"},
		{"id largo", "BCSX-R01", "BCSX-R011"},
		{"id no numérico", "BCSX-R01", "BCSX-R0x"},
		{"prefijo", "BCSX-R01", "R01"},
		{"nombre", "Niveles", " "},
		{"enunciado", "Se leen de la base.", ""},
		{"origen", "AM7", " "},
		{"sin archivos", `["pkg/levels.go"]`, "[]"},
		{"archivo vacío", "pkg/levels.go", " "},
		{"fuera del repo", "pkg/levels.go", "../levels.go"},
		{"registro como archivo", "pkg/levels.go", "BCSX/reglas.json"},
		{"sin pruebas", `["TestLevels"]`, "[]"},
		{"prueba vacía", "TestLevels", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := strings.Replace(testBCSXRegistry, tc.old, tc.replacement, 1)
			if _, err := ParseBCSXRegistry([]byte(raw)); err == nil {
				t.Fatalf("se aceptó un registro inválido: %s", raw)
			}
		})
	}
}

func TestLoadBCSXRegistryFromGit(t *testing.T) {
	repo := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init")
	git("config", "user.name", "Test")
	git("config", "user.email", "test@example.com")
	git("config", "commit.gpgsign", "false")
	git("commit", "--allow-empty", "-m", "sin registro")

	if err := os.Mkdir(filepath.Join(repo, "BCSX"), 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(raw string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(repo, "BCSX", "reglas.json"), []byte(raw), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("{")
	git("add", "BCSX/reglas.json")
	git("commit", "-m", "JSON inválido")
	write(testBCSXRegistry)
	git("commit", "-am", "registro válido")
	write(`{"version":1,"reglas":[]}`)

	if reg, err := LoadBCSXRegistryFromGit(repo, "HEAD~2"); err != nil || len(reg.Reglas) != 0 {
		t.Errorf("sin archivo: %+v, error: %v", reg, err)
	}
	for _, ref := range []string{"HEAD~1", "ref-inexistente", "--help"} {
		if _, err := LoadBCSXRegistryFromGit(repo, ref); err == nil {
			t.Errorf("se esperaba error para %q", ref)
		}
	}
	for _, ref := range []string{"HEAD", ""} {
		reg, err := LoadBCSXRegistryFromGit(repo, ref)
		if err != nil || reg.Version != 1 || len(reg.Reglas) != 1 || reg.Reglas[0].ID != "BCSX-R01" {
			t.Errorf("registro del commit %q: %+v, error: %v", ref, reg, err)
		}
	}
}

func TestBCSXGuard(t *testing.T) {
	reg := BCSXRegistry{Version: 1, Reglas: []BCSXRule{
		{Archivos: []string{"z.go", "pkg/a.go"}},
		{Archivos: []string{"pkg/a.go", "b.go"}},
	}}
	for _, tc := range []struct {
		name          string
		reg           BCSXRegistry
		changed, want []string
	}{
		{"solo regla", reg, []string{"z.go"}, []string{"z.go"}},
		{"con registro", reg, []string{"z.go", "BCSX/reglas.json"}, nil},
		{"sin reglas tocadas", reg, []string{"a.go", "README.md"}, nil},
		{"registro vacío", BCSXRegistry{}, []string{"z.go"}, nil},
		{"orden y duplicados", reg, []string{"z.go", "pkg/a.go", "otro.go", "b.go", "z.go"}, []string{"b.go", "pkg/a.go", "z.go"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := slices.Clone(tc.changed)
			if got := BCSXGuard(tc.reg, tc.changed); !slices.Equal(got, tc.want) {
				t.Errorf("BCSXGuard = %v, se esperaba %v", got, tc.want)
			}
			if !slices.Equal(before, tc.changed) {
				t.Errorf("se modificaron las rutas de entrada: %v", tc.changed)
			}
		})
	}
}

const bcsxRuleCount = 22

func readBCSXRules(repo fs.FS, count int) ([]BCSXRule, error) {
	raw, err := fs.ReadFile(repo, bcsxRegistryPath)
	if err != nil {
		return nil, err
	}
	reg, err := ParseBCSXRegistry(raw)
	if err != nil {
		return nil, err
	}
	for i, rule := range reg.Reglas {
		if i >= count {
			return nil, fmt.Errorf("%s: regla adicional %s, se esperaban %d reglas", bcsxRegistryPath, rule.ID, count)
		}
		want := fmt.Sprintf("BCSX-R%02d", i+1)
		if rule.ID != want {
			return nil, fmt.Errorf("%s: %s fuera de secuencia, se esperaba %s", bcsxRegistryPath, rule.ID, want)
		}
	}
	if len(reg.Reglas) < count {
		return nil, fmt.Errorf("%s: falta BCSX-R%02d", bcsxRegistryPath, len(reg.Reglas)+1)
	}
	return reg.Reglas, nil
}

func checkBCSXCoherence(repo fs.FS, count int) error {
	rules, err := readBCSXRules(repo, count)
	if err != nil {
		return err
	}
	byID := make(map[string]BCSXRule)
	for _, rule := range rules {
		byID[rule.ID] = rule
	}

	// Solo cuentan comentarios y declaraciones reales, nunca texto de ejemplo
	// dentro de una cadena de una prueba.
	marks := make(map[string]map[string]bool)
	tests := make(map[string]bool)
	err = fs.WalkDir(repo, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && d.Name() == ".git" {
			return fs.SkipDir
		}
		if !d.Type().IsRegular() || !strings.HasSuffix(path, ".go") {
			return nil
		}
		src, err := fs.ReadFile(repo, path)
		if err != nil {
			return err
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, src, parser.ParseComments|parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		if strings.HasSuffix(path, "_test.go") {
			for _, decl := range file.Decls {
				if fn, ok := decl.(*ast.FuncDecl); ok && fn.Recv == nil && strings.HasPrefix(fn.Name.Name, "Test") {
					tests[fn.Name.Name] = true
				}
			}
		}
		if strings.HasPrefix(path, "BCSX/") {
			return nil
		}
		marks[path] = make(map[string]bool)
		for _, group := range file.Comments {
			for _, comment := range group.List {
				if !strings.HasPrefix(comment.Text, "// BCSX-R") {
					continue
				}
				id, _, _ := strings.Cut(strings.TrimPrefix(comment.Text, "// "), ":")
				rule, ok := byID[id]
				if !ok || !slices.Contains(rule.Archivos, path) {
					return fmt.Errorf("%s: marca huérfana %s", path, id)
				}
				if comment.Text != "// "+id+": "+rule.Nombre {
					return fmt.Errorf("%s: %s debe llevar el nombre %q", path, id, rule.Nombre)
				}
				marks[path][id] = true
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, rule := range rules {
		for _, path := range rule.Archivos {
			if marks[path] == nil {
				return fmt.Errorf("%s: %s: archivo inexistente", path, rule.ID)
			}
			if !marks[path][rule.ID] {
				return fmt.Errorf("%s: %s: marca ausente", path, rule.ID)
			}
		}
		for _, name := range rule.Pruebas {
			if !tests[name] {
				return fmt.Errorf("%s: %s (%v): prueba inexistente %s", bcsxRegistryPath, rule.ID, rule.Archivos, name)
			}
		}
	}
	return nil
}

func TestBCSXRegistryCoherence(t *testing.T) {
	if err := checkBCSXCoherence(os.DirFS("../.."), bcsxRuleCount); err != nil {
		t.Fatal(err)
	}
}

func TestBCSXCoherenceDetectsErrors(t *testing.T) {
	const marked = "package levels\n// BCSX-R01: Niveles\n"
	const testFile = "package levels\nimport \"testing\"\nfunc TestLevels(t *testing.T) {}\n"
	duplicate := strings.Replace(testBCSXRegistry, testBCSXRule, testBCSXRule+","+testBCSXRule, 1)
	for _, tc := range []struct {
		name, registry, source, id, path, problem string
	}{
		{"válido", testBCSXRegistry, marked, "", "", ""},
		{"sin marca", testBCSXRegistry, "package levels\nconst s = \"// BCSX-R01: Niveles\"\n", "BCSX-R01", "pkg/levels.go", "marca ausente"},
		{"sin archivo", testBCSXRegistry, "", "BCSX-R01", "pkg/levels.go", "archivo inexistente"},
		{"sin prueba", strings.Replace(testBCSXRegistry, "TestLevels", "TestFalta", 1), marked, "BCSX-R01", bcsxRegistryPath, "prueba inexistente TestFalta"},
		{"duplicado", duplicate, marked, "BCSX-R01", bcsxRegistryPath, "id duplicado"},
		{"huérfana", testBCSXRegistry, marked, "BCSX-R99", "otro/extra.go", "marca huérfana"},
		{"nombre distinto", testBCSXRegistry, "package levels\n// BCSX-R01: Otro\n", "BCSX-R01", "pkg/levels.go", "Niveles"},
		{"salto", strings.Replace(testBCSXRegistry, "BCSX-R01", "BCSX-R02", 1), marked, "BCSX-R02", bcsxRegistryPath, "BCSX-R01"},
		{"sin última regla", `{"version":1,"reglas":[]}`, "", "BCSX-R01", bcsxRegistryPath, "falta"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			write := func(path, data string) {
				t.Helper()
				full := filepath.Join(root, path)
				if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(full, []byte(data), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			write(bcsxRegistryPath, tc.registry)
			write("pkg/levels_test.go", testFile)
			if tc.source != "" {
				write("pkg/levels.go", tc.source)
			}
			if tc.name == "huérfana" {
				write(tc.path, "package otro\n// BCSX-R99: Otra\n")
			}
			err := checkBCSXCoherence(os.DirFS(root), 1)
			if tc.problem == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil {
				t.Fatalf("no se detectó %s en %s (%s)", tc.problem, tc.path, tc.id)
			}
			for _, want := range []string{tc.id, tc.path, tc.problem} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("falta %q en el error %v", want, err)
				}
			}
		})
	}
}

func TestBCSXReadmeListsAllRules(t *testing.T) {
	repo := os.DirFS("../..")
	rules, err := readBCSXRules(repo, bcsxRuleCount)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := fs.ReadFile(repo, "BCSX/README.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, rule := range rules {
		row := fmt.Sprintf("| %s | %s | %s |", rule.ID, rule.Nombre, rule.Origen)
		if !strings.Contains(string(doc), row) {
			t.Errorf("BCSX/README.md: falta la fila %s", row)
		}
	}
}
