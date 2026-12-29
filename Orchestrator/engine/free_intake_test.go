package orchestrator

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// freeIntakeGit ejecuta git en dir con una identidad fija y sin firmas.
func freeIntakeGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	base := []string{"-c", "user.name=BF Test", "-c", "user.email=bf@example.invalid", "-c", "commit.gpgsign=false"}
	return git(t, dir, append(base, args...)...)
}

// freeIntakeRepo crea un repositorio con un commit y devuelve su ruta.
func freeIntakeRepo(t *testing.T, files map[string]string) string {
	t.Helper()
	repo := t.TempDir()
	freeIntakeGit(t, repo, "init", "-q")
	for rel, content := range files {
		writeFreeIntakeFile(t, filepath.Join(repo, filepath.FromSlash(rel)), content)
	}
	freeIntakeGit(t, repo, "add", "-A")
	freeIntakeGit(t, repo, "commit", "-q", "-m", "inicio")
	return repo
}

func writeFreeIntakeFile(t *testing.T, p, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// freeIntakeCriteria escribe una skill de triaje falsa y devuelve su ruta.
func freeIntakeCriteria(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "SKILL.md")
	writeFreeIntakeFile(t, p, "# criterios de triaje\n")
	return p
}

// useFreeIntakeTempParent hace que las carpetas temporales se creen en una
// carpeta propia de la prueba y la devuelve.
func useFreeIntakeTempParent(t *testing.T) string {
	t.Helper()
	parent := t.TempDir()
	old := freeIntakeTempParent
	freeIntakeTempParent = parent
	t.Cleanup(func() { freeIntakeTempParent = old })
	return parent
}

func assertFreeIntakeParentEmpty(t *testing.T, parent string) {
	t.Helper()
	left, err := os.ReadDir(parent)
	if err != nil {
		t.Fatal(err)
	}
	if len(left) != 0 {
		var names []string
		for _, e := range left {
			names = append(names, e.Name())
		}
		t.Fatalf("la carpeta del gratuito no se borró: %v", names)
	}
}

