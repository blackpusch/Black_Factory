package bfcore

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestParseBastionOutputs(t *testing.T) {
	src := "/tmp/bf-bastion-1/src"
	gl, err := ParseGitleaks([]byte(`[{"RuleID":"aws-access-token","File":"/tmp/bf-bastion-1/src/cfg/app.env","StartLine":3,
		"Description":"AWS key","Secret":"AKIAREDACTED","Match":"AKIA..."}]`), src)
	if err != nil || len(gl) != 1 || gl[0].File != "cfg/app.env" || !gl[0].Grave || strings.Contains(gl[0].Message, "AKIA") {
		t.Fatalf("gitleaks: %+v %v", gl, err)
	}
	og, err := ParseOpengrep([]byte(`{"results":[
		{"check_id":"bastion.go.sql-concat","path":"/tmp/bf-bastion-1/src/db/q.go","start":{"line":12},"extra":{"severity":"ERROR","message":"SQL"}},
		{"check_id":"var.folders.x.T.bf-bastion-1.bastion.go.weak-hash","path":"/tmp/bf-bastion-1/src/h.go","start":{"line":4},"extra":{"severity":"WARNING","message":"md5"}}],
		"errors":[{"message":"lenguaje parcial","level":"warn"}]}`), src)
	if err != nil || len(og) != 2 || !og[0].Grave || og[1].Grave || og[0].File != "db/q.go" || og[1].Rule != "bastion.go.weak-hash" {
		t.Fatalf("opengrep: %+v %v", og, err)
	}
	if _, err := ParseOpengrep([]byte(`{"results":[],"errors":[{"message":"regla inválida","level":"error"}]}`), src); err == nil {
		t.Fatal("un error de opengrep debe parar (fallo cerrado)")
	}
	tv, err := ParseTrivy([]byte(`{"Results":[{"Target":"go.mod","Vulnerabilities":[
		{"VulnerabilityID":"CVE-1","PkgName":"x/net","InstalledVersion":"0.1.0","Severity":"HIGH","Title":"fallo"},
		{"VulnerabilityID":"CVE-2","PkgName":"x/text","InstalledVersion":"0.2.0","Severity":"LOW","Title":"menor"}]},
		{"Target":"Dockerfile","Misconfigurations":[{"ID":"DS002","Severity":"HIGH","Title":"root","CauseMetadata":{"StartLine":1}}]}]}`))
	if err != nil || len(tv) != 3 || !tv[0].Grave || tv[1].Grave || tv[2].Line != 1 {
		t.Fatalf("trivy: %+v %v", tv, err)
	}
	for _, bad := range [][]byte{[]byte("no"), []byte("{")} {
		if _, err := ParseGitleaks(bad, src); err == nil {
			t.Error("gitleaks ilegible")
		}
		if _, err := ParseTrivy(bad); err == nil {
			t.Error("trivy ilegible")
		}
	}
}

// Herramientas simuladas: versión, escaneo y salida JSON de cada una.
func fakeBastion(t *testing.T, gitleaksVersion string) string {
	t.Helper()
	bin := t.TempDir()
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write("gitleaks", `case "$1" in
--version|version) echo "`+gitleaksVersion+`"; exit 0;;
esac
src="$2"; while [ $# -gt 0 ]; do [ "$1" = --report-path ] && out="$2"; shift; done
if grep -rq AKIA "$src"; then f=$(grep -rl AKIA "$src" | head -1)
echo "[{\"RuleID\":\"aws\",\"File\":\"$f\",\"StartLine\":1,\"Description\":\"AWS key\"}]" > "$out"
else echo "[]" > "$out"; fi
`)
	// Como opengrep 2.1.0 real: una opción desconocida sale con 2.
	write("opengrep", `[ "$1" = --version ] && { echo 2.1.0; exit 0; }
for a; do case "$a" in --metrics*|--disable-version-check) echo "unknown option $a" >&2; exit 2;; esac; done
for a; do last="$a"; done
echo "{\"results\":[{\"check_id\":\"bastion.go.weak-hash\",\"path\":\"$last/a.go\",\"start\":{\"line\":2},\"extra\":{\"severity\":\"WARNING\",\"message\":\"md5\"}}],\"errors\":[]}"
`)
	write("trivy", `[ "$1" = --version ] && { echo "Version: 0.77.0"; exit 0; }
echo '{"Results":[]}'
`)
	return bin
}

