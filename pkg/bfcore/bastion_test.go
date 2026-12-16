package bfcore

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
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
	if !strings.Contains(r, "rules:") || strings.Contains(r, "--config auto") && !strings.Contains(r, "nunca --config auto") {
		t.Fatalf("reglas: %.200s", r)
	}
	for _, id := range []string{"bastion.go.tls-insecure-skip-verify", "bastion.go.sql-concat", "bastion.go.exec-shell-variable"} {
		if !strings.Contains(r, "id: "+id) {
			t.Errorf("falta la regla %s", id)
		}
	}
}
