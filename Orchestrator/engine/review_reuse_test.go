package orchestrator

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
)

// Un review submit agotado deja la corrida reanudable y lo dice; al reanudar,
// los revisores con un informe vigente (mismo paquete, worktree sin cambios)
// no se vuelven a lanzar. Caso real: E6 de the-game, donde resume repitió el
// revisor de seguridad, que ya había entregado un informe válido.
func TestResumeReusesCurrentReviewerReports(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("comandos POSIX")
	}
	repo, vault, work := setup(t)
	// Nivel C: el panel exige security además de quality, así que hay un
	// informe vigente que reutilizar.
	os.WriteFile(filepath.Join(repo, ".blackfactory.json"), []byte(`{"levels":{"C":["src/"]}}`+"\n"), 0o644)
	git(t, repo, "add", "-A")
	git(t, repo, "commit", "-qm", "nivel C")
	agents, _ := mockFactory(t, "FTD", false)
	calls := map[string]*atomic.Int32{}
	for role, a := range agents {
		if !strings.HasPrefix(role, "reviewer:") {
			continue
		}
		n := &atomic.Int32{}
		calls[role] = n
		inner := a.(MockAgent)
		fn := inner.Fn
		inner.Fn = func(req AgentRequest) (string, error) { n.Add(1); return fn(req) }
		agents[role] = inner
	}
	good := agents["reviewer:quality"]
	bad := good.(MockAgent)
	bad.Fn = func(AgentRequest) (string, error) { calls["reviewer:quality"].Add(1); return "todo bien", nil }
	agents["reviewer:quality"] = bad
	var log bytes.Buffer
	o := opts(repo, vault, work, agents, &log)
	res, err := Run(context.Background(), o)
	if err == nil || !strings.Contains(err.Error(), "review submit (quality)") || !strings.Contains(err.Error(), "bf resume ") {
		t.Fatalf("review submit agotado debe decir cómo reanudar: %+v %v", res, err)
	}
	before := map[string]int32{}
	for role, n := range calls {
		before[role] = n.Load()
	}
	if before["reviewer:quality"] != int32(o.MaxRetries)+1 && before["reviewer:quality"] != 3 {
		t.Fatalf("intentos de quality: %d", before["reviewer:quality"])
	}
	o.Agents["reviewer:quality"] = good
	rec := filepath.Join(work, "runs", strings.TrimSuffix(filepath.Base(res.WorkItem), ".md")+".json")
	res2, err := Resume(context.Background(), o, rec)
	if err != nil || (res2.Stage != StageIntegrated && res2.Stage != StageHITL) {
		t.Fatalf("debía terminar: %+v %v\n%s", res2, err, log.String())
	}
	if before["reviewer:security"] == 0 {
		t.Fatal("el panel debía incluir security")
	}
	for role, n := range calls {
		if role == "reviewer:quality" || before[role] == 0 {
			continue
		}
		if n.Load() != before[role] {
			t.Fatalf("%s ya había entregado un informe vigente y se relanzó (%d → %d)", role, before[role], n.Load())
		}
	}
	if !strings.Contains(log.String(), "se reutilizan los informes vigentes") {
		t.Fatalf("debe registrar la reutilización:\n%s", log.String())
	}
}
