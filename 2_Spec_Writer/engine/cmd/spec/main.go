// Comando spec: CLI del equipo 2_Spec_Writer de Black Factory.
//
//	spec new     <WorkItem.md> --vault V [--project P] [--author A] [--branch B] [--json]
//	spec gate    <doc.md> [--content-only] [--json]
//	spec approve <spec.md> --by "<persona>"      (solo en terminal interactiva)
//
// Códigos de salida: 0 ok, 1 error o gate fallido, 2 uso incorrecto.
package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	specwriter "blackfactory/specwriter"
)

const (
	exitOK    = 0
	exitError = 1
	exitUsage = 2
)

// env agrupa lo que depende del entorno, para poder probar la CLI.
type env struct {
	in     io.Reader
	out    io.Writer
	errOut io.Writer
	now    func() time.Time
	isTTY  bool
	git    func(args ...string) string
}

func main() {
	info, _ := os.Stdin.Stat()
	e := env{
		in: os.Stdin, out: os.Stdout, errOut: os.Stderr, now: time.Now,
		isTTY: info != nil && info.Mode()&os.ModeCharDevice != 0,
		git: func(args ...string) string {
			out, err := exec.Command("git", args...).Output()
			if err != nil {
				return ""
			}
			return strings.TrimSpace(string(out))
		},
	}
	os.Exit(run(os.Args[1:], e))
}

func run(args []string, e env) int {
	if len(args) == 0 {
		usage(e.errOut)
		return exitUsage
	}
	switch args[0] {
	case "new":
		return cmdNew(args[1:], e)
	case "gate":
		return cmdGate(args[1:], e)
	case "approve":
		return cmdApprove(args[1:], e)
	case "promote":
		return cmdPromote(args[1:], e)
	case "-h", "--help", "help":
		usage(e.out)
		return exitOK
	}
	fmt.Fprintf(e.errOut, "subcomando desconocido: %s\n", args[0])
	usage(e.errOut)
	return exitUsage
}

func usage(w io.Writer) {
	fmt.Fprint(w, `Uso: spec <subcomando> [banderas]

Subcomandos:
  new      Genera el documento FTD o la spec ASDD de un WorkItem triado en la bóveda de 0_Brain
  gate     Comprueba un documento (secciones, evidencia, 4 respuestas, decisiones, aprobación, G4)
  approve  Registra la aprobación humana de una spec ASDD (solo en terminal interactiva)
  promote  Promueve un FTD en curso a spec ASDD (mismo WorkItem; conserva el trabajo hecho)

Códigos de salida: 0 ok, 1 error o gate fallido, 2 uso incorrecto.
`)
}

func splitArgs(args []string, valued map[string]bool) (flags, pos []string) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if strings.HasPrefix(a, "-") {
			flags = append(flags, a)
			if valued[strings.TrimLeft(a, "-")] && !strings.Contains(a, "=") && i+1 < len(args) {
				i++
				flags = append(flags, args[i])
			}
			continue
		}
		pos = append(pos, a)
	}
	return flags, pos
}

