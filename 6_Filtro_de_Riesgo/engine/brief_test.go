package riskgate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// El bloque «Para la persona» de los informes llega a gate.md en una ruta
// HITL y no cambia la ruta ni los motivos.
func TestGateHumanBrief(t *testing.T) {
	t.Parallel()
	brief := "[✅ LGTM]\n## Para la persona\n- prioridad: src/a.go\n- esfuerzo: 2\n- ftd: no cumple — falta el caso vacío\n- fallo: solo — tres — partes\n"
	reports := map[string]string{}
	for _, r := range []string{"quality", "security", "ux", "ui"} {
		reports[r] = brief
	}
	task, _ := pipeline(t, opts{files: map[string]string{"src/a.go": "package a\n"}, covers: []string{"src/"}, reports: reports})
	r, err := Check(task, []string{"revisión asistida"}, now)
	if err != nil || r.Route != RouteHITL {
		t.Fatalf("%+v %v", r, err)
	}
	md, _ := os.ReadFile(filepath.Join(task, "gate", "gate.md"))
	if !strings.Contains(string(md), "    Mira primero: src/a.go") || !strings.Contains(string(md), "Documento [no cumple]: falta el caso vacío") ||
		!strings.Contains(string(md), "Aviso: 1 línea de «Para la persona» descartada por formato") {
		t.Fatalf("gate.md sin el bloque:\n%s", md)
	}
	if b := HumanBrief(task); b.Effort != 2 || len(b.From) == 0 {
		t.Fatalf("%+v", b)
	}
	if b := HumanBrief(t.TempDir()); !b.Empty() {
		t.Fatalf("sin panel no hay bloque: %+v", b)
	}
}

// Un bloque cuyas entradas se descartaron todas (formato o archivos no
// cambiados) se muestra igual, con el número: no desaparece del gate.
func TestGateHumanBriefOnlyDropped(t *testing.T) {
	t.Parallel()
	brief := "[✅ LGTM]\n## Para la persona\n- prioridad: otro.go\n- fallo: solo — tres — partes\n"
	reports := map[string]string{}
	for _, r := range []string{"quality", "security", "ux", "ui"} {
		reports[r] = brief
	}
	task, _ := pipeline(t, opts{files: map[string]string{"src/a.go": "package a\n"}, covers: []string{"src/"}, reports: reports})
	if _, err := Check(task, []string{"revisión asistida"}, now); err != nil {
		t.Fatal(err)
	}
	md, _ := os.ReadFile(filepath.Join(task, "gate", "gate.md"))
	if !strings.Contains(string(md), "Aviso: 2 líneas de «Para la persona» descartadas por formato") || strings.Contains(string(md), "otro.go") {
		t.Fatalf("gate.md debía mostrar solo el número de descartes:\n%s", md)
	}
}
