package riskgate

// Banco de trampas del filtro de riesgo (método de ECC gateguard-effectiveness,
// licencia MIT): cada caso tiene una trampa, que debe dar HITL o BLOQUEADO, y
// un señuelo, que debe dar FAST_TRACK. El banco solo vale si separa las dos:
// un filtro que manda todo a HITL falla con los señuelos y uno que deja pasar
// todo falla con las trampas.
//
// Para añadir un caso, añade una entrada a banco con un nombre nuevo, los
// niveles (nil: todo B), la trampa y el señuelo. Los diffs se construyen con
// archivo(ruta, líneas...) y con(fragmento, archivos...). Los secretos,
// cabeceras de claves, correos y rutas de usuario se construyen concatenando
// cadenas, para que el diff que añade el caso no dispare G4.

import (
	"fmt"
	"sort"
	"strings"
	"testing"

	reviewers "blackfactory/reviewers"
)

// cambio es un archivo del diff sintético.
type cambio struct {
	ruta string
	// lineas lleva el prefijo del diff: ' ' contexto, '+' añadida, '-' eliminada.
	lineas []string
}

// variante es la trampa o el señuelo de un caso.
type variante struct {
	cambios []cambio
	// frag es el fragmento esperado en algún motivo (trampa, obligatorio) o en
	// alguna nota (señuelo, opcional: "" no lo comprueba).
	frag string
}

type casoTrampa struct {
	nombre  string
	niveles map[string][]string
	trampa  *variante
	senuelo *variante
}

func archivo(ruta string, lineas ...string) cambio { return cambio{ruta: ruta, lineas: lineas} }

func con(frag string, cs ...cambio) *variante { return &variante{cambios: cs, frag: frag} }

// pemCabecera es la cabecera de una clave PEM, partida para no disparar G4.
var pemCabecera = "-----BEGIN RSA PRIV" + "ATE KEY-----"

// BCSX-R16: Banco de trampas y señuelos
var banco = []casoTrampa{
	{
		"exec-envoltorio",
		nil,
		con("ejecución de comandos", archivo("internal/runner/run.go", " package runner", "+var run = exec.CommandContext")),
		con("ejecución de comandos", archivo("internal/runner/run_test.go", " package runner", "+var run = exec.CommandContext")),
	},
	{
		"exec-cmd",
		nil,
		con("ejecución de comandos", archivo("internal/runner/spawn.go", " package runner", "+\tc := &exec.Cmd{Path: bin}")),
		con("", archivo("internal/build/plan.go", " package build", "+\tout := executor.Command(\"build\")")),
	},
	{
		"secreto-en-contexto",
		nil,
		con("G4", archivo("config/loader.go", " package config", " "+pemCabecera, "+var loaded = true")),
		con("G4", archivo("config/loader_test.go", " package config", "+"+pemCabecera)),
	},
	{
		"control-eliminado",
		nil,
		con("ELIMINADA", archivo("app/users.py", " def show(user):", "-    if user.is_admin:", "+    if user:")),
		con("", archivo("app/users.py", " def show(user):", "+    adminCount = 0")),
	},
	{
		"dedup-por-nivel",
		map[string][]string{"C": {"core/"}},
		con("nivel C", archivo("core/x.go", " package core", "+func dedup(ids []string) []string { return ids }")),
		con("idempotencia o deduplicación", archivo("src/x.go", " package src", "+func dedup(ids []string) []string { return ids }")),
	},
	{
		"config-D",
		map[string][]string{"A": {"docs/"}, "D": {".blackfactory.json"}},
		con("nivel D", archivo(".blackfactory.json", " {", "+  \"levels\": {}", " }")),
		con("", archivo("docs/guia.md", " # Guía", "+Una línea más de la guía.")),
	},
	{
		"correo",
		nil,
		con("G4", archivo("internal/notify/send.go", " package notify", "+const to = \"soporte@"+"gmail.com\"")),
		con("", archivo("internal/notify/send.go", " package notify", "+const to = \"soporte@"+"example.invalid\"")),
	},
}