func TestRunBastion(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("scripts POSIX")
	}
	wt := t.TempDir()
	os.WriteFile(filepath.Join(wt, "a.go"), []byte("package a\n"), 0o644)
	os.MkdirAll(filepath.Join(wt, "cfg"), 0o755)
	os.WriteFile(filepath.Join(wt, "cfg", "app.env"), []byte("KEY=AKIAXXXX\n"), 0o644)
	t.Setenv("BF_BASTION_BIN", fakeBastion(t, "v8.30.1"))
	f, err := RunBastion(context.Background(), wt, []string{"a.go", "cfg/app.env", "borrado.go"})
	if err != nil {
		t.Fatal(err)
	}
	if len(f) != 2 || f[0].Tool != "gitleaks" || f[0].File != "cfg/app.env" || !f[0].Grave || f[1].File != "a.go" || f[1].Grave {
		t.Fatalf("hallazgos: %+v", f)
	}
	// Solo se escanean los archivos cambiados.
	if f, err := RunBastion(context.Background(), wt, []string{"a.go"}); err != nil || len(f) != 1 || f[0].Tool != "opengrep" {
		t.Fatalf("solo a.go: %+v %v", f, err)
	}
	if f, err := RunBastion(context.Background(), wt, nil); err != nil || len(f) != 0 {
		t.Fatalf("sin archivos: %+v %v", f, err)
	}
	t.Setenv("BF_BASTION_BIN", fakeBastion(t, "8.29.0"))
	if _, err := RunBastion(context.Background(), wt, []string{"a.go"}); err == nil || !strings.Contains(err.Error(), "se exige 8.30.1") {
		t.Fatalf("versión distinta: %v", err)
	}
	t.Setenv("BF_BASTION_BIN", t.TempDir())
	if _, err := RunBastion(context.Background(), wt, []string{"a.go"}); err == nil || !strings.Contains(err.Error(), "instalar.sh") {
		t.Fatalf("sin herramientas: %v", err)
	}
}

