package riskgate

import (
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"

	builder "blackfactory/builder"
)

// Diagnósticos de una comprobación que falla sobre el resultado de la fusión.
const (
	DiagRegression   = "regresion"     // falla en una copia limpia del cambio y pasa en la base
	DiagPreexisting  = "preexistente"  // falla también en la base: no la introduce el cambio
	DiagFlaky        = "intermitente"  // no se reproduce en una copia limpia del cambio
	DiagReproduced   = "reproducible"  // comprobación de un chunk que falla también en limpio
	DiagUndetermined = "indeterminada" // falla en ambas versiones sin decir qué prueba: no se puede atribuir
)

var diagnosisLabel = map[string]string{
	DiagRegression:   "regresión: falla en una copia limpia del cambio y pasa en la base",
	DiagPreexisting:  "preexistente: falla también en la base",
	DiagFlaky:        "intermitente o indeterminada: no se reproduce en una copia limpia del cambio",
	DiagReproduced:   "se reproduce en una copia limpia del cambio",
	DiagUndetermined: "falla en ambas versiones sin indicar qué prueba: causa indeterminada",
}

// failureAction explica qué hacer según el diagnóstico.
func failureAction(c builder.CheckResult, target string) string {
	base := fmt.Sprintf("la comprobación `%s` (%s) falla sobre el resultado de la fusión con %s", c.Command, c.Chunk, target)
	switch c.Diagnosis {
	case DiagRegression:
		if c.DiagnosisNote != "" {
			return base + "; " + c.DiagnosisNote + ": es una regresión del cambio"
		}
		return base + "; en una copia limpia del cambio vuelve a fallar y en " + target + " pasa: es una regresión del cambio"
	case DiagPreexisting:
		return base + "; también falla en " + target + " sin el cambio: no la introduce esta tarea (arréglala en " + target + " o justifícala)"
	case DiagFlaky:
		return base + "; en una copia limpia del cambio pasa: depende del estado o del entorno (intermitente o indeterminada); arregla la prueba, no el cambio"
	case DiagUndetermined:
		if c.DiagnosisNote != "" {
			return base + "; falla también en " + target + ", pero " + c.DiagnosisNote + " (causa indeterminada)"
		}
		return base + "; falla también en " + target + ", pero el comando no indica qué prueba falla: no se puede saber si esta tarea añade fallos (causa indeterminada)"
	}
	return base
}

var reDuration = regexp.MustCompile(`\s*\(?\d+(\.\d+)?\s*(ms|s|m)\)?\s*$`)

// failureSet normaliza las líneas de fallo para compararlas entre ejecuciones
// (sin duraciones, que cambian de una a otra).
func failureSet(lines []string) map[string]bool {
	out := map[string]bool{}
	for _, l := range lines {
		l = strings.Join(strings.Fields(reDuration.ReplaceAllString(l, "")), " ")
		if l != "" {
			out[l] = true
		}
	}
	return out
}

// runInCleanWorktree ejecuta las pruebas del proyecto (preparan el entorno, como
// npm ci) y después extra en un worktree nuevo de commit, y devuelve el resultado
// (código de salida y líneas de fallo) de cada comprobación por clave chunk+comando.
func runInCleanWorktree(repo, commit string, project, extra []builder.CheckResult) (map[string]builder.CheckResult, error) {
	dir, err := os.MkdirTemp("", "bf-diagnose-")
	if err != nil {
		return nil, err
	}
	os.Remove(dir)
	if out, err := gitC(repo, "worktree", "add", "-q", "--detach", dir, commit); err != nil {
		return nil, fmt.Errorf("no se pudo crear el worktree de diagnóstico: %s", out)
	}
	defer func() {
		gitC(repo, "worktree", "remove", "--force", dir)
		os.RemoveAll(dir)
	}()
	res, _, err := builder.RunChecks(dir, append(append([]builder.CheckResult{}, project...), extra...))
	if err != nil {
		return nil, err
	}
	out := map[string]builder.CheckResult{}
	for _, r := range res {
		out[r.Chunk+"\x00"+r.Command] = r
	}
	return out, nil
}

