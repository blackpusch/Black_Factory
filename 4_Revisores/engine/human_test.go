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
	// El veredicto sigue siendo estricto.
	if _, _, _, err := ParseReportFull("Todo bien\n## Para la persona\n- esfuerzo: 1\n"); err == nil {
		t.Fatal("debía rechazar un veredicto inválido")
	}
}

// Regla R24 de BCSX: una entrada mal escrita del bloque «Para la persona» se descarta
// y se cuenta; nunca invalida el informe (caso real: E6 de the-game, donde un
// «fallo» de tres partes tumbó la tarea tras agotar los reintentos).
func TestParseHumanDropsInvalidEntries(t *testing.T) {
	t.Parallel()
	const head = "[✅ LGTM]\n## Para la persona\n"
	e6 := "- fallo: tras crear el id con éxito, si la relectura falla, `_create_device_id` (online_session.gd:140) emite dos líneas de error — " +
		"el archivo recién escrito se vuelve ilegible entre `rename` y la relectura — nada lo detectaría («nada»)\n"
	for _, c := range []struct {
		name, in                 string
		nilHuman                 bool
		effort, fails, prio, ftd int
		dropped                  int
	}{
		{name: "vacío", in: head, nilHuman: true},
		{name: "esfuerzo fuera de rango", in: head + "- esfuerzo: 6\n", dropped: 1},
		{name: "esfuerzo repetido", in: head + "- esfuerzo: 2\n- esfuerzo: 3\n", effort: 2, dropped: 1},
		{name: "fallo de tres partes", in: head + "- fallo: solo — tres — partes\n", dropped: 1},
		{name: "fallo real de E6", in: head + "- fallo: a — b — c — d\n" + e6 + "- esfuerzo: 2\n", effort: 2, fails: 1, dropped: 1},
		{name: "prioridad vacía", in: head + "- prioridad: , ``\n- esfuerzo: 1\n", effort: 1, dropped: 1},
		{name: "ftd desconocido", in: head + "- ftd: quizá — algo\n- ftd: cumple — x\n", ftd: 1, dropped: 1},
		{name: "línea libre", in: head + "- otra cosa\n- esfuerzo: 1\n", effort: 1, dropped: 1},
		{name: "demasiadas prioridades", in: head + "- prioridad: a,b,c,d,e,f,g\n", prio: 5, dropped: 2},
		{name: "más de 3 fallos", in: head + strings.Repeat("- fallo: a — b — c — d\n", 4), fails: 3, dropped: 1},
		{name: "más de 20 ftd", in: head + strings.Repeat("- ftd: cumple — x\n", 21), ftd: 20, dropped: 1},
	} {
		v, _, h, err := ParseReportFull(c.in)
		if err != nil || v != VerdictLGTM {
			t.Fatalf("%s: el informe debía aceptarse: %v", c.name, err)
		}
		if c.nilHuman {
			if h != nil {
				t.Fatalf("%s: bloque vacío → nil, hay %+v", c.name, h)
			}
			continue
		}
		if h == nil || h.Effort != c.effort || len(h.Failures) != c.fails || len(h.Priority) != c.prio || len(h.FTD) != c.ftd || len(h.Dropped) != c.dropped {
			t.Fatalf("%s: %+v", c.name, h)
		}
	}
	// El incidente completo: el P1|8 del mismo informe se conserva íntegro.
	v, fs, h, err := ParseReportFull("- [P1|8] a.gd:111 — printerr sin aserción — archivo vacío\n" + head[len("[✅ LGTM]\n"):] + e6)
	if err != nil || v != VerdictFindings || len(fs) != 1 || fs[0].Severity != "P1" || fs[0].Confidence != 8 || h == nil || len(h.Dropped) != 1 || !strings.HasPrefix(h.Dropped[0], "- fallo: tras crear") {
		t.Fatalf("%v %+v %+v %v", v, fs, h, err)
	}
	// Rayas de más: las sobrantes quedan en la última parte; cada parte, sin espacios.
	_, _, h, _ = ParseReportFull("[✅ LGTM]\n## Para la persona\n- fallo:  qué  — dónde — cuándo — señal — con raya\n- prioridad: `a.go`, b.go\n")
	if h == nil || len(h.Failures) != 1 || h.Failures[0].What != "qué" || h.Failures[0].Detected != "señal — con raya" || strings.Join(h.Priority, ",") != "a.go,b.go" {
		t.Fatalf("%+v", h)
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
	// Solo descartes: el bloque se muestra igual, con el número (nunca el texto).
	d := MergeBrief([]Report{{Reviewer: "quality", Human: &Human{Dropped: []string{"x", "y"}}}, {Reviewer: "security", Human: &Human{Dropped: []string{"z"}}}, {Reviewer: "ux", Human: &Human{}}})
	if d.Empty() || d.Dropped != 3 || strings.Join(d.From, ",") != "quality,security" || !strings.Contains(d.Render(), "Aviso: 3 líneas de «Para la persona» descartadas por formato") {
		t.Fatalf("%+v\n%s", d, d.Render())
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
	// Un archivo de prioridad que no está entre los cambiados se descarta y se
	// cuenta; el informe se acepta (antes lo rechazaba entero).
	rep, err := Submit(b.TaskDir, p.ID, "quality", write("[✅ LGTM]\n## Para la persona\n- prioridad: otro.go\n"), buildtest.Now)
	if err != nil || rep.Human == nil || len(rep.Human.Priority) != 0 || len(rep.Human.Dropped) != 1 {
		t.Fatalf("debía descartar el archivo no cambiado: %+v %v", rep.Human, err)
	}
	rep, err = Submit(b.TaskDir, p.ID, "quality", write("[✅ LGTM]\n## Para la persona\n- prioridad: `src/a.go`, otro.go\n"), buildtest.Now)
	if err != nil || rep.Human == nil || strings.Join(rep.Human.Priority, ",") != "src/a.go" || len(rep.Human.Dropped) != 1 {
		t.Fatalf("%+v %v", rep.Human, err)
	}
	rep, err = Submit(b.TaskDir, p.ID, "quality", write("[✅ LGTM]\n## Para la persona\n- prioridad: src/a.go\n- esfuerzo: 1\n"), buildtest.Now)
	if err != nil || rep.Verdict != VerdictLGTM || rep.Human == nil || rep.Human.Effort != 1 {
		t.Fatalf("%+v %v", rep, err)
	}
}
