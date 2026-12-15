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

func TestPacketBCSXGuardEffectiveBase(t *testing.T) {
	t.Parallel()
	const path = "BCSX/reglas.json"
	const base = `{"version":1,"reglas":[{"id":"BCSX-R01","nombre":"Original","enunciado":"Revisar rutas.",
		"origen":"AM7","archivos":["src/base.go","src/comun.go"],"pruebas":["TestPacketBCSXGuardEffectiveBase"]}]}`
	const effective = `{"version":1,"reglas":[{"id":"BCSX-R02","nombre":"Nueva","enunciado":"Revisar rutas.",
		"origen":"AM7","archivos":["src/nueva.go","src/comun.go"],"pruebas":["TestPacketBCSXGuardEffectiveBase"]}]}`

	for _, tc := range []struct {
		name, base, effBase string
		wantErr             bool
	}{
		{"unión de reglas", base, effective, false},
		{"base inválida", "{", effective, true},
		{"base efectiva inválida", base, "{", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			task, wt := fixtureWithBase(t, map[string]string{path: tc.base}, map[string]string{
				"src/base.go": "package src\n", "src/comun.go": "package src\n", "src/nueva.go": "package src\n",
			})
			man, err := readManifest(task)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(man.Repo, path), []byte(tc.effBase), 0o644); err != nil {
				t.Fatal(err)
			}
			target := advanceTargetAndMerge(t, task, wt)
			p, err := Packet(task, emptyVault(t), now)
			if tc.wantErr {
				if err == nil || !strings.Contains(err.Error(), path) {
					t.Fatalf("se esperaba un error de %s, recibido: %v", path, err)
				}
				if _, err := os.Stat(filepath.Join(task, "review", "packet.json")); !os.IsNotExist(err) {
					t.Fatalf("no debe publicarse un paquete con registro inválido: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if p.EffectiveBase != target {
				t.Fatalf("base efectiva %q, esperada %q", p.EffectiveBase, target)
			}
			if want := []string{"src/base.go", "src/comun.go", "src/nueva.go"}; !slices.Equal(p.BCSXGuard, want) {
				t.Fatalf("guardia BCSX: %q, esperada %q", p.BCSXGuard, want)
			}
		})
	}
}