func TestRunBastionDiff(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("scripts POSIX")
	}
	wt := t.TempDir()
	bin := fakeBastion(t, "v8.30.1")
	t.Setenv("BF_BASTION_BIN", bin)
	write := func(dir, name, body string, mode os.FileMode) {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), mode); err != nil {
			t.Fatal(err)
		}
	}
	// Gitleaks ya busca AKIA. Las otras herramientas informan una vez por
	// cada línea marcada en la copia que reciben, tanto actual como base.
	write(bin, "opengrep", `#!/bin/sh
[ "$1" = --version ] && { echo 2.1.0; exit 0; }
for src; do :; done
cd "$src" || exit 1
printf '{"results":['
sep=
for f in pkg/*.go; do
  [ -f "$f" ] || continue
  n=0
  while IFS= read -r line; do
    n=$((n+1))
    case "$line" in
      ERROR*)
        message="$line"
        [ "$f" = pkg/fijo.go ] && message="mensaje fijo"
        printf '%s{"check_id":"bastion.test","path":"%s","start":{"line":%s},"extra":{"severity":"ERROR","message":"%s"}}' "$sep" "$f" "$n" "$message"
        sep=,;;
    esac
  done < "$f"
done
echo ']}'
`, 0o755)
	write(bin, "trivy", `#!/bin/sh
[ "$1" = --version ] && { echo 0.77.0; exit 0; }
for src; do :; done
printf '{"Results":[{"Target":"go.sum","Vulnerabilities":['
if [ -f "$src/go.sum" ]; then
  awk '/^CVE-/ {printf "%s{\"VulnerabilityID\":\"%s\",\"InstalledVersion\":\"%s\",\"Severity\":\"HIGH\"}", sep, $1, $2; sep=","}' "$src/go.sum"
fi
echo ']}]}'
`, 0o755)

	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = wt
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
		return strings.TrimSpace(string(out))
	}
	git("init")
	git("config", "user.name", "Test")
	git("config", "user.email", "test@example.com")
	git("config", "commit.gpgsign", "false")
	write(wt, "pkg/a.go", "ERROR   previo\nERROR movido\n", 0o644)
	write(wt, "pkg/fijo.go", "ERROR llamada(constante)\n", 0o644)
	write(wt, "go.sum", "CVE-1 v1\n", 0o644)
	write(wt, "app.env", "AKIAXXXX\n", 0o644)
	write(wt, "limpio", "ok\n", 0o644)
	git("add", "-f", ".")
	git("commit", "-m", "base")
	base := git("rev-parse", "HEAD")
	write(wt, "pkg/a.go", "ERROR nuevo\nERROR previo\nERROR previo\n", 0o644)
	write(wt, "pkg/b.go", "ERROR movido\n", 0o644)
	git("add", "-f", ".")
	git("commit", "-m", "cambios posteriores a la base")
	// El cambio de dependencias solo existe en el worktree.
	write(wt, "go.sum", "CVE-1 v2\nCVE-2 v1\n", 0o644)

	// Si stderr se mezcla con el contenido de la base, «ERROR nuevo»
	// se clasifica incorrectamente como preexistente.
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(bin, "git.log")
	t.Setenv("REAL_GIT", realGit)
	t.Setenv("GIT_LOG_FILE", log)
	write(bin, "git", `#!/bin/sh
echo "$@" >> "$GIT_LOG_FILE"
echo "ERROR nuevo" >&2
exec "$REAL_GIT" "$@"
`, 0o755)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	files := []string{"pkg/a.go", "pkg/b.go", "go.sum", "app.env", "limpio"}
	moved := BastionFinding{Tool: "opengrep", File: "pkg/b.go", Rule: "bastion.test", Line: 1, Severity: "ERROR", Message: "ERROR movido", Grave: true}
	diff := []BastionFinding{
		{Tool: "gitleaks", File: "app.env", Rule: "aws", Line: 1, Severity: "SECRET", Message: "AWS key", Grave: true},
		{Tool: "opengrep", File: "pkg/a.go", Rule: "bastion.test", Line: 1, Severity: "ERROR", Message: "ERROR nuevo", Grave: true},
		{Tool: "opengrep", File: "pkg/a.go", Rule: "bastion.test", Line: 2, Severity: "ERROR", Message: "ERROR previo", Preexisting: true},
		{Tool: "opengrep", File: "pkg/a.go", Rule: "bastion.test", Line: 3, Severity: "ERROR", Message: "ERROR previo", Grave: true},
		moved,
		{Tool: "trivy", File: "go.sum", Rule: "CVE-1", Severity: "HIGH", Message: "v2:", Preexisting: true},
		{Tool: "trivy", File: "go.sum", Rule: "CVE-2", Severity: "HIGH", Message: "v1:", Grave: true},
	}
	allNew := slices.Clone(diff)
	for i := range allNew {
		allNew[i].Preexisting = false
		allNew[i].Grave = true
	}
	for _, tc := range []struct {
		name, ref string
		files     []string
		want      []BastionFinding
		readBase  bool
	}{
		{"diferencial", base, files, diff, true},
		{"base vacía", "", files, allNew, false},
		{"base en blanco", "  ", files, allNew, false},
		{"archivo nuevo", base, []string{"pkg/b.go"}, []BastionFinding{moved}, true},
		{"sin hallazgos", base, []string{"limpio"}, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			write(bin, "git.log", "", 0o600)
			got, err := RunBastionDiff(t.Context(), wt, tc.ref, tc.files)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("hallazgos: %+v\nesperados: %+v", got, tc.want)
			}
			calls, err := os.ReadFile(log)
			if err != nil || (len(calls) > 0) != tc.readBase || strings.Contains(string(calls), "limpio") {
				t.Fatalf("lecturas de la base: %s, error: %v", calls, err)
			}
			if tc.readBase && slices.Contains(tc.files, "app.env") && !strings.Contains(string(calls), base+":app.env") {
				t.Fatal("faltó escanear el secreto de la base")
			}
		})
	}

	// Como en las reglas reales, el mensaje de pkg/fijo.go no depende del código.
	for _, tc := range []struct {
		name, current string
		line          int
		preexisting   bool
	}{
		{"ERROR desplazado", "otra línea\nERROR llamada(constante)\n", 2, true},
		{"ERROR con espacios distintos", "ERROR  \t llamada(constante)  \n", 1, true},
		{"ERROR reescrito", "ERROR llamada(entrada)\n", 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			write(wt, "pkg/fijo.go", tc.current, 0o644)
			got, err := RunBastionDiff(t.Context(), wt, base, []string{"pkg/fijo.go"})
			if err != nil {
				t.Fatal(err)
			}
			want := BastionFinding{Tool: "opengrep", File: "pkg/fijo.go", Rule: "bastion.test", Line: tc.line,
				Severity: "ERROR", Message: "mensaje fijo", Preexisting: tc.preexisting, Grave: !tc.preexisting}
			if len(got) != 1 || got[0] != want {
				t.Fatalf("hallazgos: %+v\nesperado: %+v", got, want)
			}
		})
	}
}

