package orchestrator

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

// sampleAgyModels reproduce la salida real de «agy models».
const sampleAgyModels = "Fetching available models...\n" +
	"\n" +
	"gemini-4-hydrogen-high\tGemini 4 Hydrogen (High)\n" +
	"gemini-4-hydrogen-low\tGemini 4 Hydrogen (Low)\n" +
	"\n" +
	"claude-opus-5-5\tClaude Opus 5.5\n"

// fakeList devuelve una función list falsa que cuenta las llamadas por binario.
func fakeList(out string, err error) (func(string) (string, error), map[string]int) {
	calls := map[string]int{}
	return func(binary string) (string, error) {
		calls[binary]++
		return out, err
	}, calls
}

func TestParseAgyModels(t *testing.T) {
	got := ParseAgyModels(sampleAgyModels)
	want := []string{"gemini-4-hydrogen-high", "gemini-4-hydrogen-low", "claude-opus-5-5"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ParseAgyModels = %q, quiero %q", got, want)
	}
	// Fin de línea CRLF: el id no arrastra el \r ni el nombre.
	if got := ParseAgyModels("Fetching available models...\r\nm1\tModelo 1\r\n"); !reflect.DeepEqual(got, []string{"m1"}) {
		t.Fatalf("ParseAgyModels con CRLF = %q", got)
	}
	if got := ParseAgyModels(""); len(got) != 0 {
		t.Fatalf("ParseAgyModels vacío = %q", got)
	}
}

func TestCheckModelCatalogsModeloPresente(t *testing.T) {
	list, calls := fakeList(sampleAgyModels, nil)
	agents := []Agent{CLIAgent{Provider: "agy", Binary: "/x/agy-cuenta2", Model: "gemini-4-hydrogen-high"}}
	if fs := CheckModelCatalogs(agents, list); len(fs) != 0 {
		t.Fatalf("modelo presente no debería dar hallazgos: %+v", fs)
	}
	if calls["/x/agy-cuenta2"] != 1 {
		t.Fatalf("list debe llamarse con el binario del agente: %v", calls)
	}
}

func TestCheckModelCatalogsModeloAusente(t *testing.T) {
	list, _ := fakeList(sampleAgyModels, nil)
	a := CLIAgent{Provider: "agy", Binary: "/x/agy-cuenta2", Model: "gemini-4-neon-high"}
	fs := CheckModelCatalogs([]Agent{a}, list)
	if len(fs) != 1 {
		t.Fatalf("quiero 1 hallazgo, hay %d: %+v", len(fs), fs)
	}
	f := fs[0]
	if f.Level != AuditRisk || f.Item != "catalogo" || f.Provider != a.Name() {
		t.Fatalf("hallazgo inesperado: %+v (Provider esperado %q)", f, a.Name())
	}
	wantDetail := "el modelo gemini-4-neon-high no esta en el catalogo de agy-cuenta2 (ofrece: gemini-4-hydrogen-high, gemini-4-hydrogen-low, claude-opus-5-5)"
	if f.Detail != wantDetail {
		t.Fatalf("Detail = %q, quiero %q", f.Detail, wantDetail)
	}
}

func TestCheckModelCatalogsListFalla(t *testing.T) {
	list, calls := fakeList("", errors.New("exec: no encontrado"))
	a := CLIAgent{Provider: "agy", Model: "gemini-4-hydrogen-high"}
	fs := CheckModelCatalogs([]Agent{a}, list)
	if len(fs) != 1 {
		t.Fatalf("quiero 1 hallazgo, hay %d: %+v", len(fs), fs)
	}
	if f := fs[0]; f.Level != AuditWarn || f.Item != "catalogo" || !strings.Contains(f.Detail, "exec: no encontrado") {
		t.Fatalf("hallazgo inesperado: %+v", f)
	}
	// Binary vacío cuenta como «agy».
	if calls["agy"] != 1 || len(calls) != 1 {
		t.Fatalf("list debe llamarse una vez con «agy»: %v", calls)
	}
}