// freeIntakeCopyFiles devuelve las rutas relativas (con «/») de todo lo que hay en
// copia/, comprobando que solo hay archivos normales y carpetas.
func freeIntakeCopyFiles(t *testing.T, dir string) map[string]string {
	t.Helper()
	root := filepath.Join(dir, freeIntakeCopyDir)
	files := map[string]string{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if strings.EqualFold(d.Name(), ".git") {
				t.Errorf("copia/ contiene una carpeta .git: %s", rel)
			}
			return nil
		}
		info, err := os.Lstat(p)
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			t.Errorf("%s no es un archivo normal: %v", rel, info.Mode())
		}
		if runtime.GOOS != "windows" && info.Mode().Perm()&0o111 != 0 {
			t.Errorf("%s tiene permiso de ejecución: %v", rel, info.Mode().Perm())
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		files[rel] = string(b)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func readFreeIntakeFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestFreeIntakeCopiesHEADOnly(t *testing.T) {
	parent := useFreeIntakeTempParent(t)
	repo := freeIntakeRepo(t, map[string]string{
		"a.txt":         "versión de HEAD\n",
		"sub/b.txt":     "b\n",
		"run.sh":        "#!/bin/sh\necho hola\n",
		".gitignore":    "ignorado.txt\n",
		"deep/x/y/z.md": "z\n",
	})
	// run.sh es ejecutable en HEAD.
	freeIntakeGit(t, repo, "update-index", "--chmod=+x", "run.sh")
	freeIntakeGit(t, repo, "commit", "-q", "-m", "ejecutable")
	// Lo que no está en HEAD: sin versionar, ignorado y cambio sin commit.
	writeFreeIntakeFile(t, filepath.Join(repo, "sin-versionar.txt"), "nuevo\n")
	writeFreeIntakeFile(t, filepath.Join(repo, "ignorado.txt"), "ignorado\n")
	writeFreeIntakeFile(t, filepath.Join(repo, "a.txt"), "cambio sin commit\n")
	writeFreeIntakeFile(t, filepath.Join(repo, "sub", "preparado.txt"), "en el índice\n")
	freeIntakeGit(t, repo, "add", "sub/preparado.txt")

	criteria := freeIntakeCriteria(t)
	called := false
	err := withFreeIntakeDir(context.Background(), repo, criteria, func(dir string) error {
		called = true
		files := freeIntakeCopyFiles(t, dir)
		want := map[string]string{
			"a.txt":         "versión de HEAD\n",
			"sub/b.txt":     "b\n",
			"run.sh":        "#!/bin/sh\necho hola\n",
			".gitignore":    "ignorado.txt\n",
			"deep/x/y/z.md": "z\n",
		}
		if len(files) != len(want) {
			t.Errorf("copia/ = %v; se esperaba %v", files, want)
		}
		for rel, content := range want {
			if files[rel] != content {
				t.Errorf("copia/%s = %q; se esperaba %q", rel, files[rel], content)
			}
		}
		for _, rel := range []string{"sin-versionar.txt", "ignorado.txt", "sub/preparado.txt"} {
			if _, ok := files[rel]; ok {
				t.Errorf("copia/ incluye %s, que no está en HEAD", rel)
			}
		}
		if _, err := os.Stat(filepath.Join(dir, ".git")); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("la carpeta del gratuito tiene .git: %v", err)
		}
		if got := readFreeIntakeFile(t, filepath.Join(dir, freeIntakeCriteriaFile)); got != "# criterios de triaje\n" {
			t.Errorf("criterios.md = %q", got)
		}
		omitted := readFreeIntakeFile(t, filepath.Join(dir, freeIntakeOmittedFile))
		if !strings.Contains(omitted, "(ninguna)") {
			t.Errorf("omitidos.txt debería decir que no hay omisiones:\n%s", omitted)
		}
		top, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, e := range top {
			names = append(names, e.Name())
		}
		if strings.Join(names, ",") != "copia,criterios.md,omitidos.txt" {
			t.Errorf("contenido de la carpeta del gratuito = %v", names)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("withFreeIntakeDir: %v", err)
	}
	if !called {
		t.Fatal("no se llamó a la función con la carpeta preparada")
	}
	assertFreeIntakeParentEmpty(t, parent)
	// El repositorio no se tocó.
	if got := readFreeIntakeFile(t, filepath.Join(repo, "a.txt")); got != "cambio sin commit\n" {
		t.Errorf("el repositorio cambió: a.txt = %q", got)
	}
}

func TestFreeIntakeOmitsLinksSubmodulesAndAgentConfig(t *testing.T) {
	parent := useFreeIntakeTempParent(t)
	repo := freeIntakeRepo(t, map[string]string{
		"a.txt":                  "a\n",
		"sub/AGENTS.md":          "instrucciones\n",
		"opencode.json":          "{}\n",
		"pkg/Opencode.JSONC":     "{}\n",
		"docs/Claude.MD":         "instrucciones\n",
		"GEMINI.md":              "instrucciones\n",
		"x/grok.md":              "instrucciones\n",
		".claude/settings.json":  "{}\n",
		"app/.OpenCode/agent.md": "agente\n",
		"app/.codex/config.toml": "c\n",
		".agents/a.md":           "a\n",
		".gemini/s.json":         "{}\n",
		".grok/s.json":           "{}\n",
		"docs/guia.md":           "guía\n",
	})
	head := freeIntakeGit(t, repo, "rev-parse", "HEAD")
	// Enlace simbólico y submódulo añadidos directamente al índice, para que
	// la prueba no dependa de que el sistema admita enlaces.
	target := filepath.Join(t.TempDir(), "destino")
	writeFreeIntakeFile(t, target, "../../../etc/passwd")
	blob := freeIntakeGit(t, repo, "hash-object", "-w", target)
	freeIntakeGit(t, repo, "update-index", "--add", "--cacheinfo", "120000,"+blob+",enlace")
	freeIntakeGit(t, repo, "update-index", "--add", "--cacheinfo", "160000,"+head+",vendor/mod")
	freeIntakeGit(t, repo, "commit", "-q", "-m", "enlace y submódulo")
	if mode := freeIntakeGit(t, repo, "ls-tree", "HEAD", "enlace"); !strings.HasPrefix(mode, "120000 ") {
		t.Fatalf("el enlace no quedó como enlace simbólico en HEAD: %q", mode)
	}

	err := withFreeIntakeDir(context.Background(), repo, freeIntakeCriteria(t), func(dir string) error {
		files := freeIntakeCopyFiles(t, dir)
		if len(files) != 2 || files["a.txt"] != "a\n" || files["docs/guia.md"] != "guía\n" {
			t.Errorf("copia/ = %v; se esperaba solo a.txt y docs/guia.md", files)
		}
		if _, err := os.Lstat(filepath.Join(dir, freeIntakeCopyDir, "enlace")); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("se creó el enlace simbólico: %v", err)
		}
		if _, err := os.Lstat(filepath.Join(dir, freeIntakeCopyDir, "vendor")); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("se creó el submódulo: %v", err)
		}
		omitted := readFreeIntakeFile(t, filepath.Join(dir, freeIntakeOmittedFile))
		for _, want := range []string{
			"- enlace (enlace simbólico)",
			"- vendor/mod (submódulo)",
			"- sub/AGENTS.md (configuración de agente)",
			"- opencode.json (configuración de agente)",
			"- pkg/Opencode.JSONC (configuración de agente)",
			"- docs/Claude.MD (configuración de agente)",
			"- GEMINI.md (configuración de agente)",
			"- x/grok.md (configuración de agente)",
			"- .claude/settings.json (configuración de agente)",
			"- app/.OpenCode/agent.md (configuración de agente)",
			"- app/.codex/config.toml (configuración de agente)",
			"- .agents/a.md (configuración de agente)",
			"- .gemini/s.json (configuración de agente)",
			"- .grok/s.json (configuración de agente)",
		} {
			if !strings.Contains(omitted, want+"\n") {
				t.Errorf("omitidos.txt no incluye %q:\n%s", want, omitted)
			}
		}
		if strings.Contains(omitted, "a.txt") || strings.Contains(omitted, "guia.md") {
			t.Errorf("omitidos.txt nombra archivos que sí se copiaron:\n%s", omitted)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("withFreeIntakeDir: %v", err)
	}
	assertFreeIntakeParentEmpty(t, parent)
}

func TestFreeIntakeRejectsEscapingPaths(t *testing.T) {
	for _, p := range []string{
		"", "/etc/passwd", "../fuera", "a/../../fuera", "a/./b", "a//b", "a/", ".",
		"..", `a\..\..\fuera`, `C:\fuera`, "c:fuera", ".git/config", "sub/.GIT/hooks/pre-commit",
		"a\nb", "a\x00b",
	} {
		if rel, err := freeIntakeSafeRel(p); err == nil {
			t.Errorf("freeIntakeSafeRel(%q) = %q; se esperaba un rechazo", p, rel)
		}
	}
	for _, p := range []string{"a.txt", "sub/b.txt", ".gitignore", "a..b/c", "dir/.github/x.yml"} {
		if _, err := freeIntakeSafeRel(p); err != nil {
			t.Errorf("freeIntakeSafeRel(%q) rechazó una ruta válida: %v", p, err)
		}
	}

	// La escritura también rechaza las rutas que saldrían de copia/.
	base := t.TempDir()
	copyDir := filepath.Join(base, freeIntakeCopyDir)
	if err := os.Mkdir(copyDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"../fuera.txt", "../../fuera.txt", "/tmp/fuera.txt", ".git/config"} {
		if err := freeIntakeWriteFile(copyDir, p, strings.NewReader("x"), 1); err == nil {
			t.Errorf("freeIntakeWriteFile(%q) no devolvió error", p)
		}
	}
	if _, err := os.Stat(filepath.Join(base, "fuera.txt")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("se escribió fuera de copia/: %v", err)
	}
	if _, err := os.Stat(filepath.Join(copyDir, ".git")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("se creó .git dentro de copia/: %v", err)
	}

	// Una entrada de HEAD con ruta rechazada se omite y se anota.
	reason := freeIntakeSkipReason(freeIntakeTreeEntry{Mode: "100644", Type: "blob", Hash: "x", Path: "../fuera"})
	if !strings.HasPrefix(reason, "ruta rechazada") {
		t.Errorf("freeIntakeSkipReason(../fuera) = %q", reason)
	}
}

func TestFreeIntakeGitFailureReturnsError(t *testing.T) {
	criteria := freeIntakeCriteria(t)
	cases := map[string]string{
		"sin git": t.TempDir(),
	}
	empty := t.TempDir()
	freeIntakeGit(t, empty, "init", "-q")
	cases["sin HEAD"] = empty
	cases["carpeta inexistente"] = filepath.Join(t.TempDir(), "no-existe")
	for name, repo := range cases {
		t.Run(name, func(t *testing.T) {
			parent := useFreeIntakeTempParent(t)
			called := false
			err := withFreeIntakeDir(context.Background(), repo, criteria, func(string) error {
				called = true
				return nil
			})
			if err == nil {
				t.Fatal("se esperaba un error de git")
			}
			if called {
				t.Error("se llamó al gratuito aunque la preparación falló")
			}
			assertFreeIntakeParentEmpty(t, parent)
		})
	}
}

func TestFreeIntakeWriteFailureReturnsError(t *testing.T) {
	repo := freeIntakeRepo(t, map[string]string{"a.txt": "a\n"})

	t.Run("no se puede crear copia", func(t *testing.T) {
		dir := t.TempDir()
		// Un archivo ocupa el sitio de la carpeta copia/.
		writeFreeIntakeFile(t, filepath.Join(dir, freeIntakeCopyDir), "estorbo")
		if err := prepareFreeIntakeDir(context.Background(), repo, freeIntakeCriteria(t), dir); err == nil {
			t.Fatal("se esperaba un error al escribir")
		}
	})

	t.Run("no se puede crear la carpeta temporal", func(t *testing.T) {
		blocker := filepath.Join(t.TempDir(), "archivo")
		writeFreeIntakeFile(t, blocker, "no soy una carpeta")
		old := freeIntakeTempParent
		freeIntakeTempParent = blocker
		t.Cleanup(func() { freeIntakeTempParent = old })
		called := false
		err := withFreeIntakeDir(context.Background(), repo, freeIntakeCriteria(t), func(string) error {
			called = true
			return nil
		})
		if err == nil || called {
			t.Fatalf("err = %v, llamado = %v; se esperaba error sin llamada", err, called)
		}
	})

	t.Run("sin criterios", func(t *testing.T) {
		parent := useFreeIntakeTempParent(t)
		called := false
		err := withFreeIntakeDir(context.Background(), repo, filepath.Join(t.TempDir(), "no-existe.md"), func(string) error {
			called = true
			return nil
		})
		if err == nil || called {
			t.Fatalf("err = %v, llamado = %v; se esperaba error sin llamada", err, called)
		}
		assertFreeIntakeParentEmpty(t, parent)
	})
}

func TestFreeIntakeCleanupAlways(t *testing.T) {
	repo := freeIntakeRepo(t, map[string]string{"a.txt": "a\n", "sub/b.txt": "b\n"})
	criteria := freeIntakeCriteria(t)

	t.Run("con éxito", func(t *testing.T) {
		parent := useFreeIntakeTempParent(t)
		var seen string
		err := withFreeIntakeDir(context.Background(), repo, criteria, func(dir string) error {
			seen = dir
			if _, err := os.Stat(filepath.Join(dir, freeIntakeCopyDir, "sub", "b.txt")); err != nil {
				t.Errorf("la copia no está preparada: %v", err)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(seen); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("la carpeta %s sigue existiendo: %v", seen, err)
		}
		assertFreeIntakeParentEmpty(t, parent)
	})

	t.Run("con error", func(t *testing.T) {
		parent := useFreeIntakeTempParent(t)
		boom := errors.New("el gratuito falló")
		var seen string
		err := withFreeIntakeDir(context.Background(), repo, criteria, func(dir string) error {
			seen = dir
			return boom
		})
		if !errors.Is(err, boom) {
			t.Fatalf("err = %v; se esperaba el error del gratuito", err)
		}
		if _, err := os.Stat(seen); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("la carpeta %s sigue existiendo: %v", seen, err)
		}
		assertFreeIntakeParentEmpty(t, parent)
	})

	t.Run("con cancelación durante la llamada", func(t *testing.T) {
		parent := useFreeIntakeTempParent(t)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		var seen string
		err := withFreeIntakeDir(ctx, repo, criteria, func(dir string) error {
			seen = dir
			cancel()
			<-ctx.Done()
			return ctx.Err()
		})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v; se esperaba context.Canceled", err)
		}
		if _, err := os.Stat(seen); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("la carpeta %s sigue existiendo: %v", seen, err)
		}
		assertFreeIntakeParentEmpty(t, parent)
	})

	t.Run("con cancelación antes de preparar", func(t *testing.T) {
		parent := useFreeIntakeTempParent(t)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		called := false
		err := withFreeIntakeDir(ctx, repo, criteria, func(string) error {
			called = true
			return nil
		})
		if err == nil {
			t.Fatal("se esperaba un error por la cancelación")
		}
		if called {
			t.Error("se llamó al gratuito con el contexto cancelado")
		}
		assertFreeIntakeParentEmpty(t, parent)
	})

	t.Run("con pánico", func(t *testing.T) {
		parent := useFreeIntakeTempParent(t)
		func() {
			defer func() { _ = recover() }()
			_ = withFreeIntakeDir(context.Background(), repo, criteria, func(string) error {
				panic("fallo inesperado")
			})
		}()
		assertFreeIntakeParentEmpty(t, parent)
	})
}
