package orchestrator

import (
	"errors"
	"strings"
	"testing"
)

// El reintento de formato devuelve el borrador anterior (en una valla que su
// texto no puede cerrar), salvo si el borrador o el error traen datos G4.
func TestReviewerRetryIncludesDraftExceptG4(t *testing.T) {
	t.Parallel()
	err := errors.New("línea con formato no válido")
	fb := retryFeedback(err, "- [P1|8] a.go:3 — x — y\n~~~\ntodo bien")
	if !strings.Contains(fb, "- [P1|8] a.go:3 — x — y") || !strings.Contains(fb, "sin omitir ni rebajar") || !strings.Contains(fb, "~~~~text\n") {
		t.Fatalf("debía incluir el borrador en una valla más larga:\n%s", fb)
	}
	secret := "/Users/alguien/proyecto/clave.txt"
	fb = retryFeedback(err, "todo bien "+secret)
	if strings.Contains(fb, secret) || strings.Contains(fb, "borrador anterior") {
		t.Fatalf("un borrador con G4 no se reenvía:\n%s", fb)
	}
	fb = retryFeedback(errors.New("línea no válida: \"todo bien "+secret+"\""), "todo bien "+secret)
	if strings.Contains(fb, secret) {
		t.Fatalf("un error con G4 tampoco:\n%s", fb)
	}
	long := retryFeedback(err, strings.Repeat("ñ", maxDraftBytes))
	if !strings.Contains(long, "[… recortado]") || len(long) > maxDraftBytes+1024 {
		t.Fatalf("el borrador largo se recorta: %d bytes", len(long))
	}
}
