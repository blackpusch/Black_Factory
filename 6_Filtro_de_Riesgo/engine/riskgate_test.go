package riskgate

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	approver "blackfactory/approver"
	builder "blackfactory/builder"
	reviewers "blackfactory/reviewers"
)

var now = time.Date(2026, 11, 26, 18, 0, 0, 0, time.UTC)

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

type opts struct {
	files   map[string]string
	covers  string // valor de covers_paths
	docType string
	zones   string // filas extra de risk_zones.md
	reports map[string]string
}

// pipeline monta repo + worktree + tarea + documento + bóveda, genera el
// paquete, entrega los informes y deja la decisión de 5_Cycle_Approver.
func pipeline(t *testing.T, o opts) (task, wt string) {
	t.Helper()
	base := t.TempDir()
	repo := filepath.Join(base, "app")
	os.MkdirAll(repo, 0o755)
	os.WriteFile(filepath.Join(repo, "README.md"), []byte("app\n"), 0o644)
	runGit(t, repo, "init", "-q")
	runGit(t, repo, "config", "user.email", "t@t")
	runGit(t, repo, "config", "user.name", "t")
	runGit(t, repo, "config", "commit.gpgsign", "false")
	runGit(t, repo, "add", "-A")
	runGit(t, repo, "commit", "-qm", "init")
	wt = filepath.Join(base, "wt")
	runGit(t, repo, "worktree", "add", "-q", "-b", "bf/x", wt)
	for p, c := range o.files {
		os.MkdirAll(filepath.Dir(filepath.Join(wt, p)), 0o755)
		os.WriteFile(filepath.Join(wt, p), []byte(c), 0o644)
	}
	runGit(t, wt, "add", "-A")
	runGit(t, wt, "commit", "-qm", "build")
	doc := filepath.Join(base, "x.md")
	os.WriteFile(doc, []byte("---\nid: x\ntype: ftd\ncovers_paths: "+o.covers+"\n---\n# X\n"), 0o644)
	if o.docType == "" {
		o.docType = "ftd"
	}
	task = filepath.Join(base, "task")
	os.MkdirAll(task, 0o755)
	bc, _ := exec.Command("git", "-C", repo, "rev-parse", "HEAD").Output()
	js, _ := json.Marshal(builder.Manifest{Doc: doc, DocType: o.docType, Repo: repo, Worktree: wt, Branch: "bf/x", BaseCommit: strings.TrimSpace(string(bc))})
	os.WriteFile(filepath.Join(task, "build.json"), js, 0o644)
	vault := filepath.Join(base, "vault")
	os.MkdirAll(filepath.Join(vault, "wiki"), 0o755)
	os.WriteFile(filepath.Join(vault, "wiki", "risk_zones.md"), []byte("| ID | P | Rutas | Nivel |\n"+o.zones), 0o644)
	p, err := reviewers.Packet(task, vault, now)
	if err != nil {
		t.Fatal(err)
	}
	for _, role := range p.Required {
		content, ok := o.reports[role]
		if !ok {
			content = "[✅ LGTM]"
		}
		f := filepath.Join(t.TempDir(), role+".md")
		os.WriteFile(f, []byte(content), 0o644)
		if _, err := reviewers.Submit(task, role, f, now); err != nil {
			t.Fatalf("submit %s: %v", role, err)
		}
	}
	if _, err := approver.Decide(task, 0, now); err != nil {
		t.Fatal(err)
	}
	return task, wt
}

func TestRoutes(t *testing.T) {
	cases := []struct {
		name   string
		o      opts
		route  string
		reason string
	}{
		{"código acotado", opts{files: map[string]string{"src/export.go": "package x\n"}, covers: "[src/]"}, RouteFast, ""},
		{"nota P2 no bloquea", opts{files: map[string]string{"src/export.go": "package x\n"}, covers: "[src/]", reports: map[string]string{"quality": "- [P2] src/export.go:1 — pulir — mensaje"}}, RouteFast, ""},
		{"nivel 2 (auth)", opts{files: map[string]string{"src/auth/login.go": "package a\n"}, covers: "[src/]"}, RouteHITL, "nivel de riesgo 2"},
		{"zona de riesgo", opts{files: map[string]string{"src/export/o.go": "package e\n"}, covers: "[src/]", zones: "| `RZ-9` | `p` | `src/export/` | `ALTO` | PR | x |\n"}, RouteHITL, "RZ-9"},
		{"base de datos", opts{files: map[string]string{"src/db/query.go": "package db\n"}, covers: "[src/]"}, RouteHITL, "G3"},
		{"fuera de alcance", opts{files: map[string]string{"src/a.go": "package a\n", "tools/b.go": "package b\n"}, covers: "[src/]"}, RouteHITL, "tools/b.go"},
		{"sin alcance", opts{files: map[string]string{"src/a.go": "package a\n"}, covers: "[]"}, RouteHITL, "alcance acotado"},
		{"alcance comodín", opts{files: map[string]string{"src/a.go": "package a\n"}, covers: "[\"**\"]"}, RouteHITL, "alcance acotado"},
		{"alcance comodín compuesto", opts{files: map[string]string{"src/a.go": "package a\n"}, covers: "[\"**/*\"]"}, RouteHITL, "alcance acotado"},
		{"ASDD", opts{files: map[string]string{"src/a.go": "package a\n"}, covers: "[src/]", docType: "plan"}, RouteHITL, "ASDD"},
		{"diff grande", opts{files: map[string]string{"src/big.go": strings.Repeat("// relleno de prueba\n", 6000)}, covers: "[src/]"}, RouteHITL, "diff grande"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			task, _ := pipeline(t, c.o)
			r, err := Check(task, nil, now)
			if err != nil {
				t.Fatal(err)
			}
			if r.Route != c.route || !strings.Contains(strings.Join(r.Reasons, " | "), c.reason) {
				t.Fatalf("ruta %s motivos %v; esperado %s con %q", r.Route, r.Reasons, c.route, c.reason)
			}
			st, err := GetStatus(task)
			if err != nil || st.Cleared != (c.route == RouteFast) {
				t.Fatalf("estado: %+v %v", st, err)
			}
		})
	}
}