func writeJSON(w io.Writer, v any) {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

func cmdNew(args []string, e env) int {
	flags, pos := splitArgs(args, map[string]bool{"vault": true, "project": true, "author": true, "branch": true})
	fs := flag.NewFlagSet("new", flag.ContinueOnError)
	fs.SetOutput(e.errOut)
	vault := fs.String("vault", "", "bóveda de 0_Brain")
	project := fs.String("project", "black-factory", "proyecto (carpeta projects/<proyecto>/ de la bóveda)")
	author := fs.String("author", "", "autor (por defecto git config user.name)")
	branch := fs.String("branch", "", "rama del trabajo (por defecto la rama git actual)")
	asJSON := fs.Bool("json", false, "salida JSON")
	if err := fs.Parse(flags); err != nil || len(pos) != 1 || *vault == "" {
		fmt.Fprintln(e.errOut, "uso: spec new <WorkItem.md> --vault V [--project P] [--author A] [--branch B] [--json]")
		return exitUsage
	}
	if *author == "" {
		*author = e.git("config", "user.name")
	}
	if *branch == "" {
		*branch = e.git("branch", "--show-current")
	}
	path, err := specwriter.New(specwriter.NewOptions{
		WorkItemPath: pos[0], Vault: *vault, Project: *project, Author: *author, Branch: *branch, Now: e.now(),
	})
	if err != nil {
		fmt.Fprintln(e.errOut, "error:", err)
		return exitError
	}
	if *asJSON {
		writeJSON(e.out, map[string]string{"path": path})
	} else {
		fmt.Fprintln(e.out, path)
	}
	return exitOK
}

func cmdGate(args []string, e env) int {
	flags, pos := splitArgs(args, nil)
	fs := flag.NewFlagSet("gate", flag.ContinueOnError)
	fs.SetOutput(e.errOut)
	contentOnly := fs.Bool("content-only", false, "spec: comprobar solo el contenido (lista para aprobar)")
	asJSON := fs.Bool("json", false, "salida JSON")
	if err := fs.Parse(flags); err != nil || len(pos) != 1 {
		fmt.Fprintln(e.errOut, "uso: spec gate <doc.md> [--content-only] [--json]")
		return exitUsage
	}
	r, err := specwriter.Gate(pos[0], *contentOnly)
	if err != nil {
		fmt.Fprintln(e.errOut, "error:", err)
		return exitError
	}
	if *asJSON {
		writeJSON(e.out, r)
	} else if r.OK {
		fmt.Fprintf(e.out, "%s: gate OK (%s, %s)\n", r.Path, r.Type, r.Status)
	} else {
		fmt.Fprintf(e.out, "%s: gate FALLA (%d problema(s))\n", r.Path, len(r.Issues))
		for _, i := range r.Issues {
			fmt.Fprintf(e.out, "  - %s\n", i)
		}
	}
	if !r.OK {
		return exitError
	}
	return exitOK
}

var errNotHuman = errors.New("spec approve requiere una terminal interactiva: la aprobación la hace una persona, nunca un agente")

func cmdApprove(args []string, e env) int {
	flags, pos := splitArgs(args, map[string]bool{"by": true})
	fs := flag.NewFlagSet("approve", flag.ContinueOnError)
	fs.SetOutput(e.errOut)
	by := fs.String("by", "", "persona que aprueba")
	if err := fs.Parse(flags); err != nil || len(pos) != 1 || strings.TrimSpace(*by) == "" {
		fmt.Fprintln(e.errOut, "uso: spec approve <spec.md> --by \"<persona>\"")
		return exitUsage
	}
	if !e.isTTY {
		fmt.Fprintln(e.errOut, "error:", errNotHuman)
		return exitError
	}
	r, err := specwriter.Gate(pos[0], true)
	if err != nil {
		fmt.Fprintln(e.errOut, "error:", err)
		return exitError
	}
	if !r.OK {
		fmt.Fprintf(e.errOut, "error: la spec no supera el gate de contenido (%d problema(s)); revisa con spec gate --content-only\n", len(r.Issues))
		return exitError
	}
	fmt.Fprintf(e.out, "Vas a aprobar %s como %q.\nEscribe «aprobar» para confirmar: ", pos[0], *by)
	line, _ := bufio.NewReader(e.in).ReadString('\n')
	if strings.TrimSpace(line) != "aprobar" {
		fmt.Fprintln(e.errOut, "cancelado: no se escribió «aprobar»")
		return exitError
	}
	if err := specwriter.Approve(pos[0], *by, e.now()); err != nil {
		fmt.Fprintln(e.errOut, "error:", err)
		return exitError
	}
	fmt.Fprintf(e.out, "%s: aprobada por %s\n", pos[0], *by)
	return exitOK
}

func cmdPromote(args []string, e env) int {
	flags, pos := splitArgs(args, map[string]bool{"workitem": true, "decision": true, "contradicts": true})
	fs := flag.NewFlagSet("promote", flag.ContinueOnError)
	fs.SetOutput(e.errOut)
	wi := fs.String("workitem", "", "WorkItem del FTD")
	decision := fs.String("decision", "", "«<decisión> — condiciona: <qué depende de ella>»")
	contradicts := fs.String("contradicts", "", "decisión previa que el cambio contradice")
	if err := fs.Parse(flags); err != nil || len(pos) != 1 || *wi == "" || *decision == "" || *contradicts == "" {
		fmt.Fprintln(e.errOut, `uso: spec promote <ftd.md> --workitem <WI.md> --decision "<decisión> — condiciona: <qué depende>" --contradicts "<decisión previa>"`)
		return exitUsage
	}
	res, err := specwriter.Promote(specwriter.PromoteOptions{FTDPath: pos[0], WorkItemPath: *wi, Decision: *decision, Contradicts: *contradicts, Now: e.now()})
	if err != nil {
		fmt.Fprintln(e.errOut, "error:", err)
		return exitError
	}
	fmt.Fprintf(e.out, "Spec: %s\nFTD promovido: %s (%d tarea(s) hechas conservadas", res.Spec, res.FTD, res.DoneTasks)
	if res.PriorBranch != "" {
		fmt.Fprintf(e.out, "; rama %s", res.PriorBranch)
	}
	fmt.Fprintln(e.out, ")\nSiguiente: completa la spec, resuelve la decisión con el autor y aprueba con spec approve; después build plan y build task --from <rama>.")
	return exitOK
}
