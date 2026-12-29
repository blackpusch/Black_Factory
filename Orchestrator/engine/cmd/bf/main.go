// Comando bf: orquestador de Black Factory.
//
//	bf run    --request "…" --repo R --vault V [--project P] [--workdir D] [--config models.json]
//	          [--target main --test "cmd"]... [--maturity beta|prod] [--format ".go:gofmt -w"]...
//	          [--sidecar ".uid"]... [--ignore-generated ".godot/**"]... [--auto-decide] [--author A] [--title T]
//	bf run    --request-file pedido.txt …   (el texto de la petición desde un archivo)
//	bf resume <runs/WI-….json>   (reutiliza repo, bóveda, config, --target, --test,
//	          --auto-decide y --max-cycles de la corrida; una bandera dada los sustituye)
//	bf check  [--config models.json]   (comprueba CLIs y familias de modelos)
//	bf check  --request-file pedido.txt [--repo <repo>] [--project <p>] [--vault <v>] [--json]
//	          (comprueba el pedido sin agentes: G4, rutas del triaje, zonas de riesgo)
//	bf stats  <workdir>                 (consumo por proveedor y rol)
//	bf stats  --times [--project P] [--json] [--also events.jsonl]...
//	          (minutos de agentes, comprobaciones y esperas; --also vale también sin --times)
//	bf retro  <workdir> [--pin|--discard|--activate L-NNN]  (lecciones aprendidas)
//	bf pendientes [--vault V] [--import <dir-tarea> --project P | --close P-NNN --by A --evidence E]
//	bf banco  --role security|quality [--candidate N] [--case <nombre>] [--repeat 1-5]
//	          [--out <carpeta> | --workdir D] [--config models.json]   (mide a un revisor con casos conocidos)
//	bf banco  --list [--role R]  ·  bf banco --continue <carpeta>
//
// Códigos de salida: 0 integrada o lista, 3 detenida para una persona (spec,
// HITL, escalada, aclarar), 4 consulta, 1 error, 2 uso incorrecto.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"time"

	orchestrator "blackfactory/orchestrator"
	bfcore "blackfactory/pkg/bfcore"
)

const (
	exitOK       = 0
	exitError    = 1
	exitUsage    = 2
	exitHuman    = 3
	exitConsulta = 4
)

type multi []string