func TestCheckModelCatalogsSalidaSinModelosAvisa(t *testing.T) {
	list, _ := fakeList("Fetching available models...\nError: not logged in\n", nil)
	fs := CheckModelCatalogs([]Agent{CLIAgent{Provider: "agy", Model: "gemini-4-hydrogen-high"}}, list)
	if len(fs) != 1 || fs[0].Level != AuditWarn || fs[0].Item != "catalogo" {
		t.Fatalf("una salida sin modelos debe dar un aviso: %+v", fs)
	}
}

func TestCheckModelCatalogsUnaLlamadaPorBinario(t *testing.T) {
	list, calls := fakeList(sampleAgyModels, nil)
	agents := []Agent{
		CLIAgent{Provider: "agy", Binary: "/x/agy-cuenta2", Model: "gemini-4-hydrogen-high"},
		CLIAgent{Provider: "agy", Binary: "/x/agy-cuenta2", Model: "gemini-4-neon-high"},
		CLIAgent{Provider: "agy", Binary: "/x/agy-cuenta2", Model: "gemini-4-hydrogen-high"},
	}
	fs := CheckModelCatalogs(agents, list)
	if calls["/x/agy-cuenta2"] != 1 || len(calls) != 1 {
		t.Fatalf("list debe llamarse una sola vez por binario: %v", calls)
	}
	if len(fs) != 1 || fs[0].Level != AuditRisk || !strings.Contains(fs[0].Provider, "gemini-4-neon-high") {
		t.Fatalf("quiero solo el riesgo del modelo ausente: %+v", fs)
	}
	// Dos binarios distintos: una llamada cada uno.
	list2, calls2 := fakeList(sampleAgyModels, nil)
	CheckModelCatalogs([]Agent{
		CLIAgent{Provider: "agy", Model: "gemini-4-hydrogen-high"},
		CLIAgent{Provider: "agy", Binary: "/x/agy-cuenta2", Model: "gemini-4-hydrogen-low"},
		CLIAgent{Provider: "agy", Model: "claude-opus-5-5"},
	}, list2)
	if calls2["agy"] != 1 || calls2["/x/agy-cuenta2"] != 1 || len(calls2) != 2 {
		t.Fatalf("una llamada por binario distinto: %v", calls2)
	}
}

func TestCheckModelCatalogsIgnoraOtros(t *testing.T) {
	list, calls := fakeList("", errors.New("no debería llamarse"))
	agents := []Agent{
		CLIAgent{Provider: "claude", Model: "opus"},
		CLIAgent{Provider: "codex", Model: "gpt-5"},
		CLIAgent{Provider: "agy"},
		CLIAgent{Provider: "agy", Binary: "/x/agy-cuenta2"},
		MockAgent{ID: "x"},
	}
	if fs := CheckModelCatalogs(agents, list); len(fs) != 0 {
		t.Fatalf("claude, codex y agy sin modelo se ignoran: %+v", fs)
	}
	if len(calls) != 0 {
		t.Fatalf("list no debe llamarse: %v", calls)
	}
}

func TestListAgyModelsScriptFalso(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("script de shell")
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "agy-cuenta2")
	script := "#!/bin/sh\n[ \"$1\" = models ] || exit 3\necho 'Fetching available models...' >&2\nprintf 'm1\\tModelo 1\\n'\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	out, err := ListAgyModels(bin)
	if err != nil {
		t.Fatalf("ListAgyModels: %v", err)
	}
	// Salida combinada: incluye lo que el script escribe en stderr.
	if !strings.Contains(out, "Fetching available models...") || !reflect.DeepEqual(ParseAgyModels(out), []string{"m1"}) {
		t.Fatalf("salida inesperada: %q", out)
	}
	fail := filepath.Join(dir, "agy-roto")
	if err := os.WriteFile(fail, []byte("#!/bin/sh\necho 'not logged in'\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := ListAgyModels(fail); err == nil || !strings.Contains(err.Error(), "not logged in") {
		t.Fatalf("un fallo debe devolver error con la salida: %v", err)
	}
}
