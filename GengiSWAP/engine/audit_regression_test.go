package ring

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// RESPLIT inválido: Git no se toca (antes se revertía antes de validar).
func TestResplitInvalidDoesNotRevert(t *testing.T) {
	r := newRig(mk("A"), v(Resplit))
	r.prep.subs = []Chunk{{ID: "A1", Spec: "s", Acceptance: []string{"x"}, VerifyCommands: []string{"v"}}}
	if _, err := r.exec(3); !errors.Is(err, ErrInvalidChunk) {
		t.Fatalf("esperaba ErrInvalidChunk, got %v", err)
	}
	if r.ws.reverts != 0 {
		t.Fatalf("una división inválida no debe revertir Git (reverts=%d)", r.ws.reverts)
	}
}

// Cierre: el último GO_NEXT guarda DONE y un único FIN junto con la decisión.
func TestLastGoNextClosesOnceWithNextBase(t *testing.T) {
	r := newRig(mk("A", "B"), v(GoNext), v(GoNext))
	r.ws.head = "h1"
	st, err := r.exec(3)
	if err != nil || st.Status != "DONE" || st.NextBase != "h1" {
		t.Fatalf("estado: %+v %v", st, err)
	}
	fins := 0
	for _, ev := range st.Events {
		if ev.Kind == "FIN" {
			fins++
		}
	}
	if fins != 1 || markDone(r.eng, st) {
		t.Fatalf("un solo FIN y markDone idempotente (fins=%d)", fins)
	}
	// Estado de una versión anterior: decisión guardada sin cierre.
	st.Status, st.Events = "RUNNING", nil
	if !markDone(r.eng, st) || st.Status != "DONE" || len(st.Events) != 1 {
		t.Fatalf("debe cerrarse al reanudar: %+v", st)
	}
}

func TestRetryLogKeepsRevertMode(t *testing.T) {
	retry := v(RetryChunk)
	retry.Revert = true
	r := newRig(mk("A"), retry, v(GoNext))
	st, err := r.exec(3)
	if err != nil {
		t.Fatal(err)
	}
	if !logHas(st, "RETRY_CHUNK (con reversión)") {
		t.Fatalf("el log debe distinguir la modalidad:\n%s", strings.Join(st.LogLines(), "\n"))
	}
}

func TestBaseRefErrorsPropagate(t *testing.T) {
	dir := t.TempDir()
	// .ring es un archivo: no se puede guardar base_ref.
	os.WriteFile(filepath.Join(dir, ".ring"), []byte("x"), 0o644)
	if err := saveBaseRef(dir, "abc"); err == nil {
		t.Fatal("un error al guardar base_ref debe propagarse")
	}
	// next_base del estado tiene prioridad sobre el archivo.
	if ref, err := loadBaseRef(context.Background(), t.TempDir(), &State{NextBase: "nb"}, &fakeWS{head: "h"}); err != nil || ref != "nb" {
		t.Fatalf("%q %v", ref, err)
	}
	// Un base_ref ilegible (directorio) es un error, no ausencia.
	d2 := t.TempDir()
	os.MkdirAll(filepath.Join(d2, ".ring", "base_ref"), 0o755)
	if _, err := loadBaseRef(context.Background(), d2, &State{}, &fakeWS{head: "h"}); err == nil {
		t.Fatal("un base_ref ilegible no debe tratarse como ausente")
	}
}

func TestRunnerBoundsOutput(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("comando POSIX")
	}
	ev, err := ShellRunner{MaxOutput: 100}.Run(context.Background(), "i=0; while [ $i -lt 20000 ]; do echo línea-$i; i=$((i+1)); done")
	if err != nil || ev.ExitCode != 0 || !ev.Truncated {
		t.Fatalf("%+v %v", ev, err)
	}
	if len(ev.Output) > 140 || !strings.HasPrefix(ev.Output, "línea-0") || !strings.HasSuffix(strings.TrimSpace(ev.Output), "línea-19999") {
		t.Fatalf("debe conservar principio y final acotados: %q", ev.Output)
	}
	ev, _ = ShellRunner{MaxOutput: 100}.Run(context.Background(), "echo corto")
	if ev.Truncated || strings.TrimSpace(ev.Output) != "corto" {
		t.Fatalf("salida corta intacta: %+v", ev)
	}
}