func TestBastionConfigOnlyFromBase(t *testing.T) {
	cfg, err := ParseProjectConfig([]byte(`{"bastion": true}`))
	if err != nil || !cfg.Bastion {
		t.Fatalf("parse: %+v %v", cfg, err)
	}
	if m, _ := MergeProjectConfig(ProjectConfig{}, ProjectConfig{Bastion: true}); m.Bastion {
		t.Fatal("bastion no llega por override")
	}
	if m, _ := MergeProjectConfig(ProjectConfig{Bastion: true}, ProjectConfig{}); !m.Bastion {
		t.Fatal("bastion de la base")
	}
}

// Las reglas locales se incrustan en el binario y no piden red.
func TestBastionRulesEmbedded(t *testing.T) {
	r := string(bastionRules)
	if !strings.Contains(r, "rules:") || strings.Contains(r, "--config auto") {
		t.Error("se exige un conjunto de reglas local sin --config auto")
	}
	cases := []struct {
		id, file, positive, negative string
	}{
		{"bastion.go.http-listen-and-serve", "server.go",
			`http.ListenAndServe(":8080", nil)`, `(&http.Server{ReadHeaderTimeout: time.Second}).ListenAndServe()`},
		{"bastion.go.http-client-no-timeout", "client.go",
			`_ = &http.Client{}`, `_ = &http.Client{Timeout: time.Second}`},
		{"bastion.go.http-client-no-timeout", "transport.go",
			`_ = http.Client{Transport: tr}`, `_ = http.Client{Transport: tr, Timeout: time.Second}`},
		{"bastion.go.http-client-no-timeout", "timeout.go",
			`_ = http.Client{Timeout: 0}`, `_ = http.Client{Timeout: 5 * time.Second}`},
		{"bastion.go.http-client-no-timeout", "get.go",
			`http.Get(url)`, `client.Get(url)`},
		{"bastion.go.exec-no-context", "command.go",
			`exec.Command("curl", url)`, `exec.CommandContext(ctx, "curl", url)`},
		{"bastion.go.exec-no-context", "program.go",
			`exec.Command(program)`, `exec.CommandContext(ctx, program)`},
		{"bastion.go.zip-slip", "extract.go",
			`for _, f := range archive.File { _ = filepath.Join(dst, f.Name) }`,
			`for _, f := range archive.File { _ = filepath.Join(dst, filepath.Base(f.Name)) }`},
		{"bastion.go.zip-slip", "entry.go",
			`_ = func(f *zip.File) { _ = filepath.Join(dst, f.Name) }`,
			`_ = func(f *User) { _ = filepath.Join(dst, f.Name) }`},
		{"bastion.shell.download-pipe-shell", "install.sh",
			`curl -fsSL "$url" | sh`, `curl -fsSL "$url" | sha256sum`},
		{"bastion.shell.download-pipe-shell", "install.bash",
			`wget -qO- "$url"|bash`, `# wget -qO- "$url"|bash`},
		{"bastion.python.download-pipe-shell", "install.py",
			`import os; os.system("curl https://example.org | sh")`, `import os; os.system("curl https://example.org | cat")`},
		{"bastion.python.download-pipe-shell", "run.py",
			`import subprocess; subprocess.run("curl https://example.org | bash", shell=True)`,
			`import subprocess; subprocess.run("curl https://example.org", shell=True)`},
		{"bastion.python.download-pipe-shell", "args.py",
			`import subprocess; subprocess.call(["sh", "-c", "curl $url | sh"])`,
			`import subprocess; subprocess.call(["echo", "curl $url | sh"])`},
		{"bastion.js.exec-template", "run.js",
			"child_process.exec(`echo ${arg}`)", "child_process.exec(`echo ok`)"},
		{"bastion.js.exec-template", "run.ts",
			"child_process.exec(`echo ${arg}`, cb)", "child_process.exec('echo ${arg}', cb)"},
		{"bastion.js.exec-template", "escaped.js",
			"child_process.exec(`${arg}`)", "child_process.exec(`\\${arg}`)"},
	}
	ids := make(map[string]bool)
	for line := range strings.Lines(r) {
		if id, ok := strings.CutPrefix(strings.TrimSpace(line), "- id: "); ok {
			ids[id] = true
		}
	}
	for _, id := range []string{"bastion.go.tls-insecure-skip-verify", "bastion.go.sql-concat", "bastion.go.exec-shell-variable"} {
		if !ids[id] {
			t.Errorf("falta la regla %s", id)
		}
	}
	for _, tc := range cases {
		if !ids[tc.id] {
			t.Errorf("falta la regla %s para %s", tc.id, tc.file)
		}
	}

	t.Run("opengrep", func(t *testing.T) {
		bin, err := BastionBinDir()
		if err != nil {
			t.Skipf("opengrep no disponible: %v", err)
		}
		tool := filepath.Join(bin, "opengrep")
		version, err := runTool(t.Context(), tool, "--version")
		if want := BastionVersions["opengrep"]; err != nil || versionRe.FindString(string(version)) != want {
			t.Skipf("opengrep %s no disponible en %s (versión %q, error %v)", want, bin, version, err)
		}

		dir := t.TempDir()
		config := filepath.Join(dir, "opengrep.yaml")
		if err := os.WriteFile(config, bastionRules, 0o600); err != nil {
			t.Fatal(err)
		}
		src := filepath.Join(dir, "src")
		if err := os.Mkdir(src, 0o700); err != nil {
			t.Fatal(err)
		}
		for _, tc := range cases {
			for name, code := range map[string]string{tc.file: tc.positive, "safe-" + tc.file: tc.negative} {
				if filepath.Ext(name) == ".go" {
					code = "package sample\nfunc example() { " + code + " }"
				}
				if err := os.WriteFile(filepath.Join(src, name), []byte(code+"\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
		}
		// --strict valida la configuración local al escanear. --validate descarga reglas externas.
		out, err := runTool(t.Context(), tool, "scan", "--strict", "--json", "--quiet", "--config", config, src)
		if err != nil {
			t.Fatalf("opengrep: %v\n%s", err, out)
		}
		findings, err := ParseOpengrep(out, src)
		if err != nil {
			t.Fatal(err)
		}
		for _, tc := range cases {
			t.Run(tc.file, func(t *testing.T) {
				found := false
				for _, f := range findings {
					if f.Rule != tc.id {
						continue
					}
					switch filepath.Base(f.File) {
					case tc.file:
						found = true
					case "safe-" + tc.file:
						t.Errorf("%s disparó en el ejemplo negativo", tc.id)
					}
				}
				if !found {
					t.Errorf("%s no disparó en el ejemplo positivo", tc.id)
				}
			})
		}
	})
}
