package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"blackfactory/brain"
)

func TestMCP_StdioLifecycleAndAutorGate(t *testing.T) {
	vaultDir := filepath.Join(t.TempDir(), "vault")
	schemasDir := filepath.Join("..", "..", "..", "schemas")

	if code, out, errOut := runCLI(t, "init-vault", "--vault", vaultDir, "--schemas", schemasDir); code != 0 {
		t.Fatalf("init-vault fallo (%d): %s %s", code, out, errOut)
	}
	if code, out, errOut := runCLI(t, "index", "--vault", vaultDir, "--json"); code != 0 {
		t.Fatalf("index fallo (%d): %s %s", code, out, errOut)
	}

	// Configurar clave pública Ed25519 del [AUTOR] para verificar brain_apply gobernado.
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	autorDir := filepath.Join(vaultDir, ".autor")
	if err := os.MkdirAll(autorDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(autorDir, "autor.pub"), []byte(base64.StdEncoding.EncodeToString(pub)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	privPath := filepath.Join(t.TempDir(), "autor.key")
	if err := os.WriteFile(privPath, []byte(hex.EncodeToString(priv.Seed())+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Preparar propuesta gobernada sobre constitution.md para probar bloqueo sin firma y éxito con firma Ed25519.
	govProp, err := brain.ProposeUpdate(vaultDir, brain.ProposeRequest{
		TargetPath: "constitution.md",
		Title:      "Constitucion MCP",
		Project:    "black-factory",
		Content:    "# Constitucion MCP\n\nClausula firmada via Ed25519.\n\nVer [AGENTS.md](AGENTS.md).\n",
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1) Sesión JSON-RPC por líneas: initialize -> notification -> tools/list -> propose -> apply normal -> query -> context -> verify -> apply gobernado sin firma (bloqueado).
	requests := []string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"brain_propose","arguments":{"target_path":"wiki/mcp_guia.md","title":"Guia MCP","project":"demo","covers_paths":["pkg/mcp/"],"content":"# Guia MCP\n\nTransporte stdio determinista.\n"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"brain_verify","arguments":{}}}`,
		fmt.Sprintf(`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"brain_apply","arguments":{"proposal_path":%q,"approve_autor":true}}}`, govProp.ProposalPath),
	}

	var out, errOut bytes.Buffer
	code := runWithInput([]string{"mcp", "--vault", vaultDir}, strings.NewReader(strings.Join(requests, "\n")+"\n"), &out, &errOut, LocalService{})
	if code != 0 {
		t.Fatalf("brain mcp fallo (%d): %s", code, errOut.String())
	}

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	// 6 mensajes enviados, pero notifications/initialized no emite respuesta -> 5 respuestas.
	if len(lines) != 5 {
		t.Fatalf("esperaba 5 respuestas JSON-RPC, obtuvo %d:\n%s", len(lines), out.String())
	}

	// Respuesta 1: initialize
	if !strings.Contains(lines[0], `"protocolVersion":"2025-03-26"`) || !strings.Contains(lines[0], `"blackfactory-brain"`) {
		t.Fatalf("initialize inesperado: %s", lines[0])
	}
	// Respuesta 2: tools/list incluye las 5 herramientas.
	for _, toolName := range []string{"brain_query", "brain_context", "brain_verify", "brain_propose", "brain_apply"} {
		if !strings.Contains(lines[1], toolName) {
			t.Fatalf("tools/list no contiene %s: %s", toolName, lines[1])
		}
	}
	// Respuesta 3: brain_propose creó propuesta en _proposals/ sin mutar wiki/mcp_guia.md.
	var resp3 struct {
		Result mcpCallToolResult `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[2]), &resp3); err != nil || resp3.Result.IsError || len(resp3.Result.Content) == 0 {
		t.Fatalf("brain_propose fallo: err=%v line=%s", err, lines[2])
	}
	var wikiProp brain.ProposeResult
	if err := json.Unmarshal([]byte(resp3.Result.Content[0].Text), &wikiProp); err != nil {
		t.Fatalf("json ProposeResult: %v", err)
	}
	if _, err := os.Stat(filepath.Join(vaultDir, "wiki", "mcp_guia.md")); !os.IsNotExist(err) {
		t.Fatal("brain_propose no debia mutar wiki/mcp_guia.md antes de brain_apply")
	}

	// Respuesta 5: brain_apply sobre constitution.md DEBE bloquearse aunque el cliente envíe "approve_autor":true!
	var resp5 struct {
		Result mcpCallToolResult `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[4]), &resp5); err != nil || !resp5.Result.IsError || !strings.Contains(resp5.Result.Content[0].Text, "Ed25519") {
		t.Fatalf("brain_apply sobre constitution.md sin firma Ed25519 debia fallar: %s", lines[4])
	}

	// 2) Segunda sesión usando framing Content-Length: aplica wikiProp, firma govProp con Ed25519, la aplica y consulta FTS5 + Context.
	sig, err := brain.SignProposal(vaultDir, govProp.ProposalPath, privPath, nil)
	if err != nil {
		t.Fatalf("SignProposal: %v", err)
	}

	framedMsgs := []string{
		fmt.Sprintf(`{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"brain_apply","arguments":{"proposal_path":%q}}}`, wikiProp.ProposalPath),
		fmt.Sprintf(`{"jsonrpc":"2.0","id":11,"method":"tools/call","params":{"name":"brain_apply","arguments":{"proposal_path":%q,"autor_sig":%q}}}`, govProp.ProposalPath, sig),
		`{"jsonrpc":"2.0","id":12,"method":"tools/call","params":{"name":"brain_query","arguments":{"query":"transporte stdio","project":"demo"}}}`,
		`{"jsonrpc":"2.0","id":13,"method":"tools/call","params":{"name":"brain_context","arguments":{"project":"demo","files":["pkg/mcp/server.go"]}}}`,
	}
	var framedIn bytes.Buffer
	for _, m := range framedMsgs {
		fmt.Fprintf(&framedIn, "Content-Length: %d\r\n\r\n%s", len(m), m)
	}

	out.Reset()
	errOut.Reset()
	if code := runWithInput([]string{"mcp", "--vault", vaultDir}, &framedIn, &out, &errOut, LocalService{}); code != 0 {
		t.Fatalf("brain mcp Content-Length fallo (%d): %s", code, errOut.String())
	}
	rawFramedOut := out.String()
	if !strings.HasPrefix(rawFramedOut, "Content-Length: ") {
		t.Fatalf("esperaba respuesta con Content-Length:\n%s", rawFramedOut)
	}
	if !strings.Contains(rawFramedOut, "wiki-mcp-guia") || !strings.Contains(rawFramedOut, "brain-constitution") {
		t.Fatalf("brain_query/brain_context no devolvieron documentos esperados:\n%s", rawFramedOut)
	}
	constBytes, err := os.ReadFile(filepath.Join(vaultDir, "constitution.md"))
	if err != nil || !strings.Contains(string(constBytes), "Clausula firmada via Ed25519") {
		t.Fatalf("constitution.md debio actualizarse tras brain_apply con firma Ed25519 valida")
	}
}
