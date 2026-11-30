package riskgate

import (
	"fmt"
	"os"

	builder "blackfactory/builder"
)

// Diagnósticos de una comprobación que falla sobre el resultado de la fusión.
const (
	DiagRegression  = "regresion"    // falla en una copia limpia del cambio y pasa en la base
	DiagPreexisting = "preexistente" // falla también en la base: no la introduce el cambio
	DiagFlaky       = "intermitente" // no se reproduce en una copia limpia del cambio
	DiagReproduced  = "reproducible" // comprobación de un chunk que falla también en limpio
)

var diagnosisLabel = map[string]string{
	DiagRegression:  "regresión: falla en una copia limpia del cambio y pasa en la base",
	DiagPreexisting: "preexistente: falla también en la base",
	DiagFlaky:       "intermitente o indeterminada: no se reproduce en una copia limpia del cambio",
	DiagReproduced:  "se reproduce en una copia limpia del cambio",
}

// failureAction explica qué hacer según el diagnóstico.
func failureAction(c builder.CheckResult, target string) string {
	base := fmt.Sprintf("la comprobación `%s` (%s) falla sobre el resultado de la fusión con %s", c.Command, c.Chunk, target)
	switch c.Diagnosis {
	case DiagRegression:
		return base + "; en una copia limpia del cambio vuelve a fallar y en " + target + " pasa: es una regresión del cambio"
	case DiagPreexisting:
		return base + "; también falla en " + target + " sin el cambio: no la introduce esta tarea (arréglala en " + target + " o justifícala)"
	case DiagFlaky:
		return base + "; en una copia limpia del cambio pasa: depende del estado o del entorno (intermitente o indeterminada); arregla la prueba, no el cambio"
	}
	return base
}

// runInCleanWorktree ejecuta las pruebas del proyecto (preparan el entorno, como
// npm ci) y después extra en un worktree nuevo de commit, y devuelve el código de
// salida de cada comprobación por clave chunk+comando.
func runInCleanWorktree(repo, commit string, project, extra []builder.CheckResult) (map[string]int, error) {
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
	out := map[string]int{}
	for _, r := range res {
		out[r.Chunk+"\x00"+r.Command] = r.ExitCode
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
	for _, c := range checks {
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
	var base map[string]int
	if failingProject {
		if base, err = runInCleanWorktree(repo, targetCommit, project, nil); err != nil {
			return err
		}
	}
	for i, c := range checks {
		if c.ExitCode == 0 {
			continue
		}
		k := c.Chunk + "\x00" + c.Command
		switch {
		case change[k] == 0:
			checks[i].Diagnosis = DiagFlaky
		case c.Chunk != "proyecto":
			checks[i].Diagnosis = DiagReproduced
		case base[k] != 0:
			checks[i].Diagnosis = DiagPreexisting
		default:
			checks[i].Diagnosis = DiagRegression
		}
	}
	return nil
}
