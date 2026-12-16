package reviewers

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"blackfactory/builder/buildtest"
)

func TestParseReportConfidence(t *testing.T) {
	t.Parallel()
	v, fs, err := ParseReport("- [P1|8] a.go:3 — falla — entrada vacía\n- [P2] a.go:9 -- nombre -- confuso\n")
	if err != nil || v != VerdictFindings || fs[0].Confidence != 8 || fs[1].Confidence != 0 {
		t.Fatalf("%v %+v %v", v, fs, err)
	}
	for _, bad := range []string{"- [P1|0] a.go:3 — x — y", "- [P1|11] a.go:3 — x — y", "- [P1|] a.go:3 — x — y"} {
		if _, _, err := ParseReport(bad); err == nil {
			t.Fatalf("debía rechazar %q", bad)
		}
	}
}

func TestParseReportHumanBlock(t *testing.T) {
	t.Parallel()
	in := "[✅ LGTM]\n\n## Para la persona\n- prioridad: a.go, b.go, a.go\n- esfuerzo: 2\n" +
		"- fallo: pánico — a.go:Parse — entrada vacía — TestParseVacio\n- ftd: cumple — valida la entrada\n- ftd: persona — el botón se ve bien\n"
	v, fs, h, err := ParseReportFull(in)
	if err != nil || v != VerdictLGTM || len(fs) != 0 || h == nil {
		t.Fatalf("%v %v %+v %v", v, fs, h, err)
	}
	if strings.Join(h.Priority, ",") != "a.go,b.go" || h.Effort != 2 || len(h.Failures) != 1 || h.Failures[0].Detected != "TestParseVacio" || len(h.FTD) != 2 {
		t.Fatalf("%+v", h)
	}
	// Con hallazgos también vale, y el veredicto no cambia.
	if v, fs, h, err := ParseReportFull("- [P1|9] a.go:1 — x — y\n## Para la persona\n- esfuerzo: 5\n"); err != nil || v != VerdictFindings || len(fs) != 1 || h.Effort != 5 {
		t.Fatalf("%v %v %+v %v", v, fs, h, err)
	}
	for _, bad := range []string{
		"[✅ LGTM]\n## Para la persona\n",                                                 // vacío
		"[✅ LGTM]\n## Para la persona\n- esfuerzo: 6\n",                                  // fuera de rango
		"[✅ LGTM]\n## Para la persona\n- esfuerzo: 2\n- esfuerzo: 3\n",                   // repetido
		"[✅ LGTM]\n## Para la persona\n- fallo: solo — tres — partes\n",                  // faltan partes
		"[✅ LGTM]\n## Para la persona\n- ftd: quizá — algo\n",                            // estado desconocido
		"[✅ LGTM]\n## Para la persona\n- otra cosa\n",                                    // línea libre
		"[✅ LGTM]\n## Para la persona\n- prioridad: a,b,c,d,e,f\n",                       // demasiados
		"Todo bien\n## Para la persona\n- esfuerzo: 1\n",                                 // veredicto inválido
		"[✅ LGTM]\n## Para la persona\n" + strings.Repeat("- fallo: a — b — c — d\n", 4), // más de 3
	} {
		if _, _, _, err := ParseReportFull(bad); err == nil {
			t.Fatalf("debía rechazar:\n%s", bad)
		}
	}
}

func TestMergeBrief(t *testing.T) {
	t.Parallel()
	f := FailureMode{What: "a", Where: "b", Trigger: "c", Detected: "d"}
	b := MergeBrief([]Report{
		{Reviewer: "quality", Human: &Human{Priority: []string{"a.go"}, Effort: 2, Failures: []FailureMode{f}, FTD: []FTDItem{{FTDMet, "x"}, {FTDNotMet, "y"}}}},
		{Reviewer: "security"},
		{Reviewer: "ux", Human: &Human{Priority: []string{"b.go", "a.go"}, Effort: 4, Failures: []FailureMode{f}}},
	})
	if strings.Join(b.Priority, ",") != "a.go,b.go" || b.Effort != 4 || len(b.Failures) != 1 || strings.Join(b.From, ",") != "quality,ux" {
		t.Fatalf("%+v", b)
	}
	out := b.Render()
	if strings.Index(out, "[no cumple]: y") > strings.Index(out, "[cumple]: x") || !strings.Contains(out, "Esfuerzo de revisión: 4 de 5") {
		t.Fatalf("lo que no cumple va primero:\n%s", out)
	}
	if (Brief{}).Render() != "" {
		t.Fatal("vacío no muestra nada")
	}
}

func TestSubmitHumanBlockCitesChangedFiles(t *testing.T) {
	t.Parallel()
	b := buildtest.Built(t, buildtest.Options{Files: map[string]string{"src/a.go": "package a\n"}, Covers: []string{"src/"}})
	p, err := Packet(b.TaskDir, b.Vault, buildtest.Now)
	if err != nil {
		t.Fatal(err)
	}
	write := func(s string) string {
		f := filepath.Join(t.TempDir(), "r.md")
		os.WriteFile(f, []byte(s), 0o644)
		return f
	}
	if _, err := Submit(b.TaskDir, p.ID, "quality", write("[✅ LGTM]\n## Para la persona\n- prioridad: otro.go\n"), buildtest.Now); err == nil || !strings.Contains(err.Error(), "prioridad") {
		t.Fatalf("debía rechazar un archivo no cambiado: %v", err)
	}
	rep, err := Submit(b.TaskDir, p.ID, "quality", write("[✅ LGTM]\n## Para la persona\n- prioridad: src/a.go\n- esfuerzo: 1\n"), buildtest.Now)
	if err != nil || rep.Verdict != VerdictLGTM || rep.Human == nil || rep.Human.Effort != 1 {
		t.Fatalf("%+v %v", rep, err)
	}
}
