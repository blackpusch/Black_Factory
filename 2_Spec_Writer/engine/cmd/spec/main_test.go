package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	intake "blackfactory/intake"
	bfcore "blackfactory/pkg/bfcore"
)

var fixed = time.Date(2026, 11, 26, 16, 0, 0, 0, time.UTC)

func testEnv(stdin string, tty bool) (env, *bytes.Buffer, *bytes.Buffer) {
	var out, errOut bytes.Buffer
	return env{
		in: strings.NewReader(stdin), out: &out, errOut: &errOut,
		now: func() time.Time { return fixed }, isTTY: tty,
		git: func(args ...string) string {
			if args[0] == "config" {
				return "Ana"
			}
			return "feat/x"
		},
	}, &out, &errOut
}

// asddSpecReady crea bóveda + WorkItem ASDD triado + spec con contenido completo.
func asddSpecReady(t *testing.T) string {
	t.Helper()
	vault := filepath.Join(t.TempDir(), "vault")
	if err := bfcore.InitVault(vault, filepath.Join("..", "..", "..", "..", "0_Brain", "schemas")); err != nil {
		t.Fatal(err)
	}
	wi, _ := intake.New(intake.NewOptions{Dir: t.TempDir(), Title: "Export por organización", Request: "Permite exportar pedidos por organización", Source: "cli", Now: fixed})
	raw, _ := os.ReadFile(wi)
	s, _ := intake.SetFrontmatter(string(raw), []string{"authorizes_change", "scope_size", "decisions_interdependent", "status", "lane", "lane_reason", "triaged_at"},
		map[string]string{"authorizes_change": "yes", "scope_size": "large", "decisions_interdependent": "false",
			"status": "triaged", "lane": "ASDD", "lane_reason": `"decisión abierta"`, "triaged_at": `"t"`})
	s = strings.Replace(s, intake.SectionDecision+"\n", intake.SectionDecision+"\n- Qué pedidos ve cada rol — condiciona: la consulta del export\n", 1)
	os.WriteFile(wi, []byte(s), 0o644)

	e, out, errOut := testEnv("", false)
	if code := run([]string{"new", wi, "--vault", vault, "--project", "pedidos"}, e); code != exitOK {
		t.Fatalf("spec new: code=%d err=%s", code, errOut)
	}
	p := strings.TrimSpace(out.String())
	doc, _ := os.ReadFile(p)
	body := string(doc)
	fill := map[string]string{
		"## What the user can do\n": "Un gestor descarga los pedidos de su organización.\n",
		"## Expected result\n":      "CSV con id y total.\nReference: ejemplo aprobado en la reunión del 2026-11-20.\n",
		"## What it must respect\n": "Permisos por rol.\n",
		"## How it proves it\n":     "Tests de aceptación.\n",
		"## Out of scope\n":         "Excel.\n",
	}
	for h, c := range fill {
		body = strings.Replace(body, h, h+"\n"+c, 1)
	}
	body = strings.Replace(body, "- [ ] Qué pedidos ve cada rol (condiciona: la consulta del export)", "- [x] Qué pedidos ve cada rol (condiciona: la consulta del export) — solo los de su organización", 1)
	if !strings.Contains(body, `author: "Ana"`) || !strings.Contains(body, `branch: "feat/x"`) {
		t.Fatalf("author/branch por defecto de git no aplicados:\n%s", body)
	}
	os.WriteFile(p, []byte(body), 0o644)
	return p
}

func TestCLI_ApproveRequiresHumanTTY(t *testing.T) {
	p := asddSpecReady(t)

	e, _, _ := testEnv("", false)
	if code := run([]string{"gate", p, "--content-only"}, e); code != exitOK {
		t.Fatal("la spec de prueba debía pasar el gate de contenido")
	}
	if code := run([]string{"gate", p}, e); code != exitError {
		t.Fatal("sin aprobar, el gate completo debe fallar")
	}

	e, _, errOut := testEnv("aprobar\n", false)
	if code := run([]string{"approve", p, "--by", "Ana"}, e); code != exitError || !strings.Contains(errOut.String(), "terminal interactiva") {
		t.Fatalf("sin TTY (agente) no debe poder aprobar: code=%d err=%s", code, errOut)
	}
	e, _, errOut = testEnv("si\n", true)
	if code := run([]string{"approve", p, "--by", "Ana"}, e); code != exitError || !strings.Contains(errOut.String(), "cancelado") {
		t.Fatalf("sin escribir «aprobar» debe cancelar: code=%d err=%s", code, errOut)
	}
	e, out, errOut := testEnv("aprobar\n", true)
	if code := run([]string{"approve", p, "--by", "Ana"}, e); code != exitOK {
		t.Fatalf("aprobación humana: code=%d err=%s", code, errOut)
	}
	if !strings.Contains(out.String(), "aprobada por Ana") {
		t.Fatalf("salida: %s", out)
	}
	e, out, _ = testEnv("", false)
	if code := run([]string{"gate", p, "--json"}, e); code != exitOK || !strings.Contains(out.String(), `"status": "approved"`) {
		t.Fatalf("gate tras aprobar: code=%d out=%s", code, out)
	}
}

func TestCLI_Usage(t *testing.T) {
	e, _, _ := testEnv("", false)
	for _, args := range [][]string{{}, {"new", "x.md"}, {"gate"}, {"approve", "x.md"}, {"otro"}} {
		if code := run(args, e); code != exitUsage {
			t.Fatalf("%v debía ser uso incorrecto, code=%d", args, code)
		}
	}
}
