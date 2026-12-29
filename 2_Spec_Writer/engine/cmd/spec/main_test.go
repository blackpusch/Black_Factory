package main

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	intake "blackfactory/intake"
	bfcore "blackfactory/pkg/bfcore"
	specwriter "blackfactory/specwriter"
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

func TestCLI_DecideThenApprove(t *testing.T) {
	p := asddSpecReady(t)
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	const decision = "Qué pedidos ve cada rol (condiciona: la consulta del export)"
	const recommendation = "\n  - Recomendación: los de su organización\n  - Motivo: es lo que ya muestra la pantalla"
	before := strings.Replace(string(raw), "- [x] "+decision+" — solo los de su organización", "- [ ] "+decision+recommendation, 1)
	if before == string(raw) {
		t.Fatalf("la spec de prueba no tiene la decisión:\n%s", raw)
	}
	if err := os.WriteFile(p, []byte(before), 0o644); err != nil {
		t.Fatal(err)
	}

	e, _, errOut := testEnv("sí\n", false)
	if code := run([]string{"decide", p}, e); code != exitError || !strings.Contains(errOut.String(), "spec decide requiere una terminal interactiva") {
		t.Fatalf("sin TTY (agente) no debe poder decidir: code=%d err=%s", code, errOut)
	}
	if after, err := os.ReadFile(p); err != nil || string(after) != before {
		t.Fatalf("sin TTY el archivo debe quedar idéntico: %v\n%s", err, after)
	}

	e, _, errOut = testEnv("aprobar\n", true)
	if code := run([]string{"approve", p, "--by", "Ana"}, e); code != exitError {
		t.Fatalf("con la decisión pendiente no se aprueba: code=%d err=%s", code, errOut)
	}
	e, out, errOut := testEnv("sí\n", true)
	if code := run([]string{"decide", p}, e); code != exitOK || !strings.Contains(out.String(), "quedan 0 decisión(es) pendientes") {
		t.Fatalf("decide: code=%d out=%s err=%s", code, out, errOut)
	}
	want := strings.Replace(before, "- [ ] "+decision, "- [x] "+decision+" — los de su organización (recomendada)", 1)
	if after, err := os.ReadFile(p); err != nil || string(after) != want {
		t.Fatalf("solo debe cambiar la línea de la decisión: %v\n%s", err, after)
	}
	e, _, errOut = testEnv("aprobar\n", true)
	if code := run([]string{"approve", p, "--by", "Ana"}, e); code != exitOK {
		t.Fatalf("approve tras decidir: code=%d err=%s", code, errOut)
	}
	e, _, _ = testEnv("sí\n", true)
	if code := run([]string{"decide", p}, e); code != exitError {
		t.Fatalf("una spec aprobada no se decide: code=%d", code)
	}
}

// El propio binario de pruebas simula bf-llave sin necesitar Touch ID ni un shell.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "firmar" {
		msg, err := io.ReadAll(os.Stdin)
		if err != nil || len(os.Args) != 3 ||
			os.Args[2] != os.Getenv("SPEC_TEST_KEY_PATH") || string(msg) != os.Getenv("SPEC_TEST_MESSAGE") {
			fmt.Fprintln(os.Stderr, "argumentos o mensaje de bf-llave incorrectos")
			os.Exit(1)
		}
		sig := os.Getenv("SPEC_TEST_SIGNATURE")
		if sig == "" {
			fmt.Fprintln(os.Stderr, "firma cancelada")
			os.Exit(1)
		}
		fmt.Println(sig)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func cliRepo(t *testing.T, config string) string {
	t.Helper()
	repo := t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, ".blackfactory.json"), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"init", "-q"}, {"add", ".blackfactory.json"},
		{"-c", "user.name=Test", "-c", "user.email=test@example.org", "commit", "--no-gpg-sign", "-qm", "base"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	return repo
}

func TestCLI_SignedApproval(t *testing.T) {
	p := asddSpecReady(t)
	if err := specwriter.Approve(p, "Ana", fixed); err != nil {
		t.Fatal(err)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	pub := base64.StdEncoding.EncodeToString(der)
	repo := cliRepo(t, fmt.Sprintf(`{"approver_keys":[%q]}`, pub))
	e, out, errOut := testEnv("", false)
	if code := run([]string{"gate", "--repo", repo, p}, e); code != 1 || !strings.Contains(out.String(), "approval_sig") {
		t.Fatalf("gate sin firma: code=%d out=%s err=%s", code, out, errOut)
	}
	doc, err := bfcore.ParseFile(filepath.Dir(p), p)
	if err != nil {
		t.Fatal(err)
	}
	msg := fmt.Sprintf(`{"formato":"bf-spec-approval-v1","id":%q,"approval_hash":%q}`, doc.Meta.ID, specwriter.BodyHash(doc.Body))
	hash := sha256.Sum256([]byte(msg))
	sig, err := ecdsa.SignASN1(rand.Reader, key, hash[:])
	if err != nil {
		t.Fatal(err)
	}
	helper, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("SPEC_TEST_KEY_PATH", filepath.Join(home, ".blackfactory", "llave", "aprobador.llave"))
	t.Setenv("SPEC_TEST_MESSAGE", msg)
	args := []string{"approve", p, "--by", "Ana", "--repo", repo, "--llave", helper}
	t.Setenv("SPEC_TEST_SIGNATURE", "")
	e, out, errOut = testEnv("aprobar\n", true)
	if code := run(args, e); code != exitError || !strings.Contains(errOut.String(), "firma cancelada") {
		t.Fatalf("cancelación de Touch ID: code=%d out=%s err=%s", code, out, errOut)
	}
	if after, err := os.ReadFile(p); err != nil || string(after) != doc.Raw {
		t.Fatalf("se alteró la spec tras cancelar: %v", err)
	}
	t.Setenv("SPEC_TEST_SIGNATURE", base64.StdEncoding.EncodeToString(sig))
	e, out, errOut = testEnv("", true)
	if code := run(args, e); code != exitOK || strings.Contains(out.String(), "«aprobar»") {
		t.Fatalf("firma sin confirmación escrita: code=%d out=%s err=%s", code, out, errOut)
	}
	e, out, errOut = testEnv("", false)
	if code := run([]string{"gate", p, "--repo", repo, "--llave", "no-ejecutar"}, e); code != exitOK {
		t.Fatalf("gate tras firmar: code=%d out=%s err=%s", code, out, errOut)
	}
}

func TestCLI_RepoWithoutKeysRequiresConfirmation(t *testing.T) {
	p := asddSpecReady(t)
	args := []string{"approve", p, "--by", "Ana", "--repo", cliRepo(t, "{}"), "--llave", "no-ejecutar"}
	e, _, errOut := testEnv("", true)
	if code := run(args, e); code != exitError || !strings.Contains(errOut.String(), "cancelado") {
		t.Fatalf("sin confirmación: code=%d err=%s", code, errOut)
	}
	e, _, errOut = testEnv("aprobar\n", true)
	if code := run(args, e); code != exitOK {
		t.Fatalf("aprobación clásica: code=%d err=%s", code, errOut)
	}
}

func TestCLI_Usage(t *testing.T) {
	e, _, _ := testEnv("", false)
	for _, args := range [][]string{{}, {"new", "x.md"}, {"gate"}, {"approve", "x.md"}, {"decide"}, {"decide", "x.md", "y.md"}, {"otro"}} {
		if code := run(args, e); code != exitUsage {
			t.Fatalf("%v debía ser uso incorrecto, code=%d", args, code)
		}
	}
}
