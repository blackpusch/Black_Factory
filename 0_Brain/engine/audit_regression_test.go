package brain

import (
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
	logRaw, _ := os.ReadFile(filepath.Join(v, "log.md"))
	if strings.Contains(string(logRaw), "[APPLY]") {
		t.Fatalf("no debe registrarse éxito sin índice:\n%s", logRaw)
	}
	os.Remove(filepath.Join(v, ".index"))
	if _, err := ApplyUpdate(v, ApplyOptions{ProposalPath: res.ProposalPath}); err != nil {
		t.Fatal(err)
	}
	logRaw, _ = os.ReadFile(filepath.Join(v, "log.md"))
	if strings.Count(string(logRaw), "[APPLY]") != 1 {
		t.Fatalf("un solo éxito tras el reintento:\n%s", logRaw)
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