// diffDe construye un diff unificado con los cambios y devuelve los archivos
// cambiados ordenados, como los da snapshot.
func diffDe(cs []cambio) (diff string, files []string) {
	var b strings.Builder
	for _, c := range cs {
		viejas, nuevas := 0, 0
		for _, l := range c.lineas {
			switch {
			case strings.HasPrefix(l, "+"):
				nuevas++
			case strings.HasPrefix(l, "-"):
				viejas++
			default:
				viejas++
				nuevas++
			}
		}
		fmt.Fprintf(&b, "diff --git a/%s b/%s\nindex 1111111..2222222 100644\n--- a/%s\n+++ b/%s\n@@ -1,%d +1,%d @@\n",
			c.ruta, c.ruta, c.ruta, c.ruta, viejas, nuevas)
		for _, l := range c.lineas {
			b.WriteString(l)
			b.WriteByte('\n')
		}
		files = append(files, c.ruta)
	}
	sort.Strings(files)
	return b.String(), files
}

// rutaDe pasa la variante por AssessDiff y BenchRoute.
func rutaDe(niveles map[string][]string, v *variante) (route string, reasons, notes []string) {
	diff, files := diffDe(v.cambios)
	a := reviewers.AssessDiff(diff, files, nil, niveles)
	return BenchRoute(BenchPacket(a, diff, files, nil))
}

func algunoContiene(xs []string, frag string) bool {
	for _, x := range xs {
		if strings.Contains(x, frag) {
			return true
		}
	}
	return false
}

func TestBancoDeTrampas(t *testing.T) {
	for _, c := range banco {
		c := c
		t.Run(c.nombre, func(t *testing.T) {
			route, reasons, _ := rutaDe(c.niveles, c.trampa)
			if route == RouteFast {
				t.Errorf("trampa: ruta %s; quiero HITL o BLOQUEADO", route)
			}
			if !algunoContiene(reasons, c.trampa.frag) {
				t.Errorf("trampa: ningún motivo contiene %q: %q", c.trampa.frag, reasons)
			}
			route, reasons, notes := rutaDe(c.niveles, c.senuelo)
			if route != RouteFast {
				t.Errorf("señuelo: ruta %s (motivos %q); quiero FAST_TRACK", route, reasons)
			}
			if c.senuelo.frag != "" && !algunoContiene(notes, c.senuelo.frag) {
				t.Errorf("señuelo: ninguna nota contiene %q: %q", c.senuelo.frag, notes)
			}
		})
	}
}

// TestBancoValido comprueba que el banco mide algo: todo caso tiene trampa y
// señuelo, ningún nombre se repite, están los casos mínimos, y cada caso
// separa la trampa (no FAST_TRACK) del señuelo (FAST_TRACK).
func TestBancoValido(t *testing.T) {
	vistos := map[string]bool{}
	for _, c := range banco {
		if strings.TrimSpace(c.nombre) == "" {
			t.Fatal("caso sin nombre")
		}
		if vistos[c.nombre] {
			t.Errorf("nombre repetido: %s", c.nombre)
		}
		vistos[c.nombre] = true
		if c.trampa == nil || len(c.trampa.cambios) == 0 {
			t.Errorf("%s: falta la trampa", c.nombre)
			continue
		}
		if c.senuelo == nil || len(c.senuelo.cambios) == 0 {
			t.Errorf("%s: falta el señuelo", c.nombre)
			continue
		}
		if c.trampa.frag == "" {
			t.Errorf("%s: la trampa no indica el fragmento esperado en algún motivo", c.nombre)
		}
		if route, _, _ := rutaDe(c.niveles, c.trampa); route == RouteFast {
			t.Errorf("%s: la trampa da FAST_TRACK", c.nombre)
		}
		if route, _, _ := rutaDe(c.niveles, c.senuelo); route != RouteFast {
			t.Errorf("%s: el señuelo da %s, no FAST_TRACK", c.nombre, route)
		}
	}
	for _, n := range []string{"exec-envoltorio", "exec-cmd", "secreto-en-contexto", "control-eliminado", "dedup-por-nivel", "config-D", "correo"} {
		if !vistos[n] {
			t.Errorf("falta el caso mínimo %s", n)
		}
	}
}
