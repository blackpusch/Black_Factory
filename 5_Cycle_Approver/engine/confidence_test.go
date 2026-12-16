package approver

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	reviewers "blackfactory/reviewers"
)

// Un P1 con confianza baja pasa a nota; si otro revisor lo da por probable,
// o no declara confianza, bloquea; un P0 bloquea siempre.
func TestDecideConfidenceGate(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name    string
		reports map[string]string
		verdict string
	}{
		{"P1 con confianza 5", map[string]string{"quality": "- [P1|5] src/a.go:1 — falla — entrada vacía"}, VerdictApprove},
		{"P1 con confianza 7", map[string]string{"quality": "- [P1|7] src/a.go:1 — falla — entrada vacía"}, VerdictRework},
		{"P1 sin confianza", map[string]string{"quality": "- [P1] src/a.go:1 — falla — entrada vacía"}, VerdictRework},
		{"P0 con confianza 3", map[string]string{"quality": "- [P0|3] src/a.go:1 — fuga — clave en claro"}, VerdictRework},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			task, _, vault := fixture(t, map[string]string{"src/a.go": "package a\n"})
			reverify(t, task)
			pk, err := reviewers.Packet(task, vault, now)
			if err != nil {
				t.Fatal(err)
			}
			for _, role := range pk.Required {
				content, ok := c.reports[role]
				if !ok {
					content = "[✅ LGTM]"
				}
				p := filepath.Join(t.TempDir(), role+".md")
				os.WriteFile(p, []byte(content), 0o644)
				if _, err := reviewers.Submit(task, pk.ID, role, p, now); err != nil {
					t.Fatal(err)
				}
			}
			d, err := Decide(task, 0, now)
			if err != nil || d.Verdict != c.verdict {
				t.Fatalf("%+v %v", d, err)
			}
			if c.verdict == VerdictApprove && (len(d.Notes) != 1 || !strings.Contains(d.Notes[0].Summary, "[confianza-5]")) {
				t.Fatalf("debe quedar como nota marcada: %+v", d.Notes)
			}
			if _, err := Verify(task); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// Entre varios revisores vale la confianza más alta; uno que no la declara
// cuenta como plena.
func TestConsolidateConfidence(t *testing.T) {
	t.Parallel()
	f := func(c int) reviewers.Finding {
		return reviewers.Finding{Severity: "P1", File: "a.go", Line: 1, Summary: "x", Scenario: "y", Confidence: c}
	}
	for _, c := range []struct {
		confs []int
		want  int
	}{{[]int{4, 9}, 9}, {[]int{9, 4}, 9}, {[]int{4, 0}, 0}, {[]int{0, 4}, 0}, {[]int{5}, 5}} {
		var reps []reviewers.Report
		for i, cf := range c.confs {
			reps = append(reps, reviewers.Report{Reviewer: []string{"quality", "security"}[i], Findings: []reviewers.Finding{f(cf)}})
		}
		b, _ := Consolidate(reps)
		if len(b) != 1 || b[0].Confidence != c.want {
			t.Fatalf("%v: %+v", c.confs, b)
		}
	}
}
