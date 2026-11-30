package brain

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func newAuditVault(t *testing.T) string {
	t.Helper()
	v := filepath.Join(t.TempDir(), "vault")
	if err := InitVault(v, filepath.Join("..", "schemas")); err != nil {
		t.Fatal(err)
	}
	return v
}

// Actualizar solo el cuerpo conserva los campos propios (work_item, listas…).
func TestProposeKeepsExtraFields(t *testing.T) {
	v := newAuditVault(t)
	doc := filepath.Join(v, "projects", "p", "ftd", "x.md")
	os.MkdirAll(filepath.Dir(doc), 0o755)
	os.WriteFile(doc, []byte("---\nid: ftd-p-x\ntitle: \"X\"\ntype: ftd\nproject: p\nstatus: in-progress\ntags: [ftd]\ncovers_paths: [src/]\nverified_head: \"\"\nupdated_at: \"2026-11-26\"\nwork_item: WI-20261126-001\nbranch: \"bf/x\"\naffected: [\"a,b.csv\", src/]\napproval_hash: \"abc\"\n---\n# X\n\nCuerpo viejo.\n"), 0o644)
	res, err := ProposeUpdate(v, ProposeRequest{TargetPath: "projects/p/ftd/x.md", Title: "X", Project: "p", Content: "# X\n\nCuerpo nuevo.\n"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ApplyUpdate(v, ApplyOptions{ProposalPath: res.ProposalPath}); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(doc)
	d, err := ParseDocument("x.md", string(raw))
	if err != nil {
		t.Fatal(err)
	}
	if d.Meta.Extra["work_item"] != "WI-20261126-001" || d.Meta.Extra["branch"] != "bf/x" || d.Meta.Extra["approval_hash"] != "abc" ||
		strings.Join(d.Meta.ExtraLists["affected"], "|") != "a,b.csv|src/" || !strings.Contains(d.Body, "Cuerpo nuevo.") {
		t.Fatalf("campos propios perdidos:\n%s", raw)
	}
}

// El éxito en log.md solo se registra con el índice actualizado.
func TestApplyLogsSuccessOnlyAfterIndex(t *testing.T) {
	v := newAuditVault(t)
	res, err := ProposeUpdate(v, ProposeRequest{TargetPath: "wiki/nota.md", Title: "Nota", Project: "p", Content: "# Nota\n\nTexto.\n"})
	if err != nil {
		t.Fatal(err)
	}
	// Índice imposible: .index es un archivo.
	os.RemoveAll(filepath.Join(v, ".index"))
	os.WriteFile(filepath.Join(v, ".index"), []byte("x"), 0o644)
	if _, err := ApplyUpdate(v, ApplyOptions{ProposalPath: res.ProposalPath}); err == nil {
		t.Fatal("un fallo de indexación debe devolverse")
	}
	okLines := func() int {
		raw, _ := os.ReadFile(filepath.Join(v, "log.md"))
		n := 0
		for _, ln := range strings.Split(string(raw), "\n") {
			if strings.Contains(ln, "status=OK") && strings.Contains(ln, "target=wiki/nota.md") {
				n++
			}
		}
		return n
	}
	if okLines() != 0 {
		t.Fatal("no debe registrarse éxito sin índice")
	}
	// Con el índice aún roto, el reintento recupera el journal pero tampoco registra éxito.
	if _, err := ApplyUpdate(v, ApplyOptions{ProposalPath: res.ProposalPath}); err == nil || okLines() != 0 {
		t.Fatalf("la recuperación no debe registrar éxito sin índice: %v (líneas OK: %d)", err, okLines())
	}
	os.Remove(filepath.Join(v, ".index"))
	// Con el índice reparado, el reintento completa la operación (recuperación hacia
	// adelante del journal) y la da por aplicada.
	if _, err := ApplyUpdate(v, ApplyOptions{ProposalPath: res.ProposalPath}); err != nil && !errors.Is(err, ErrProposalAlreadyApplied) {
		t.Fatal(err)
	}
	if okLines() != 1 {
		t.Fatalf("un solo éxito tras el reintento: %d", okLines())
	}
	if _, err := os.Stat(filepath.Join(v, ".brain-journal.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("el journal debe eliminarse al completar: %v", err)
	}
	if _, err := os.Stat(filepath.Join(v, ".index", "brain.db")); err != nil {
		t.Fatalf("el índice debe existir tras completar: %v", err)
	}
}

// Dos propuestas en el mismo segundo y destino no comparten nombre.
func TestProposalNamesAreReserved(t *testing.T) {
	dir := t.TempDir()
	id1, p1, err1 := allocateProposalPath(dir, "wiki/n.md")
	id2, p2, err2 := allocateProposalPath(dir, "wiki/n.md")
	if err1 != nil || err2 != nil || id1 == id2 || p1 == p2 {
		t.Fatalf("%s %s %v %v", id1, id2, err1, err2)
	}
}

// La allowlist admite los documentos de la tubería en projects/<p>/{ftd,specs,plans}/
// y sigue rechazando otras subcarpetas, profundidades y nombres inválidos.
func TestAllowlistProjectDocs(t *testing.T) {
	for _, ok := range []string{"projects/app.md", "projects/app/ftd/cambio-de-prueba.md", "projects/app/specs/export.md", "projects/app/plans/export.md"} {
		if !isAllowedCanonicalTarget(ok) {
			t.Errorf("debe admitirse: %s", ok)
		}
	}
	for _, bad := range []string{"projects/app/otros/x.md", "projects/app/ftd/sub/x.md", "projects/app/ftd.md", "projects/App/ftd/x.md", "projects/app/ftd/X Y.md", "projects/app/ftd/con.md", "projects/app/ftd/x.txt"} {
		if isAllowedCanonicalTarget(bad) {
			t.Errorf("debe rechazarse: %s", bad)
		}
	}
}

// Una bóveda bajo un directorio con nombre corto de Windows (RUNNER~1) acepta
// sus propuestas por ruta absoluta; una ~ en la parte relativa a la bóveda se
// sigue rechazando.
func TestProposalPathUnderShortNameVault(t *testing.T) {
	v := filepath.Join(t.TempDir(), "RUNNER~1", "vault")
	if err := InitVault(v, filepath.Join("..", "schemas")); err != nil {
		t.Fatal(err)
	}
	res, err := ProposeUpdate(v, ProposeRequest{TargetPath: "wiki/nota.md", Title: "Nota", Project: "p", Content: "# Nota\n\nTexto.\n"})
	if err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(res.ProposalPath) {
		t.Fatalf("se esperaba una ruta absoluta: %s", res.ProposalPath)
	}
	if _, err := ApplyUpdate(v, ApplyOptions{ProposalPath: res.ProposalPath}); err != nil {
		t.Fatalf("la ruta absoluta dentro de la bóveda debe aceptarse: %v", err)
	}
	abs, _ := filepath.Abs(v)
	bad := filepath.Join(abs, "_proposals", "PATCH~1.md")
	if _, err := resolveProposalFile(abs, bad); err == nil || !strings.Contains(err.Error(), "caracteres prohibidos") {
		t.Fatalf("una ~ dentro de la bóveda debe rechazarse: %v", err)
	}
}
