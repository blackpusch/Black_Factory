package reviewers

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestPacketBCSXGuard(t *testing.T) {
	t.Parallel()
	const path = "BCSX/reglas.json"
	const registry = `{"version":1,"reglas":[{"id":"BCSX-R01","nombre":"Rutas","enunciado":"Revisar rutas.",
		"origen":"AM7","archivos":["src/z.go","src/a.go"],"pruebas":["TestPacketBCSXGuard"]}]}`

	task, _ := fixtureWithBase(t, map[string]string{path: registry}, map[string]string{
		"src/z.go": "package src\n", "src/a.go": "package src\n", "src/otro.go": "package src\n",
	})
	p, err := Packet(task, emptyVault(t), now)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(p.BCSXGuard, []string{"src/a.go", "src/z.go"}) {
		t.Fatalf("archivos de regla en el paquete: %q", p.BCSXGuard)
	}

	// Reparar el registro en el HEAD de la tarea no subsana una base inválida.
	task, _ = fixtureWithBase(t, map[string]string{path: "{"}, map[string]string{
		path: registry, "src/a.go": "package src\n",
	})
	if _, err := Packet(task, emptyVault(t), now); err == nil || !strings.Contains(err.Error(), path) {
		t.Fatalf("se esperaba un error de %s en la base, recibido: %v", path, err)
	}
	if _, err := os.Stat(filepath.Join(task, "review", "packet.json")); !os.IsNotExist(err) {
		t.Fatalf("no debe publicarse un paquete con registro inválido: %v", err)
	}
}
