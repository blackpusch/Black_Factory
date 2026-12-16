package reviewers

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"blackfactory/builder/buildtest"
)

func TestSplitDiff(t *testing.T) {
	t.Parallel()
	f := func(name string, n int) string {
		return "diff --git a/" + name + " b/" + name + "\n" + strings.Repeat("+x\n", n)
	}
	diff := f("a", 10) + f("b", 10) + f("c", 100) + strings.TrimRight(f("d", 1), "\n")
	got := SplitDiff(diff, 100)
	if len(got) != 3 || !strings.HasPrefix(got[0], "diff --git a/a") || !strings.Contains(got[0], "diff --git a/b") ||
		!strings.HasPrefix(got[1], "diff --git a/c") || !strings.HasPrefix(got[2], "diff --git a/d") {
		t.Fatalf("%d trozos: %q", len(got), got)
	}
	if strings.Join(got, "\n") != strings.TrimRight(diff, "\n") {
		t.Fatal("los trozos deben reconstruir el diff")
	}
}

func TestMergeChunkReports(t *testing.T) {
	t.Parallel()
	got, err := MergeChunkReports([]string{"[✅ LGTM]", "[✅ LGTM]\n## Para la persona\n- esfuerzo: 2\n- ftd: cumple — a\n"})
	if err != nil || !strings.HasPrefix(got, "[✅ LGTM]\n") || !strings.Contains(got, "- esfuerzo: 2") {
		t.Fatalf("%q %v", got, err)
	}
	got, err = MergeChunkReports([]string{
		"- [P2|6] a.go:1 — menor — x\n  detalle a\n## Para la persona\n- esfuerzo: 2\n- ftd: cumple — punto 1\n",
		"[✅ LGTM]",
		"- [P0|9] b.go:4 — grave — y\n- [P2|6] a.go:1 — menor — x\n## Para la persona\n- esfuerzo: 4\n- ftd: no cumple — punto 1\n",
	})
	if err != nil {
		t.Fatal(err)
	}
	v, fs, h, err := ParseReportFull(got)
	if err != nil || v != VerdictFindings || len(fs) != 2 || fs[0].Severity != "P0" || strings.Contains(got, "LGTM") || !strings.Contains(got, "  detalle a") {
		t.Fatalf("informe fundido:\n%s\n%v", got, err)
	}
	if h.Effort != 4 || len(h.FTD) != 1 || h.FTD[0].Status != FTDNotMet {
		t.Fatalf("persona: %+v", h)
	}
	// Un trozo cuyo bloque solo trae entradas descartadas no deja un
	// encabezado «Para la persona» vacío en el informe fundido.
	got, err = MergeChunkReports([]string{"[✅ LGTM]\n## Para la persona\n- esfuerzo: 9\n", "[✅ LGTM]"})
	if err != nil || strings.Contains(got, HumanHeading) {
		t.Fatalf("%q %v", got, err)
	}
	if _, err := MergeChunkReports([]string{"[✅ LGTM]", "todo bien"}); err == nil || !strings.Contains(err.Error(), "trozo 2") {
		t.Fatalf("un trozo inválido: %v", err)
	}
}

// Un diff mayor que el límite se reparte en trozos que cubren todos los
// archivos; los trozos de un paquete anterior se borran.
func TestPacketChunks(t *testing.T) {
	t.Parallel()
	files := map[string]string{}
	line := strings.Repeat("x", 99) + "\n"
	for i := 0; i < 9; i++ {
		files[fmt.Sprintf("src/f%d.txt", i)] = strings.Repeat(line, 500) // ~50 KB cada uno, ~450 KB en total
	}
	b := buildtest.Built(t, buildtest.Options{Files: files, Covers: []string{"src/"}})
	stale := filepath.Join(b.TaskDir, "review", "packet-09.md")
	os.MkdirAll(filepath.Dir(stale), 0o755)
	os.WriteFile(stale, []byte("viejo"), 0o644)
	p, err := Packet(b.TaskDir, b.Vault, buildtest.Now)
	if err != nil {
		t.Fatal(err)
	}
	if !p.DiffTruncated || len(p.Chunks) < 2 || len(p.Chunks) > MaxChunks {
		t.Fatalf("trozos: %v (%d bytes)", p.Chunks, p.DiffBytes)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatal("quedó un trozo viejo")
	}
	var all strings.Builder
	for _, c := range p.Chunks {
		raw, err := os.ReadFile(filepath.Join(b.TaskDir, "review", c))
		if err != nil || len(raw) > MaxChunkBytes+1024 || !strings.Contains(string(raw), p.ID) {
			t.Fatalf("%s: %d bytes %v", c, len(raw), err)
		}
		all.Write(raw)
	}
	for f := range files {
		if !strings.Contains(all.String(), "b/"+f) {
			t.Fatalf("falta %s en los trozos", f)
		}
	}
	md, _ := os.ReadFile(filepath.Join(b.TaskDir, "review", "packet.md"))
	if !strings.Contains(string(md), "se reparte en") {
		t.Fatalf("packet.md debe anunciar los trozos")
	}
	// El paquete recalculado (Compute) sigue coincidiendo con el escrito.
	if st, err := GetStatus(b.TaskDir); err != nil || !st.Current {
		t.Fatalf("%+v %v", st, err)
	}
}