// diagnoseFailures clasifica cada comprobación que falla repitiéndola en una
// copia limpia del cambio (mergeCommit) y, si es una prueba del proyecto, en una
// de la base (targetCommit). Las de los chunks no se comparan con la base: allí
// fallan por definición (comprueban lo que el cambio añade).
func diagnoseFailures(repo, mergeCommit, targetCommit string, checks []builder.CheckResult) error {
	var project, failedChunks []builder.CheckResult
	failing, failingProject := false, false
	// Integrate coloca primero las pruebas del proyecto. Si un chunk repite
	// una de ellas, comparte también la comparación con la base.
	first := make(map[string]int)
	for i, c := range checks {
		key := strings.TrimSpace(c.Command)
		if _, ok := first[key]; ok {
			continue
		}
		first[key] = i
		if c.Chunk == "proyecto" {
			project = append(project, builder.CheckResult{Chunk: c.Chunk, Command: c.Command})
		}
		if c.ExitCode != 0 {
			failing = true
			if c.Chunk == "proyecto" {
				failingProject = true
			} else {
				failedChunks = append(failedChunks, builder.CheckResult{Chunk: c.Chunk, Command: c.Command})
			}
		}
	}
	if !failing {
		return nil
	}
	change, err := runInCleanWorktree(repo, mergeCommit, project, failedChunks)
	if err != nil {
		return err
	}
	var base map[string]builder.CheckResult
	if failingProject {
		if base, err = runInCleanWorktree(repo, targetCommit, project, nil); err != nil {
			return err
		}
	}
	for i, c := range checks {
		if c.ExitCode == 0 {
			continue
		}
		if j := first[strings.TrimSpace(c.Command)]; j != i {
			checks[i].Diagnosis = checks[j].Diagnosis
			checks[i].DiagnosisNote = checks[j].DiagnosisNote
			continue
		}
		k := c.Chunk + "\x00" + c.Command
		ch, bs := change[k], base[k]
		switch {
		case ch.ExitCode == 0:
			checks[i].Diagnosis = DiagFlaky
		case c.Chunk != "proyecto":
			checks[i].Diagnosis = DiagReproduced
		case bs.ExitCode == 0:
			checks[i].Diagnosis = DiagRegression
		default:
			// Falla en ambas: se compara por prueba, no por código de salida. El
			// mismo comando puede fallar por TestA en la base y por TestB con el cambio.
			checks[i].Diagnosis, checks[i].DiagnosisNote = compareFailures(ch, bs)
		}
	}
	return nil
}

// compareFailures clasifica un comando que falla en el cambio y en la base según
// qué pruebas fallan en cada uno. Si las líneas de fallo están truncadas y esa
// pérdida impide decidir, la causa es indeterminada: con el cambio truncado
// puede haber fallos nuevos sin capturar; con la base truncada, un fallo
// «nuevo» del cambio puede estar entre los no capturados de la base.
func compareFailures(change, base builder.CheckResult) (diagnosis, note string) {
	cs, bs := failureSet(change.Failures), failureSet(base.Failures)
	if len(cs) == 0 || len(bs) == 0 {
		return DiagUndetermined, ""
	}
	var only []string
	for f := range cs {
		if !bs[f] {
			only = append(only, f)
		}
	}
	if len(only) == 0 && change.FailuresTruncated {
		return DiagUndetermined, "las líneas de fallo del cambio están truncadas: no se pueden descartar fallos adicionales"
	}
	if len(only) > 0 && base.FailuresTruncated {
		return DiagUndetermined, "las líneas de fallo de la base están truncadas: no se puede asegurar que los fallos del cambio sean nuevos"
	}
	if len(only) == 0 {
		return DiagPreexisting, ""
	}
	sort.Strings(only)
	return DiagRegression, "falla también en la base, pero con el cambio fallan además: " + strings.Join(only, " | ")
}