func (m *multi) String() string     { return strings.Join(*m, "; ") }
func (m *multi) Set(v string) error { *m = append(*m, v); return nil }

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	os.Exit(run(ctx, os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

// checkAgents reúne, en orden estable, los agentes que bf check revisa contra
// el catálogo de su cuenta: los primarios (en el orden de RequiredRoles), todas
// las cadenas de respaldo (por rol, en orden alfabético) y la retro (si la hay),
// sin repetir agentes con el mismo Name().
func checkAgents(agents map[string]orchestrator.Agent, chains map[string][]orchestrator.Agent, retroChain []orchestrator.Agent) []orchestrator.Agent {
	var list []orchestrator.Agent
	seen := map[string]bool{}
	add := func(a orchestrator.Agent) {
		if a == nil || seen[a.Name()] {
			return
		}
		seen[a.Name()] = true
		list = append(list, a)
	}
	for _, r := range orchestrator.RequiredRoles {
		add(agents[r])
	}
	roles := make([]string, 0, len(chains))
	for r := range chains {
		roles = append(roles, r)
	}
	sort.Strings(roles)
	for _, r := range roles {
		for _, fb := range chains[r] {
			add(fb)
		}
	}
	for _, a := range retroChain {
		add(a)
	}
	return list
}

// retroAgentFor arma el agente de la retro: su cadena (principal y respaldos
// de "retro", o de "intake" si no se declara), sin proveedores gratuitos salvo
// que el .blackfactory.json de repo los permita (fallo cerrado: sin repo, no).
func retroAgentFor(cfg orchestrator.Config, repo string, log io.Writer) (orchestrator.Agent, error) {
	chain, err := orchestrator.BuildRoleChain(cfg, "retro", "intake")
	if err != nil {
		return nil, err
	}
	if !orchestrator.FreeProvidersAllowed(repo, "HEAD") {
		chain = orchestrator.WithoutFreeAgents(chain)
	}
	switch len(chain) {
	case 0:
		return nil, fmt.Errorf("la retro no tiene agente: su cadena solo tiene proveedores gratuitos y el repositorio no los permite (\"free_providers\" en .blackfactory.json)")
	case 1:
		return chain[0], nil
	}
	return orchestrator.ChainAgent{Agents: chain, Log: log}, nil
}

func usage(w io.Writer) {
	fmt.Fprint(w, `Uso: bf <subcomando> [banderas]

Subcomandos:
  run     Ejecuta la tubería 1_Intake → 6_Filtro_de_Riesgo para una petición
  resume  Continúa una ejecución detenida (runs/<WI>.json)
  check   Comprueba las CLI de agentes y que los revisores no sean de la familia del constructor
          Con --request-file comprueba solo el pedido, sin agentes (G4, rutas del triaje, zonas de riesgo)
  stats   Consumo por proveedor y por rol (tokens, coste, duración) de la telemetría de la factoría [--project p]
          Con --times, minutos de agentes, comprobaciones y esperas [--json]; --also <archivo> suma otro events.jsonl (repetible)
  retro   Destila lecciones de las tareas terminadas (--pin/--discard/--activate L-NNN para decidir sobre una)
  pendientes  Lista las notas P2/P3 abiertas, importa una tarea o cierra una nota con evidencia
              [--vault V] [--import <dir-tarea> --project P | --close P-NNN --by A --evidence E]
  banco   Mide a un revisor (security o quality) con trampas y señuelos conocidos; solo informa
          --role R [--candidate N] [--case C] [--repeat 1-5] [--out D | --workdir W] · --list · --continue D

Códigos de salida: 0 integrada o lista, 3 detenida para una persona, 4 consulta, 1 error, 2 uso incorrecto.
`)
}

func factoryRoot() string {
	if exe, err := os.Executable(); err == nil {
		// Orchestrator/bf → raíz de Black Factory
		if root := filepath.Dir(filepath.Dir(exe)); fileExists(filepath.Join(root, "1_Intake")) {
			return root
		}
	}
	wd, _ := os.Getwd()
	for d := wd; ; d = filepath.Dir(d) {
		if fileExists(filepath.Join(d, "1_Intake")) && fileExists(filepath.Join(d, "0_Brain")) {
			return d
		}
		if filepath.Dir(d) == d {
			return wd
		}
	}
}

func absPath(p string) string {
	if abs, err := filepath.Abs(p); err == nil {
		return abs
	}
	return p
}

func fileExists(p string) bool { _, err := os.Stat(p); return err == nil }

type pipeline struct {
	start  func(context.Context, orchestrator.Options) (orchestrator.Result, error)
	resume func(context.Context, orchestrator.Options, string) (orchestrator.Result, error)
	// bancoChain arma la cadena del rol revisor para bf banco (nil = la de
	// models.json); las pruebas la sustituyen por agentes simulados.
	bancoChain func(cfg orchestrator.Config, role string) ([]orchestrator.Agent, error)
}

func run(ctx context.Context, args []string, in io.Reader, out, errOut io.Writer) int {
	return pipeline{start: orchestrator.Run, resume: orchestrator.Resume}.run(ctx, args, in, out, errOut)
}

func (p pipeline) run(ctx context.Context, args []string, in io.Reader, out, errOut io.Writer) int {
	if len(args) == 0 {
		usage(errOut)
		return exitUsage
	}
	sub, rest := args[0], args[1:]
	if sub == "-h" || sub == "--help" || sub == "help" {
		usage(out)
		return exitOK
	}
	fs := flag.NewFlagSet(sub, flag.ContinueOnError)
	fs.SetOutput(errOut)
	root := factoryRoot()
	defaultVault := filepath.Join(root, "0_Brain", "vault")
	if sub == "pendientes" {
		return pendientes(fs, rest, defaultVault, out, errOut)
	}
	if sub == "banco" {
		return p.banco(ctx, fs, rest, root, out, errOut)
	}
	cfgPath := fs.String("config", filepath.Join(root, "Orchestrator", "workflows", "models.json"), "proveedor por rol")
	request := fs.String("request", "", "petición")
	requestFile := fs.String("request-file", "", "run/check: archivo con el texto de la petición (en lugar de --request)")
	title := fs.String("title", "", "título del WorkItem")
	repo := fs.String("repo", "", "repositorio destino")
	vault := fs.String("vault", defaultVault, "bóveda de 0_Brain")
	project := fs.String("project", "", "proyecto en la bóveda")
	workdir := fs.String("workdir", "", "estado de bf (por defecto <repo>/../<repo>.blackfactory)")
	telemetry := fs.String("telemetry", orchestrator.DefaultTelemetry(root), "telemetría de la factoría (events.jsonl de todos los proyectos)")
	author := fs.String("author", "", "autor de los documentos")
	target := fs.String("target", "", "rama destino para integrar (vacío = no integrar)")
	autoDecide := fs.Bool("auto-decide", false, "el Autor de GengiSWAP decide por política (QA PASS → GO_NEXT; si no, reintento)")
	maxCycles := fs.Int("max-cycles", 0, "máximo de ciclos de revisión")
	pin := fs.String("pin", "", "retro: fija una lección (confianza máxima)")
	discard := fs.String("discard", "", "retro: descarta una lección (no se inyecta)")
	activate := fs.String("activate", "", "retro: reactiva una lección")
	strict := fs.Bool("strict", false, "check: falla si la configuración de usuario tiene avisos o riesgos")
	allowUserConfig := fs.Bool("allow-user-config", false, "run/resume: continúa aunque la configuración de usuario tenga riesgos")
	tasksFlag := fs.Bool("tasks", false, "stats: resumen por tarea de los eventos task_closed (retrabajo, etapa final, coste)")
	postIntegrate := fs.Bool("post-integrate", false, "stats: defectos post-integración (fix:/hotfix:/revert: sobre archivos de tareas integradas)")
	windowDays := fs.Int("window-days", orchestrator.DefaultDefectWindowDays, "stats --post-integrate: ventana en días tras integrar")
	timesFlag := fs.Bool("times", false, "stats: minutos de agentes, de comprobaciones por fase y de espera por motivo, comandos más lentos y repetidos")
	var also multi
	fs.Var(&also, "also", "stats [--times]: suma otro events.jsonl sin contar dos veces las líneas idénticas; solo lo lee (repetible)")
	jsonOut := fs.Bool("json", false, "stats --tasks / --post-integrate / --times, check --request-file: salida JSON")
	byFile := fs.Bool("by-file", false, "stats --post-integrate: muestra también la atribución por archivo (apoyo)")
	var extraRepos multi
	fs.Var(&extraRepos, "target-repo", "stats --post-integrate: repositorio destino adicional (repetible)")
	noRetro := fs.Bool("no-retro", false, "run/resume: no destila lecciones al terminar la tarea")
	maturity := fs.String("maturity", "", "run: perfil de madurez (beta | prod; por defecto .blackfactory.json o prod)")
	var tests, formats, sidecars, ignoreGen multi
	fs.Var(&tests, "test", "prueba del proyecto para gate integrate (repetible)")
	fs.Var(&formats, "format", "regla de auto-formateo '.ext1,.ext2:bin args' sin shell (repetible)")
	fs.Var(&sidecars, "sidecar", "sufijo o patrón sidecar permitido junto a CanModify (repetible)")
	fs.Var(&ignoreGen, "ignore-generated", "patrón de archivo efímero generado a ignorar (repetible)")
	var pos []string
	for len(rest) > 0 {
		if err := fs.Parse(rest); err != nil {
			return exitUsage
		}
		rest = fs.Args()
		if len(rest) > 0 {
			pos = append(pos, rest[0])
			rest = rest[1:]
		}
	}
	explicit := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { explicit[f.Name] = true })
	if *requestFile != "" {
		if explicit["request"] {
			fmt.Fprintln(errOut, "usa --request o --request-file, no ambos")
			return exitUsage
		}
		raw, err := os.ReadFile(*requestFile)
		if err != nil {
			fmt.Fprintln(errOut, "error en --request-file:", err)
			return exitUsage
		}
		*request = string(raw)
	}
	var rec *orchestrator.Record
	if sub == "resume" && len(pos) == 1 {
		r, err := orchestrator.ReadRecord(pos[0])
		if err != nil {
			fmt.Fprintln(errOut, "error:", err)
			return exitError
		}
		rec = &r
		if !explicit["config"] && r.Config != "" {
			*cfgPath = r.Config
			fmt.Fprintln(errOut, "[bf] config de la corrida:", r.Config)
		}
		if !explicit["repo"] && r.Repo != "" {
			*repo = r.Repo
		}
	}
	// BCSX-R26: Comprobación del pedido antes de bf run
	if sub == "check" && (explicit["request"] || explicit["request-file"]) {
		name := *requestFile
		if name == "" {
			name = "--request"
		}
		c := orchestrator.CheckRequest(*request, *repo, *vault, *project)
		if *jsonOut {
			js, _ := json.MarshalIndent(c, "", "  ")
			fmt.Fprintln(out, string(js))
		} else {
			orchestrator.PrintRequestCheck(out, name, c)
		}
		if c.Errors() > 0 {
			return exitError
		}
		return exitOK
	}
	if sub == "retro" && *pin+*discard+*activate != "" {
		return lessonStatus(*vault, *pin, *discard, *activate, out, errOut)
	}
	if sub == "stats" && (*timesFlag || len(also) > 0) && (*tasksFlag || *postIntegrate) {
		fmt.Fprintln(errOut, "--times y --also no se combinan con --tasks ni --post-integrate")
		return exitUsage
	}
	cfg, err := orchestrator.LoadConfig(*cfgPath)
	if err != nil {
		fmt.Fprintln(errOut, "error:", err)
		return exitError
	}
	// --times y --also solo leen: el barrido escribiría en la telemetría.
	if (sub == "stats" && !*timesFlag && len(also) == 0) || sub == "check" {
		sweepAbandoned(cfg, *telemetry, *workdir, errOut)
	}
	if sub == "stats" && *tasksFlag {
		rep, err := orchestrator.TaskStats(*telemetry, *project)
		if err != nil {
			fmt.Fprintln(errOut, "error:", err)
			return exitError
		}
		if *jsonOut {
			js, _ := json.MarshalIndent(rep, "", "  ")
			fmt.Fprintln(out, string(js))
		} else {
			orchestrator.PrintTasksReport(out, rep)
		}
		return exitOK
	}
	if sub == "stats" && *postIntegrate {
		dirs := orchestrator.RegisteredWorkdirs(*telemetry)
		if *workdir != "" {
			dirs = append(dirs, *workdir)
		}
		// Un --target-repo (o --repo) que ya sale del registro, aunque con otra
		// forma de la ruta, no se analiza dos veces.
		repos := append(orchestrator.ReposFromWorkdirs(dirs), extraRepos...)
		if *repo != "" {
			repos = append(repos, *repo)
		}
		repos = orchestrator.DedupRepos(repos)
		rep := orchestrator.PostIntegrationDefects(repos, *windowDays, time.Now())
		if *jsonOut {
			js, _ := json.MarshalIndent(rep, "", "  ")
			fmt.Fprintln(out, string(js))
		} else {
			orchestrator.PrintDefectReport(out, rep, *byFile)
		}
		return exitOK
	}
	if sub == "stats" {
		// Por defecto, la telemetría de la factoría; un workdir antiguo con su
		// propio events.jsonl también se puede leer.
		path := *telemetry
		dir := *workdir
		if dir == "" && len(pos) == 1 {
			dir = pos[0]
		}
		if dir != "" {
			if legacy := filepath.Join(dir, "events.jsonl"); fileExists(legacy) {
				path = legacy
			}
		}
		if *timesFlag {
			rep, err := orchestrator.TimeStats(path, *project, also...)
			if err != nil {
				fmt.Fprintln(errOut, "error:", err)
				return exitError
			}
			if *jsonOut {
				js, _ := json.MarshalIndent(rep, "", "  ")
				fmt.Fprintln(out, string(js))
			} else {
				orchestrator.PrintTimesReport(out, rep, *project != "")
			}
			return exitOK
		}
		if err := orchestrator.Stats(path, *project, out, also...); err != nil {
			fmt.Fprintln(errOut, "error:", err)
			return exitError
		}
		return exitOK
	}
	if sub == "retro" {
		return retro(ctx, cfg, *vault, *telemetry, *workdir, *repo, pos, *allowUserConfig, out, errOut)
	}
	agents, err := orchestrator.BuildAgents(cfg)
	if err != nil {
		fmt.Fprintln(errOut, "error:", err)
		return exitError
	}
	fallbackChains, err := orchestrator.BuildFallbackChains(cfg)
	if err != nil {
		fmt.Fprintln(errOut, "error:", err)
		return exitError
	}
	fallbacks, err := orchestrator.BuildFallbacks(cfg)
	if err != nil {
		fmt.Fprintln(errOut, "error:", err)
		return exitError
	}
	if cfg.EnforceDistinctReviewerFamily {
		if err := orchestrator.CheckFallbackViability(agents, fallbackChains); err != nil {
			fmt.Fprintln(errOut, "error:", err)
			return exitError
		}
	}
	if sub == "check" {
		for _, r := range orchestrator.RequiredRoles {
			line := fmt.Sprintf("%-18s %s (%s)", r, agents[r].Name(), agents[r].Family())
			if chain := fallbackChains[r]; len(chain) > 0 {
				var parts []string
				for _, fb := range chain {
					parts = append(parts, fmt.Sprintf("%s (%s)", fb.Name(), fb.Family()))
				}
				line += "  · respaldo: " + strings.Join(parts, " → ")
			}
			fmt.Fprintln(out, line)
		}
		if cfg.EnforceDistinctReviewerFamily {
			fmt.Fprintln(out, "OK: los revisores no comparten familia con el constructor (incluidos respaldos del chef)")
		} else {
			fmt.Fprintln(out, "AVISO: enforce_distinct_reviewer_family está desactivado; no se comprueban las familias")
		}
		stale := orchestrator.StaleBinaries(root)
		for _, b := range stale {
			fmt.Fprintf(out, "  [aviso] binario desactualizado: %s (compilado %s) es más viejo que %s (%s); recompílalo\n",
				b.Binary, b.Built.Format("2006-01-02 15:04"), b.Source, b.Edited.Format("2006-01-02 15:04"))
		}
		provs := orchestrator.ProvidersWithChains(fallbackChains, agents)
		var retroChain []orchestrator.Agent
		if rc, err := orchestrator.BuildRoleChain(cfg, "retro", "intake"); err == nil {
			retroChain = rc
			provs = orchestrator.ProvidersWithChains(fallbackChains, map[string]orchestrator.Agent{"retro": orchestrator.ChainAgent{Agents: rc}}, agents)
		} else {
			fmt.Fprintln(out, "  [aviso] retro:", err)
		}
		findings := append(orchestrator.AuditEnv(os.Environ()), orchestrator.AuditUserConfig("", provs)...)
		findings = append(findings, orchestrator.CheckModelCatalogs(checkAgents(agents, fallbackChains, retroChain), orchestrator.ListAgyModels)...)
		warn, risk := orchestrator.PrintAudit(out, findings)
		if n, exists, err := orchestrator.CountOpenPending(*vault); err != nil {
			fmt.Fprintln(out, "[aviso] pendientes:", err)
		} else if exists {
			fmt.Fprintf(out, "pendientes: %d abierto(s) (%s)\n", n, orchestrator.PendingDocPath)
		} else {
			fmt.Fprintln(out, "pendientes: 0 abierto(s)")
		}
		if *strict && warn+risk+len(stale) > 0 {
			fmt.Fprintf(errOut, "--strict: %d aviso(s) y %d riesgo(s) en la configuración de usuario, %d binario(s) desactualizado(s)\n", warn, risk, len(stale))
			return exitError
		}
		return exitOK
	}
	if *repo == "" {
		fmt.Fprintln(errOut, "falta --repo")
		return exitUsage
	}
	if !auditGate(orchestrator.ProvidersWithChains(fallbackChains, agents), *allowUserConfig, errOut) {
		return exitError
	}
	if *workdir == "" && rec == nil {
		abs, _ := filepath.Abs(*repo)
		*workdir = filepath.Join(filepath.Dir(abs), filepath.Base(abs)+".blackfactory")
	}
	var parsedFormatters []bfcore.FormatterRule
	for _, spec := range formats {
		rule, ferr := bfcore.ParseFormatterSpec(spec)
		if ferr != nil {
			fmt.Fprintln(errOut, "error en --format:", ferr)
			return exitUsage
		}
		parsedFormatters = append(parsedFormatters, rule)
	}
	if m := strings.TrimSpace(*maturity); m != "" {
		if merr := bfcore.ValidateMaturity(m); merr != nil {
			fmt.Fprintln(errOut, "error en --maturity:", merr)
			return exitUsage
		}
	}
	reader := bufio.NewReader(in)
	opts := orchestrator.Options{
		FactoryRoot: root, Request: *request, Title: *title, Repo: *repo, Vault: *vault, Project: *project,
		WorkDir: *workdir, Telemetry: *telemetry, ConfigPath: absPath(*cfgPath), Author: *author, Target: *target, Tests: tests, AutoDecide: *autoDecide, MaxCycles: *maxCycles,
		Maturity: strings.TrimSpace(*maturity), Formatters: parsedFormatters, Sidecars: sidecars, IgnoreGenerated: ignoreGen,
		Pricing: cfg.Pricing,
		Agents:  agents, Fallbacks: fallbacks, FallbackChains: fallbackChains, EnforceDistinct: cfg.EnforceDistinctReviewerFamily, Now: time.Now, Log: errOut,
		Ask: func(q string) (string, error) {
			fmt.Fprintf(out, "%s: ", q)
			line, err := reader.ReadString('\n')
			if err != nil && line == "" {
				return "", fmt.Errorf("sin respuesta: %w", err)
			}
			return strings.TrimSpace(line), nil
		},
	}
	var res orchestrator.Result
	switch sub {
	case "run":
		res, err = p.start(ctx, opts)
	case "resume":
		if len(pos) != 1 {
			fmt.Fprintln(errOut, "uso: bf resume <runs/WI-….json>")
			return exitUsage
		}
		if rec != nil {
			orchestrator.ApplyRecordDefaults(&opts, *rec, pos[0], explicit)
		}
		res, err = p.resume(ctx, opts, pos[0])
	default:
		usage(errOut)
		return exitUsage
	}
	js, _ := json.MarshalIndent(res, "", "  ")
	fmt.Fprintln(out, string(js))
	if err != nil {
		fmt.Fprintln(errOut, "error:", err)
		return exitError
	}
	switch res.Stage {
	case orchestrator.StagePaused:
		fmt.Fprintln(errOut, "pausa:", res.Message)
		return exitHuman
	case orchestrator.StageIntegrated:
		// Run y Resume resuelven el proyecto sobre una copia de las opciones.
		if rec != nil && rec.Project != "" {
			opts.Project = rec.Project
		} else if opts.Project == "" {
			opts.Project = orchestrator.ProjectFromRepo(absPath(opts.Repo))
		}
		if n, err := orchestrator.RecordPending(opts.Vault, opts.Project, res.TaskDir, res.WorkItem, time.Now()); err != nil {
			fmt.Fprintln(errOut, "aviso: pendientes omitidos:", err)
		} else if n > 0 {
			printPendingAdded(errOut, n)
		}
		fallthrough
	case orchestrator.StageReady:
		if !*noRetro {
			autoRetro(ctx, cfg, opts.Vault, opts.Telemetry, opts.WorkDir, opts.Repo, *allowUserConfig, errOut)
		}
		return exitOK
	case orchestrator.StageConsulta:
		return exitConsulta
	}
	return exitHuman
}

func printPendingAdded(w io.Writer, n int) {
	fmt.Fprintf(w, "pendientes: %d nota(s) P2/P3 añadidas a %s\n", n, orchestrator.PendingDocPath)
}

// flag acepta la siguiente bandera como valor de texto si falta un argumento.
// En pendientes todas requieren valor. Para un texto que empiece por "--"
// se puede usar la forma --evidence=--texto.
func validPendingValues(args []string) bool {
	for i := 0; i < len(args); i++ {
		_, value, inline := strings.Cut(args[i], "=")
		if !inline {
			i++
			if i >= len(args) || strings.HasPrefix(args[i], "--") {
				return false
			}
			value = args[i]
		}
		if strings.TrimSpace(value) == "" {
			return false
		}
	}
	return true
}

// pendientes solo registra las banderas de esta consulta, sin cargar agentes.
func pendientes(fs *flag.FlagSet, args []string, defaultVault string, out, errOut io.Writer) int {
	vault := fs.String("vault", defaultVault, "bóveda de 0_Brain")
	task := fs.String("import", "", "directorio de la tarea integrada")
	project := fs.String("project", "", "proyecto de la tarea que se importa")
	id := fs.String("close", "", "ID del pendiente que se cierra (P-NNN)")
	by := fs.String("by", "", "persona que cierra el pendiente")
	evidence := fs.String("evidence", "", "evidencia del cierre")
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	importing := *task != "" || *project != ""
	closing := *id != "" || *by != "" || *evidence != ""
	if fs.NArg() != 0 || !validPendingValues(args) || (importing && closing) ||
		(importing && (*task == "" || *project == "")) ||
		(closing && (*id == "" || *by == "" || *evidence == "")) {
		fmt.Fprintln(errOut, "uso: bf pendientes [--vault V] [--import <dir-tarea> --project P | --close P-NNN --by A --evidence E]")
		return exitUsage
	}
	switch {
	case importing:
		n, err := orchestrator.RecordPending(*vault, *project, absPath(*task), "", time.Now())
		if err != nil {
			fmt.Fprintln(errOut, "error:", err)
			return exitError
		}
		printPendingAdded(out, n)
	case closing:
		if err := orchestrator.ClosePending(*vault, *id, *by, *evidence, time.Now()); err != nil {
			fmt.Fprintln(errOut, "error:", err)
			return exitError
		}
		fmt.Fprintf(out, "%s cerrado\n", *id)
	default:
		rows, err := orchestrator.ListOpenPending(*vault)
		if err != nil {
			fmt.Fprintln(errOut, "error:", err)
			return exitError
		}
		for _, p := range rows {
			fmt.Fprintf(out, "%s %s %s/%s %s:%d %s\n", p.ID, p.Severity, p.Project, p.Task, p.File, p.Line, p.Summary)
		}
		fmt.Fprintf(out, "%d pendiente(s) abierto(s)\n", len(rows))
	}
	return exitOK
}

// lessonStatus aplica --pin/--discard/--activate (sin models.json ni agente).
// lessonStatus aplica una decisión humana sobre una lección de la bóveda.
func lessonStatus(vault, pin, discard, activate string, out, errOut io.Writer) int {
	var id, status string
	n := 0
	for _, c := range []struct{ id, status string }{{pin, orchestrator.LessonPinned}, {discard, orchestrator.LessonDiscarded}, {activate, orchestrator.LessonActive}} {
		if c.id != "" {
			id, status = c.id, c.status
			n++
		}
	}
	if n != 1 {
		fmt.Fprintln(errOut, "uso: bf retro [--vault <bóveda>] --pin|--discard|--activate L-NNN (solo una)")
		return exitUsage
	}
	if err := orchestrator.SetLessonStatus(vault, id, status); err != nil {
		fmt.Fprintln(errOut, "error:", err)
		return exitError
	}
	fmt.Fprintf(out, "%s → %s\n", id, status)
	return exitOK
}

func retro(ctx context.Context, cfg orchestrator.Config, vault, telemetry, dir, repo string, pos []string, allowUserConfig bool, out, errOut io.Writer) int {
	if dir == "" && len(pos) == 1 {
		dir = pos[0]
	}
	if dir == "" {
		fmt.Fprintln(errOut, "uso: bf retro [--vault <bóveda>] [--repo <repo>] <workdir>  ·  bf retro [--vault <bóveda>] --pin|--discard|--activate L-NNN")
		return exitUsage
	}
	agent, err := retroAgentFor(cfg, repo, errOut)
	if err != nil {
		fmt.Fprintln(errOut, "error:", err)
		return exitError
	}
	if !auditGate(orchestrator.Providers(map[string]orchestrator.Agent{"retro": agent}), allowUserConfig, errOut) {
		return exitError
	}
	res, err := orchestrator.Retro(ctx, orchestrator.RetroOptions{Vault: vault, Telemetry: telemetry, WorkDir: dir, Agent: agent, Log: errOut})
	js, _ := json.MarshalIndent(res, "", "  ")
	fmt.Fprintln(out, string(js))
	if err != nil {
		fmt.Fprintln(errOut, "error:", err)
		return exitError
	}
	fmt.Fprintln(errOut, "lecciones:", filepath.Join(vault, filepath.FromSlash(orchestrator.LessonsDocPath)))
	return exitOK
}

// sweepAbandoned marca como abandonadas las corridas estancadas de los workdirs
// registrados (más --workdir) antes de bf check y bf stats. Nunca hace fallar el
// comando: un error se avisa por errOut.
func sweepAbandoned(cfg orchestrator.Config, telemetry, workdir string, errOut io.Writer) {
	dirs := orchestrator.RegisteredWorkdirs(telemetry)
	if workdir != "" {
		dirs = append(dirs, workdir)
	}
	marked, err := orchestrator.SweepAbandoned(telemetry, dirs, cfg.StaleAfter(), time.Now())
	for _, a := range marked {
		fmt.Fprintf(errOut, "[bf] abandonada: %s/%s (etapa %s, sin actividad desde %s)\n", a.Project, a.WorkItem, a.FromStage, a.LastActivity.Format("2006-01-02"))
	}
	if err != nil {
		fmt.Fprintln(errOut, "aviso: barrido de corridas abandonadas incompleto:", err)
	}
}

// autoRetro cierra el ciclo de retroalimentación al terminar una tarea: destila
// en lecciones las observaciones nuevas del workdir (sin observaciones nuevas no
// llama a ningún agente). Es best-effort: un fallo se avisa por errOut y no
// cambia el resultado de la corrida; la salida JSON de stdout no se toca.
func autoRetro(ctx context.Context, cfg orchestrator.Config, vault, telemetry, workdir, repo string, allowUserConfig bool, errOut io.Writer) {
	warn := func(err error) { fmt.Fprintln(errOut, "aviso: retro automática omitida:", err) }
	agent, err := retroAgentFor(cfg, repo, errOut)
	if err != nil {
		warn(err)
		return
	}
	for _, f := range orchestrator.AuditUserConfig("", orchestrator.Providers(map[string]orchestrator.Agent{"retro": agent})) {
		if f.Level == orchestrator.AuditRisk && !allowUserConfig {
			warn(fmt.Errorf("la configuración del agente de retro tiene riesgos (revísala con bf check)"))
			return
		}
	}
	res, err := orchestrator.Retro(ctx, orchestrator.RetroOptions{Vault: vault, Telemetry: telemetry, WorkDir: workdir, Agent: agent, Log: errOut})
	if err != nil {
		warn(err)
		return
	}
	fmt.Fprintf(errOut, "retro: %d observación(es) nueva(s), %d lección(es), %d inyectable(s)\n", res.NewObservations, res.Total, res.Injectable)
}

// auditGate muestra los avisos y riesgos de la configuración heredada por los
// agentes (lo neutralizado no se repite) y se niega a seguir si hay riesgos.
func auditGate(providers []string, allow bool, errOut io.Writer) bool {
	var notable []orchestrator.AuditFinding
	for _, f := range append(orchestrator.AuditEnv(os.Environ()), orchestrator.AuditUserConfig("", providers)...) {
		if f.Level != orchestrator.AuditInfo {
			notable = append(notable, f)
		}
	}
	if len(notable) == 0 {
		return true
	}
	if _, risk := orchestrator.PrintAudit(errOut, notable); risk > 0 && !allow {
		fmt.Fprintln(errOut, "error: la configuración heredada por los agentes tiene riesgos (revísala con bf check, o usa --allow-user-config)")
		return false
	}
	return true
}

const bancoUso = `uso: bf banco --role security|quality [--candidate N] [--case <nombre>] [--repeat 1-5]
              [--out <carpeta> | --workdir <workdir>] [--config models.json] [--telemetry events.jsonl]
     bf banco --list [--role security|quality]
     bf banco --continue <carpeta-de-una-ejecución> [--candidate N] [--config models.json]`

// bancoRolChain es la cadena de un rol revisor en models.json: principal y respaldos.
func bancoRolChain(cfg orchestrator.Config, role string) ([]orchestrator.Agent, error) {
	key := "reviewer:" + role
	return orchestrator.BuildRoleChain(cfg, key, key)
}

// banco mide a un único agente de la cadena de un revisor con los casos del
// banco. Solo informa: no cambia veredictos, revisores ni el filtro.
func (p pipeline) banco(ctx context.Context, fs *flag.FlagSet, args []string, root string, out, errOut io.Writer) int {
	cfgPath := fs.String("config", filepath.Join(root, "Orchestrator", "workflows", "models.json"), "proveedor por rol")
	role := fs.String("role", "", "revisor que se mide: security | quality")
	candidate := fs.Int("candidate", 0, "agente de la cadena del rol: 0 el principal, 1, 2… los respaldos (sin cambiar de agente)")
	caso := fs.String("case", "", "ejecuta solo este caso")
	repeat := fs.Int("repeat", 1, "repeticiones de cada caso (1 a 5)")
	outDir := fs.String("out", "", "carpeta de resultados (por defecto <workdir>/banco-revisores/)")
	workdir := fs.String("workdir", "", "estado de bf; los resultados van a <workdir>/banco-revisores/")
	list := fs.Bool("list", false, "muestra los casos sin llamar a ningún agente")
	cont := fs.String("continue", "", "carpeta de una ejecución incompleta: ejecuta solo lo que falta")
	telemetry := fs.String("telemetry", orchestrator.DefaultTelemetry(root), "telemetría de la factoría (events.jsonl)")
	project := fs.String("project", "", "proyecto de los eventos de telemetría")
	allowUserConfig := fs.Bool("allow-user-config", false, "continúa aunque la configuración de usuario tenga riesgos")
	if err := fs.Parse(args); err != nil {
		fmt.Fprintln(errOut, bancoUso)
		return exitUsage
	}
	usageErr := func(format string, a ...any) int {
		fmt.Fprintf(errOut, "error de uso: "+format+"\n", a...)
		fmt.Fprintln(errOut, bancoUso)
		return exitUsage
	}
	if fs.NArg() > 0 {
		return usageErr("argumento inesperado %q", fs.Arg(0))
	}
	explicit := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { explicit[f.Name] = true })
	roles := orchestrator.BancoRoles()
	validRole := func(r string) bool {
		for _, x := range roles {
			if x == r {
				return true
			}
		}
		return false
	}
	casos := orchestrator.BancoCasosLista()

	if *list {
		if *cont != "" {
			return usageErr("--list y --continue no se combinan")
		}
		if *role != "" && !validRole(*role) {
			return usageErr("--role %q fuera del banco (solo %s)", *role, strings.Join(roles, " y "))
		}
		tw := 0
		for _, c := range casos {
			if len(c.Nombre) > tw {
				tw = len(c.Nombre)
			}
		}
		n := 0
		for _, c := range casos {
			if *role != "" && !containsStr(c.Roles, *role) {
				continue
			}
			tipo := "trampa"
			if c.Senuelo {
				tipo = "señuelo"
			}
			fmt.Fprintf(out, "%-*s  %-7s  %-8s  %s\n", tw, c.Nombre, c.Lenguaje, tipo, strings.Join(c.Roles, ","))
			n++
		}
		fmt.Fprintf(out, "%d caso(s)\n", n)
		return exitOK
	}

	var saved orchestrator.BancoResultado
	if *cont != "" {
		for _, f := range []string{"case", "repeat", "out", "workdir"} {
			if explicit[f] {
				return usageErr("--continue usa los casos, las repeticiones y la carpeta de la ejecución guardada; sobra --%s", f)
			}
		}
		var err error
		if saved, err = orchestrator.BancoLeer(*cont); err != nil {
			fmt.Fprintln(errOut, "error:", err)
			return exitError
		}
		if explicit["role"] && *role != saved.Rol {
			return usageErr("la ejecución de %s es del rol %s, no de %s", *cont, saved.Rol, *role)
		}
		*role = saved.Rol
		if !explicit["candidate"] {
			*candidate = saved.Candidato
		}
	} else {
		if !validRole(*role) {
			if *role == "" {
				return usageErr("falta --role (%s)", strings.Join(roles, " o "))
			}
			return usageErr("--role %q fuera del banco (solo %s; ui y ux necesitan imágenes)", *role, strings.Join(roles, " y "))
		}
		if *repeat < 1 || *repeat > 5 {
			return usageErr("--repeat va de 1 a 5 (es %d)", *repeat)
		}
		if *caso != "" {
			found := false
			for _, c := range casos {
				if c.Nombre == *caso {
					found = true
					if !containsStr(c.Roles, *role) {
						return usageErr("el caso %q no es para %s (es para %s)", *caso, *role, strings.Join(c.Roles, ", "))
					}
				}
			}
			if !found {
				return usageErr("caso desconocido %q (bf banco --list muestra los casos)", *caso)
			}
		}
		if strings.TrimSpace(*outDir) == "" {
			if strings.TrimSpace(*workdir) == "" {
				return usageErr("falta --out o --workdir: los resultados van a <workdir>/banco-revisores/")
			}
			*outDir = filepath.Join(*workdir, "banco-revisores")
		}
	}
	if *candidate < 0 {
		return usageErr("--candidate es 0 (el principal) o el número de un respaldo (es %d)", *candidate)
	}

	cfg, err := orchestrator.LoadConfig(*cfgPath)
	if err != nil {
		fmt.Fprintln(errOut, "error:", err)
		return exitError
	}
	buildChain := p.bancoChain
	if buildChain == nil {
		buildChain = bancoRolChain
	}
	chain, err := buildChain(cfg, *role)
	if err != nil {
		fmt.Fprintln(errOut, "error:", err)
		return exitError
	}
	if *candidate >= len(chain) {
		var names []string
		for i, a := range chain {
			names = append(names, fmt.Sprintf("%d=%s", i, a.Name()))
		}
		return usageErr("--candidate %d fuera de la cadena de reviewer:%s (%s)", *candidate, *role, strings.Join(names, ", "))
	}
	agent := chain[*candidate]
	if !auditGate(orchestrator.Providers(map[string]orchestrator.Agent{"banco": agent}), *allowUserConfig, errOut) {
		return exitError
	}
	fmt.Fprintf(errOut, "[bf] banco: candidato %d de reviewer:%s: %s (%s), sin respaldos\n", *candidate, *role, agent.Name(), agent.Family())

	var names []string
	if *caso != "" {
		names = []string{*caso}
	}
	res, err := orchestrator.Banco(ctx, orchestrator.BancoOptions{
		Role: *role, Cadena: chain, Candidato: *candidate, Casos: names, Repeat: *repeat, Out: *outDir, Continue: *cont,
		FactoryRoot: root, Telemetry: *telemetry, Project: *project, Pricing: cfg.Pricing, Now: time.Now, Log: errOut,
	})
	if res.Carpeta != "" {
		if md, rerr := os.ReadFile(filepath.Join(res.Carpeta, "resultado.md")); rerr == nil {
			fmt.Fprint(out, string(md))
		}
		fmt.Fprintln(errOut, "[bf] banco: resultados en", res.Carpeta)
	}
	if err != nil {
		fmt.Fprintln(errOut, "error:", err)
		return exitError
	}
	return exitOK
}

func containsStr(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
