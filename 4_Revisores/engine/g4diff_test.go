package reviewers

import (
	"fmt"
	"sort"
	"strings"
	"testing"
)

// pemHeader dispara G4; se construye por concatenación para que el diff de
// esta prueba no lo contenga literal.
var pemHeader = "-----BEGIN RSA " + "PRIV" + "ATE KEY-----"

func hitKeys(hits []G4Hit) []string {
	seen := map[string]bool{}
	var keys []string
	for _, h := range hits {
		k := fmt.Sprintf("%s:%d:%v", h.File, h.Line, h.InTest)
		if !seen[k] {
			seen[k] = true
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	return keys
}

func TestScanG4DiffAttributesFileLineAndInTest(t *testing.T) {
	t.Parallel()
	diff := strings.Join([]string{
		"diff --git a/src/app.go b/src/app.go",
		"index 1111111..2222222 100644",
		"--- a/src/app.go",
		"+++ b/src/app.go",
		// La cabecera del trozo lleva el aviso en su contexto de función: no cuenta.
		"@@ -10,4 +12,4 @@ func f() { " + pemHeader + " }",
		// Contexto: antigua 10, nueva 12.
		" sin avisos",
		// Eliminada: antigua 11.
		"-" + pemHeader,
		// Añadida: nueva 13.
		"+sin avisos tampoco",
		// Contexto: nueva 14 (antigua 12); debe situarse con la línea nueva.
		" " + pemHeader,
		"diff --git a/src/app_test.go b/src/app_test.go",
		"index 3333333..4444444 100644",
		"--- a/src/app_test.go",
		"+++ b/src/app_test.go",
		"@@ -1,2 +1,3 @@",
		" package x",
		// Añadida en la prueba: nueva 2.
		"+var k = `" + pemHeader + "`",
		" // fin",
	}, "\n")
	hits := ScanG4Diff(diff)
	got := hitKeys(hits)
	want := []string{"src/app.go:11:false", "src/app.go:14:false", "src/app_test.go:2:true"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("avisos G4 por archivo y línea: got %v, want %v\n%+v", got, want, hits)
	}
	for _, h := range hits {
		if strings.TrimSpace(h.Message) == "" {
			t.Fatalf("cada aviso debe llevar el mensaje de la regla: %+v", h)
		}
		if strings.Contains(h.Message, "BEGIN") {
			t.Fatalf("el aviso no debe transcribir el valor sensible: %+v", h)
		}
	}
}

func TestScanG4DiffSkipsHeadersAndScansDocs(t *testing.T) {
	t.Parallel()
	home := "/Us" + "ers/alice/x"
	// Ninguna línea de cabecera genera avisos, aunque contenga datos sensibles.
	headersOnly := strings.Join([]string{
		"diff --git a/docs/guia.md b/docs/guia.md",
		"index 5555555..6666666 100644 " + pemHeader,
		"--- a/docs/guia.md",
		"+++ b/docs/guia.md",
		"@@ -1 +1 @@ " + home,
	}, "\n")
	if hits := ScanG4Diff(headersOnly); len(hits) != 0 {
		t.Fatalf("las cabeceras del diff no se escanean: %+v", hits)
	}
	// La documentación sí se escanea (a diferencia de ScanSignals).
	doc := headersOnly + "\n+" + pemHeader + "\n"
	hits := ScanG4Diff(doc)
	if got := strings.Join(hitKeys(hits), ","); got != "docs/guia.md:1:false" {
		t.Fatalf("la documentación también pasa por G4: %v (%+v)", got, hits)
	}
}

func TestScanG4DiffDeletedFileUsesOldPath(t *testing.T) {
	t.Parallel()
	diff := strings.Join([]string{
		"diff --git a/tests/data.txt b/tests/data.txt",
		"deleted file mode 100644",
		"index 7777777..0000000",
		"--- a/tests/data.txt",
		"+++ /dev/null",
		"@@ -1,2 +0,0 @@",
		"-uno",
		"-" + pemHeader,
	}, "\n")
	hits := ScanG4Diff(diff)
	if got := strings.Join(hitKeys(hits), ","); got != "tests/data.txt:2:true" {
		t.Fatalf("una línea eliminada se sitúa con la ruta y la línea anteriores: %v (%+v)", got, hits)
	}
}

func TestG4HitString(t *testing.T) {
	t.Parallel()
	h := G4Hit{File: "src/a.go", Line: 7, Message: "aviso"}
	if got := h.String(); got != "src/a.go:7: aviso" {
		t.Fatalf("formato fuera de pruebas: %q", got)
	}
	h.InTest = true
	if got := h.String(); got != "src/a.go:7: aviso [prueba]" {
		t.Fatalf("formato en pruebas: %q", got)
	}
}
