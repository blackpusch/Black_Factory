package orchestrator

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSweepAbandoned(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	tel := filepath.Join(dir, "telemetria", "events.jsonl")
	wd := filepath.Join(dir, "repo.blackfactory")
	runs := filepath.Join(wd, "runs")
	if err := os.MkdirAll(runs, 0o755); err != nil {
		t.Fatal(err)
	}
	now, _ := time.Parse(time.RFC3339, "2026-12-11T12:00:00-03:00")
	old := now.Add(-5 * 24 * time.Hour)
	write := func(name, body string, mtime time.Time) string {
		p := filepath.Join(runs, name)
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		os.Chtimes(p, mtime, mtime)
		return p
	}
	building := write("WI-1.json", `{"stage":"building","work_item":"WI-1.md","project":"p","cycles":1,"campo_futuro":"se conserva"}`, old)
	hitl := write("WI-2.json", `{"stage":"hitl","work_item":"WI-2.md","project":"p"}`, old)
	recent := write("WI-3.json", `{"stage":"intake","work_item":"WI-3.md","project":"p"}`, now.Add(-time.Hour))
	paused := write("WI-4.json", `{"stage":"paused-quota","resume_stage":"building","work_item":"WI-4.md","project":"p"}`, old)
	alive := write("WI-5.json", `{"stage":"building","work_item":"WI-5.md","project":"p"}`, old)
	integrated := write("WI-6.json", `{"stage":"integrated","work_item":"WI-6.md","project":"p"}`, old)
	// WI-5 tuvo actividad reciente en la telemetría aunque su record sea viejo.
	os.MkdirAll(filepath.Dir(tel), 0o755)
	os.WriteFile(tel, []byte(
		`{"ts":"`+old.Add(-time.Hour).Format(time.RFC3339)+`","project":"p","work_item":"WI-1.md","stage":"1_Intake"}`+"\n"+
			`{"ts":"`+now.Add(-2*time.Hour).Format(time.RFC3339)+`","project":"p","work_item":"WI-5.md","stage":"chef","model":"m","tokens_in":1}`+"\n"), 0o644)

	cfg := Config{StaleAfterDays: 3}
	marked, err := SweepAbandoned(tel, []string{wd}, cfg.StaleAfter(), now)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, a := range marked {
		got[a.WorkItem] = a.FromStage
	}
	if len(marked) != 2 || got["WI-1.md"] != StageBuilding || got["WI-4.md"] != StageBuilding {
		t.Fatalf("debía abandonar WI-1 (building) y WI-4 (pausada en building): %+v", marked)
	}
	read := func(p string) map[string]any {
		var m map[string]any
		raw, _ := os.ReadFile(p)
		json.Unmarshal(raw, &m)
		return m
	}
	if r4 := read(paused); r4["stage"] != StageAbandoned || r4["resume_stage"] != StageBuilding {
		t.Fatalf("pausada abandonada debe retomar en building: %v", r4)
	}
	r1 := read(building)
	if r1["stage"] != StageAbandoned || r1["resume_stage"] != StageBuilding || r1["campo_futuro"] != "se conserva" || r1["cycles"] != float64(1) {
		t.Fatalf("record abandonado incorrecto: %v", r1)
	}
	for _, p := range []string{hitl, recent, alive, integrated} {
		if st := read(p)["stage"]; st == StageAbandoned {
			t.Fatalf("%s no debía abandonarse", filepath.Base(p))
		}
	}
	ev, _ := os.ReadFile(tel)
	if n := strings.Count(string(ev), `"final_stage":"abandoned"`); n != 2 {
		t.Fatalf("esperaba 2 task_closed abandoned, hay %d:\n%s", n, ev)
	}
	// Idempotente: un segundo barrido no marca ni emite nada.
	if again, _ := SweepAbandoned(tel, []string{wd}, cfg.StaleAfter(), now); len(again) != 0 {
		t.Fatalf("segundo barrido: %+v", again)
	}
	// Desactivado con un valor negativo.
	if (Config{StaleAfterDays: -1}).StaleAfter() != 0 || (Config{}).StaleAfter() != DefaultStaleAfterDays*24*time.Hour {
		t.Fatal("StaleAfter: por defecto 3 días, negativo desactiva")
	}
}

func TestRegisterWorkdirIdempotent(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	tel := filepath.Join(dir, "telemetria", "events.jsonl")
	os.MkdirAll(filepath.Dir(tel), 0o755)
	a, b := filepath.Join(dir, "a"), filepath.Join(dir, "b")
	RegisterWorkdir(tel, a)
	RegisterWorkdir(tel, b)
	RegisterWorkdir(tel, a)
	if got := RegisteredWorkdirs(tel); len(got) != 2 || got[0] != a || got[1] != b {
		t.Fatalf("registro: %v", got)
	}
}
