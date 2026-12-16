package riskgate

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	bfcore "blackfactory/pkg/bfcore"
	reviewers "blackfactory/reviewers"
)

// Los hallazgos graves de BASTION son motivo de HITL; los demás, notas.
func TestGateBastionRules(t *testing.T) {
	t.Parallel()
	p := reviewers.PacketInfo{Level: reviewers.LevelB, BastionScanned: true, Bastion: []bfcore.BastionFinding{
		{Tool: "gitleaks", Rule: "aws", File: "cfg/app.env", Line: 3, Severity: "SECRET", Grave: true},
		{Tool: "opengrep", Rule: "bastion.go.weak-hash", File: "h.go", Line: 4, Severity: "WARNING"},
	}}
	reasons, notes := contentRulesWithNotes(p)
	if !containsStr(reasons, "BASTION, hallazgos graves de seguridad: gitleaks aws en cfg/app.env:3") {
		t.Fatalf("motivos: %q", reasons)
	}
	if !containsStr(notes, "BASTION (warning): opengrep bastion.go.weak-hash en h.go:4") {
		t.Fatalf("notas: %q", notes)
	}
	p.Bastion = p.Bastion[1:]
	if reasons, _ := contentRulesWithNotes(p); len(reasons) != 0 {
		t.Fatalf("sin graves no hay motivo: %q", reasons)
	}
	// La huella del paquete incluye BASTION: un hallazgo nuevo invalida la revisión.
	a := reviewers.PacketInfo{BastionScanned: true}
	b := a
	b.Bastion = []bfcore.BastionFinding{{Tool: "trivy", Rule: "CVE-1"}}
	if samePacket(a, b) {
		t.Fatal("samePacket debe ver los hallazgos de BASTION")
	}
}

// De punta a punta: con "bastion": true en la base, el paquete corre las
// herramientas y un secreto en el diff lleva la tarea a HITL.
func TestGateBastionEndToEnd(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("scripts POSIX")
	}
	bin := t.TempDir()
	tool := func(name, body string) {
		os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body), 0o755)
	}
	tool("gitleaks", `case "$1" in --version|version) echo 8.30.1; exit 0;; esac
src="$2"; while [ $# -gt 0 ]; do [ "$1" = --report-path ] && out="$2"; shift; done
f=$(grep -rl AKIA "$src" | head -1)
if [ -n "$f" ]; then echo "[{\"RuleID\":\"aws\",\"File\":\"$f\",\"StartLine\":1,\"Description\":\"AWS key\"}]" > "$out"; else echo "[]" > "$out"; fi
`)
	tool("opengrep", `[ "$1" = --version ] && { echo 2.1.0; exit 0; }
echo '{"results":[],"errors":[]}'
`)
	tool("trivy", `[ "$1" = --version ] && { echo "Version: 0.77.0"; exit 0; }
echo '{"Results":[]}'
`)
	t.Setenv("BF_BASTION_BIN", bin)
	task, _ := pipeline(t, opts{initFiles: map[string]string{".blackfactory.json": `{"bastion": true}`},
		files: map[string]string{"src/a.go": "package a\n", "src/k.txt": "clave AKIAABCDEFGH\n"}, covers: []string{"src/"}})
	r, err := Check(task, nil, now)
	if err != nil {
		t.Fatal(err)
	}
	if r.Route != RouteHITL || !strings.Contains(strings.Join(r.Reasons, "|"), "BASTION, hallazgos graves de seguridad: gitleaks aws en src/k.txt:1") {
		t.Fatalf("ruta %s, motivos %q", r.Route, r.Reasons)
	}
	md, _ := os.ReadFile(filepath.Join(task, "review", "packet.md"))
	_, section, _ := strings.Cut(string(md), "## BASTION")
	section, _, _ = strings.Cut(section, "\n## ")
	if !strings.Contains(section, "gitleaks aws (src/k.txt:1, SECRET) **[grave]**") || strings.Contains(section, "AKIAABCDEFGH") {
		t.Fatalf("la sección BASTION debe listar el hallazgo sin el secreto:\n%s", section)
	}
	// Sin la herramienta, el gate no evalúa (fallo cerrado).
	t.Setenv("BF_BASTION_BIN", t.TempDir())
	if _, err := Check(task, nil, now); err == nil || !strings.Contains(err.Error(), "BASTION") {
		t.Fatalf("sin herramientas: %v", err)
	}
}