func TestRequiresCycleApproval(t *testing.T) {
	task, _ := pipeline(t, opts{files: map[string]string{"src/a.go": "package a\n"}, covers: "[src/]",
		reports: map[string]string{"quality": "- [P1] src/a.go:1 — falla — entrada vacía"}})
	if _, err := Check(task, nil, now); err == nil || !strings.Contains(err.Error(), "REWORK") {
		t.Fatalf("sin APPROVE de 5_Cycle_Approver no se evalúa: %v", err)
	}
}

func TestForcedAndApproval(t *testing.T) {
	task, wt := pipeline(t, opts{files: map[string]string{"src/a.go": "package a\n"}, covers: "[src/]"})
	if _, err := Approve(task, "Ana", now); err == nil {
		t.Fatal("sin gate check no se aprueba")
	}
	r, err := Check(task, []string{"cambia el formato de un informe que usa finanzas"}, now)
	if err != nil || r.Route != RouteHITL {
		t.Fatalf("la evaluación asistida debe subir a HITL: %+v %v", r, err)
	}
	// Repetir check sin --hitl no retira el motivo forzado.
	if r, _ := Check(task, nil, now); r.Route != RouteHITL || len(r.Forced) != 1 {
		t.Fatalf("el motivo forzado debe conservarse: %+v", r)
	}
	if st, _ := GetStatus(task); st.Cleared {
		t.Fatal("HITL sin aprobación no puede estar despejado")
	}
	if _, err := Approve(task, " ", now); err == nil {
		t.Fatal("aprobación sin nombre")
	}
	if _, err := Approve(task, "Ana", now); err != nil {
		t.Fatal(err)
	}
	if st, err := GetStatus(task); err != nil || !st.Cleared || st.Approval.By != "Ana" {
		t.Fatalf("aprobada: %+v %v", st, err)
	}
	// Un motivo nuevo sobre el mismo código invalida la aprobación.
	if _, err := Check(task, []string{"mueve dinero de forma irreversible"}, now); err != nil {
		t.Fatal(err)
	}
	if st, _ := GetStatus(task); st.Cleared {
		t.Fatal("una aprobación no cubre motivos que la persona no vio")
	}
	if _, err := Approve(task, "Ana", now); err != nil {
		t.Fatal(err)
	}
	// Editar gate.json a mano se detecta.
	p := filepath.Join(task, "gate", "gate.json")
	raw, _ := os.ReadFile(p)
	os.WriteFile(p, []byte(strings.Replace(string(raw), `"route": "HITL"`, `"route": "FAST_TRACK"`, 1)), 0o644)
	if _, err := GetStatus(task); err == nil {
		t.Fatal("gate.json editado debe detectarse")
	}
	os.WriteFile(p, raw, 0o644)
	// Un cambio en el worktree invalida todo.
	os.WriteFile(filepath.Join(wt, "src", "a.go"), []byte("package a // cambio\n"), 0o644)
	if _, err := GetStatus(task); err == nil {
		t.Fatal("tras cambiar el worktree la compuerta no vale")
	}
}

func TestPacketTamperAndNewZones(t *testing.T) {
	task, _ := pipeline(t, opts{files: map[string]string{"src/export/o.go": "package e\n"}, covers: "[src/]"})
	if r, err := Check(task, nil, now); err != nil || r.Route != RouteFast {
		t.Fatalf("%+v %v", r, err)
	}
	// Una zona de riesgo nueva en la bóveda invalida el paquete.
	var p reviewers.PacketInfo
	raw, _ := os.ReadFile(filepath.Join(task, "review", "packet.json"))
	json.Unmarshal(raw, &p)
	rz := filepath.Join(p.Vault, "wiki", "risk_zones.md")
	orig, _ := os.ReadFile(rz)
	os.WriteFile(rz, append(orig, []byte("| `RZ-7` | `p` | `src/export/` | `ALTO` | PR | x |\n")...), 0o644)
	if _, err := GetStatus(task); err == nil {
		t.Fatal("una zona nueva debe invalidar la compuerta")
	}
	os.WriteFile(rz, orig, 0o644)
	// Editar packet.json (vaciar archivos) se detecta.
	pj := filepath.Join(task, "review", "packet.json")
	os.WriteFile(pj, []byte(strings.Replace(string(raw), `"src/export/o.go"`, ``, 1)), 0o644)
	if _, err := Check(task, nil, now); err == nil {
		t.Fatal("packet.json editado debe detectarse")
	}
	os.WriteFile(pj, raw, 0o644)
	// gate.json ilegible no borra la evaluación asistida en silencio.
	os.WriteFile(filepath.Join(task, "gate", "gate.json"), []byte("{"), 0o644)
	if _, err := Check(task, nil, now); err == nil {
		t.Fatal("gate.json ilegible debe fallar")
	}
}

func TestFastTrackNeedsNoApproval(t *testing.T) {
	task, _ := pipeline(t, opts{files: map[string]string{"src/a.go": "package a\n"}, covers: "[src/]"})
	if _, err := Check(task, nil, now); err != nil {
		t.Fatal(err)
	}
	if _, err := Approve(task, "Ana", now); err == nil {
		t.Fatal("la vía rápida no admite aprobación")
	}
}
