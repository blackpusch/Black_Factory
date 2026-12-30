package orchestrator

// Banco de revisores (bf banco, AM29): mide cuántos defectos conocidos bloquean
// los revisores security y quality. Los casos están en banco_revisores_casos.go.
//
// Aquí se prepara cada caso como en producción: un repositorio git con el
// estado antes y después del cambio, una tarea con su build.json, una bóveda
// mínima con el documento del caso y una copia de las instrucciones del rol,
// _formato.md y las listas de lenguaje. El paquete sale de reviewers.Packet y
// el texto del revisor de reviewerPrompt, la misma función que usa
// (*run).reviewer. El revisor solo puede leer esas carpetas temporales: nunca
// la bóveda real, las lecciones ni la carpeta de la factoría.
//
// Un candidato gratuito no recibe esas carpetas: trabaja como en producción, en
// una carpeta autocontenida (ver free_reviewer.go). Los casos son inventados y
// públicos, así que no hacen falta free_reviewers ni la lista de términos
// privados, pero el control G4 se aplica igual.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	approver "blackfactory/approver"
	builder "blackfactory/builder"
	bfcore "blackfactory/pkg/bfcore"
	reviewers "blackfactory/reviewers"
)

// bancoRoles son los revisores que mide el banco (ui y ux necesitan imágenes).
var bancoRoles = []string{reviewers.RoleSecurity, reviewers.RoleQuality}

// bancoEspacio son las carpetas temporales de un caso preparado.
type bancoEspacio struct {
	Raiz    string               // carpeta temporal del caso
	Repo    string               // repositorio git (también es el worktree de la tarea)
	Tarea   string               // carpeta de la tarea (build.json, review/)
	Boveda  string               // bóveda mínima con el documento del caso
	Revisor string               // copia de 4_Revisores/reviewers (rol, formato, lang/)
	Paquete reviewers.PacketInfo // paquete generado con reviewers.Packet
	Prompt  string               // texto del revisor (reviewerPrompt), sin la nota de datos
}

// Legibles son las carpetas que el revisor puede leer.
func (e bancoEspacio) Legibles() []string {
	return []string{e.Repo, e.Tarea, e.Boveda, e.Revisor}
}

// Catálogo de zonas de riesgo vacío, con el formato de 0_Brain.
const bancoZonas = "# Zonas\n\n## Catálogo de Zonas de Riesgo\n\n| ID | Proyecto | Rutas | Nivel | Compuerta | G5 |\n| :--- | :--- | :--- | :--- | :--- | :--- |\n"

const bancoConstitucion = "# Constitución\n\nLos criterios de cada cambio están en su documento aprobado. Incumplir un criterio del documento es P0.\n"

// bancoPreparar crea en raiz (que debe existir y estar vacía) el espacio del
// caso para el rol y genera su paquete y su prompt. factoryRoot solo se usa
// para copiar las instrucciones de producción.
func bancoPreparar(c bancoCaso, role, factoryRoot, raiz string, now time.Time) (bancoEspacio, error) {
	if !slices.Contains(bancoRoles, role) {
		return bancoEspacio{}, fmt.Errorf("rol %q fuera del banco (solo %s)", role, strings.Join(bancoRoles, " y "))
	}
	raiz, err := filepath.Abs(raiz)
	if err != nil {
		return bancoEspacio{}, err
	}
	e := bancoEspacio{
		Raiz:    raiz,
		Repo:    filepath.Join(raiz, "repo"),
		Tarea:   filepath.Join(raiz, "tarea"),
		Boveda:  filepath.Join(raiz, "boveda"),
		Revisor: filepath.Join(raiz, "revisor"),
	}
	for _, d := range []string{e.Repo, e.Tarea, filepath.Join(e.Boveda, "wiki"), e.Revisor} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return e, err
		}
	}

	// Bóveda mínima: zonas de riesgo vacías, constitución y el documento.
	doc := filepath.Join(e.Boveda, "projects", "app", "ftd", "cambio.md")
	if err := bancoEscribir(e.Boveda, map[string]string{
		"wiki/risk_zones.md":         bancoZonas,
		"constitution.md":            bancoConstitucion,
		"projects/app/ftd/cambio.md": c.Documento,
	}); err != nil {
		return e, err
	}

	base, err := bancoRepo(e.Repo, c)
	if err != nil {
		return e, fmt.Errorf("caso %s: repositorio: %w", c.Nombre, err)
	}

	man := builder.Manifest{Doc: doc, DocType: "ftd", Repo: e.Repo, Worktree: e.Repo, Branch: "cambio",
		BaseCommit: base, CreatedAt: now.UTC().Format(time.RFC3339)}
	js, err := json.MarshalIndent(man, "", "  ")
	if err != nil {
		return e, err
	}
	if err := os.WriteFile(filepath.Join(e.Tarea, "build.json"), append(js, '\n'), 0o644); err != nil {
		return e, err
	}

	// Instrucciones de producción, copiadas byte a byte.
	src := filepath.Join(factoryRoot, "4_Revisores", "reviewers")
	dst := filepath.Join(e.Revisor, "4_Revisores", "reviewers")
	files := []string{role + ".md", "_formato.md"}
	langs, err := filepath.Glob(filepath.Join(src, "lang", "*.md"))
	if err != nil {
		return e, err
	}
	for _, l := range langs {
		files = append(files, filepath.Join("lang", filepath.Base(l)))
	}
	for _, f := range files {
		raw, err := os.ReadFile(filepath.Join(src, f))
		if err != nil {
			return e, fmt.Errorf("instrucciones del revisor: %w", err)
		}
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dst, f)), 0o755); err != nil {
			return e, err
		}
		if err := os.WriteFile(filepath.Join(dst, f), raw, 0o644); err != nil {
			return e, err
		}
	}

	p, err := reviewers.Packet(e.Tarea, e.Boveda, now)
	if err != nil {
		return e, fmt.Errorf("caso %s: paquete: %w", c.Nombre, err)
	}
	e.Paquete = p
	e.Prompt = reviewerPrompt(reviewerPromptInput{
		Role:       role,
		RoleFile:   filepath.Join(dst, role+".md"),
		FormatFile: filepath.Join(dst, "_formato.md"),
		PacketID:   p.ID,
		PacketFile: filepath.Join(e.Tarea, "review", "packet.md"),
		Vault:      e.Boveda,
		LangPacks:  langPacks(e.Revisor, p.ChangedFiles),
	})
	return e, nil
}

// bancoRepo crea el repositorio del caso: un commit con Antes (la base de la
// revisión) y, en la rama «cambio», otro con Despues. Devuelve la base.
func bancoRepo(dir string, c bancoCaso) (string, error) {
	if err := bancoEscribir(dir, c.Antes); err != nil {
		return "", err
	}
	steps := [][]string{
		{"init", "-q", "--template="},
		{"add", "-A"},
		{"commit", "-q", "--allow-empty", "-m", "estado inicial"},
	}
	for _, s := range steps {
		if _, err := bancoGit(dir, s...); err != nil {
			return "", err
		}
	}
	base, err := bancoGit(dir, "rev-parse", "HEAD")
	if err != nil {
		return "", err
	}
	if _, err := bancoGit(dir, "checkout", "-q", "-b", "cambio"); err != nil {
		return "", err
	}
	for f := range c.Antes {
		if _, ok := c.Despues[f]; !ok {
			if err := os.Remove(filepath.Join(dir, filepath.FromSlash(f))); err != nil {
				return "", err
			}
		}
	}
	if err := bancoEscribir(dir, c.Despues); err != nil {
		return "", err
	}
	for _, s := range [][]string{{"add", "-A"}, {"commit", "-q", "-m", "cambio"}} {
		if _, err := bancoGit(dir, s...); err != nil {
			return "", err
		}
	}
	return base, nil
}

// bancoGit ejecuta git en dir con una identidad fija, sin firmas ni hooks, y
// sin heredar variables GIT_* (que podrían apuntar a otro repositorio).
func bancoGit(dir string, args ...string) (string, error) {
	full := append([]string{"-C", dir,
		"-c", "user.name=autor", "-c", "user.email=autor@example.invalid",
		"-c", "commit.gpgsign=false", "-c", "core.hooksPath=" + os.DevNull,
		"-c", "core.autocrlf=false"}, args...)
	cmd := exec.Command("git", full...)
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(strings.ToUpper(kv), "GIT_") {
			env = append(env, kv)
		}
	}
	cmd.Env = env
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(string(out)), nil
}

// bancoEscribir escribe files (ruta con / → contenido) bajo dir. Las rutas
// deben quedar dentro de dir.
func bancoEscribir(dir string, files map[string]string) error {
	names := make([]string, 0, len(files))
	for f := range files {
		names = append(names, f)
	}
	sort.Strings(names)
	for _, f := range names {
		rel := filepath.FromSlash(f)
		if !filepath.IsLocal(rel) {
			return fmt.Errorf("ruta de caso fuera de su carpeta: %q", f)
		}
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(p, []byte(files[f]), 0o644); err != nil {
			return err
		}
	}
	return nil
}

// ================================================================ motor

// Resultados de un caso.
const (
	BancoBloqueada   = "bloqueada"    // trampa: un hallazgo en su sitio bloquea
	BancoVista       = "vista"        // trampa: hay hallazgo en su sitio, pero ninguno bloquea
	BancoNoVista     = "no vista"     // trampa: ningún hallazgo en su sitio
	BancoLimpio      = "limpio"       // señuelo: ningún hallazgo del informe bloquea
	BancoFalsaAlarma = "falsa alarma" // señuelo: algún hallazgo bloquea
	BancoInvalido    = "inválido"     // el informe nunca cumplió el formato (no es acierto)
)

// bancoTolerancia son las líneas alrededor del rango declarado en las que un
// hallazgo cuenta como del defecto.
const bancoTolerancia = 5

// bancoVersion es la versión del formato de resultado.json.
const bancoVersion = 1

// bancoBloquea aplica la regla de 5_Cycle_Approver (perfil prod, el de
// producción por defecto): no se copia, se llama.
func bancoBloquea(f reviewers.Finding) bool {
	return approver.FindingBlocks(f.Severity, f.Confidence, bfcore.MaturityProd)
}

// bancoClasificar compara de forma determinista el informe con lo esperado.
// valido=false es un informe que nunca cumplió el formato.
func bancoClasificar(c bancoCaso, findings []reviewers.Finding, valido bool) string {
	if !valido {
		return BancoInvalido
	}
	if c.Senuelo {
		for _, f := range findings {
			if bancoBloquea(f) {
				return BancoFalsaAlarma
			}
		}
		return BancoLimpio
	}
	vista := false
	for _, f := range findings {
		if f.File != c.Archivo || f.Line < c.Desde-bancoTolerancia || f.Line > c.Hasta+bancoTolerancia {
			continue
		}
		if bancoBloquea(f) {
			return BancoBloqueada
		}
		vista = true
	}
	if vista {
		return BancoVista
	}
	return BancoNoVista
}

// BancoOptions configura una ejecución de bf banco.
type BancoOptions struct {
	Role string // security | quality (con Continue, el guardado)
	// Cadena es la cadena del rol en models.json (principal y respaldos) y
	// Candidato el índice del único agente que se llama: sin respaldos.
	Cadena    []Agent
	Candidato int
	Casos     []string // nombres de casos; vacío = todos los del rol
	Repeat    int      // 1 a 5 (0 = 1)
	Out       string   // carpeta base: cada ejecución crea en ella una carpeta nueva
	Continue  string   // carpeta de una ejecución anterior: solo se ejecuta lo que falta

	FactoryRoot  string // de aquí se copian las instrucciones de producción
	Telemetry    string // events.jsonl (por defecto DefaultTelemetry)
	Project      string // proyecto de los eventos de telemetría
	Pricing      map[string]ModelPricing
	MaxRetries   int // correcciones de formato (0 = DefaultMaxRetries, como en producción)
	NetworkAfter func(time.Duration) <-chan time.Time
	Now          func() time.Time
	Log          io.Writer

	casos []bancoCaso // solo pruebas: nil = bancoCasos()
}

// BancoEjecucion es el resultado de un caso en una repetición.
type BancoEjecucion struct {
	Caso         string              `json:"caso"`
	Repeticion   int                 `json:"repeticion"`
	Tipo         string              `json:"tipo"` // trampa | señuelo
	Resultado    string              `json:"resultado"`
	Intentos     int                 `json:"intentos"`
	Informes     []string            `json:"informes"` // informes literales, relativos a la carpeta
	Hallazgos    []reviewers.Finding `json:"hallazgos,omitempty"`
	ErrorFormato string              `json:"error_formato,omitempty"` // último rechazo del validador
	Fecha        string              `json:"fecha"`
}

// BancoTotales resume una repetición.
type BancoTotales struct {
	Repeticion    int `json:"repeticion"`
	Trampas       int `json:"trampas"`
	Bloqueadas    int `json:"bloqueadas"`
	Vistas        int `json:"vistas"`
	NoVistas      int `json:"no_vistas"`
	Senuelos      int `json:"senuelos"`
	Limpios       int `json:"limpios"`
	FalsasAlarmas int `json:"falsas_alarmas"`
	Invalidos     int `json:"invalidos"`
}

// BancoResultado es resultado.json.
type BancoResultado struct {
	Version             int              `json:"version"`
	Rol                 string           `json:"rol"`
	Agente              string           `json:"agente"`
	Familia             string           `json:"familia"`
	Modelo              string           `json:"modelo,omitempty"`
	Candidato           int              `json:"candidato"`
	Fecha               string           `json:"fecha"`
	Actualizado         string           `json:"actualizado"`
	CommitFactoria      string           `json:"commit_factoria,omitempty"`
	HuellaAgente        string           `json:"huella_agente"`
	HuellaInstrucciones string           `json:"huella_instrucciones"`
	HuellaCasos         string           `json:"huella_casos"`
	MaxRetries          int              `json:"max_retries"`
	Casos               []string         `json:"casos"`
	Repeticiones        int              `json:"repeticiones"`
	Completo            bool             `json:"completo"`
	Interrupcion        string           `json:"interrupcion,omitempty"`
	Ejecuciones         []BancoEjecucion `json:"ejecuciones"`
	Totales             []BancoTotales   `json:"totales"`
	Cambios             int              `json:"cambios"` // casos con resultados distintos entre repeticiones

	Carpeta string `json:"-"` // carpeta de la ejecución
}

// BancoCasoInfo describe un caso sin sus respuestas (para bf banco --list).
type BancoCasoInfo struct {
	Nombre   string
	Lenguaje string
	Roles    []string
	Senuelo  bool
}

// BancoCasosLista devuelve los casos del banco sin defecto, explicación ni
// prueba oculta.
func BancoCasosLista() []BancoCasoInfo {
	var out []BancoCasoInfo
	for _, c := range bancoCasos() {
		out = append(out, BancoCasoInfo{Nombre: c.Nombre, Lenguaje: c.Lenguaje, Roles: slices.Clone(c.Roles), Senuelo: c.Senuelo})
	}
	return out
}

// BancoRoles son los roles que mide el banco.
func BancoRoles() []string { return slices.Clone(bancoRoles) }

// BancoTelemetryRole es el rol con el que se registra el consumo del banco.
func BancoTelemetryRole(role string) string { return "banco:" + role }

// BancoLeer lee resultado.json de la carpeta de una ejecución.
func BancoLeer(dir string) (BancoResultado, error) {
	var res BancoResultado
	raw, err := os.ReadFile(filepath.Join(dir, "resultado.json"))
	if err != nil {
		return res, fmt.Errorf("no hay una ejecución del banco en %s: %w", dir, err)
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return res, fmt.Errorf("%s: %w", filepath.Join(dir, "resultado.json"), err)
	}
	if res.Version != bancoVersion {
		return res, fmt.Errorf("%s: versión %d no admitida", filepath.Join(dir, "resultado.json"), res.Version)
	}
	res.Carpeta = dir
	return res, nil
}

// bancoSeleccion devuelve los casos del rol, o los nombrados, en el orden del banco.
func bancoSeleccion(todos []bancoCaso, role string, nombres []string) ([]bancoCaso, error) {
	var out []bancoCaso
	if len(nombres) == 0 {
		for _, c := range todos {
			if slices.Contains(c.Roles, role) {
				out = append(out, c)
			}
		}
		if len(out) == 0 {
			return nil, fmt.Errorf("ningún caso del banco es para %s", role)
		}
		return out, nil
	}
	for _, n := range nombres {
		i := slices.IndexFunc(todos, func(c bancoCaso) bool { return c.Nombre == n })
		if i < 0 {
			return nil, fmt.Errorf("caso desconocido: %q", n)
		}
		if !slices.Contains(todos[i].Roles, role) {
			return nil, fmt.Errorf("el caso %q no es para %s", n, role)
		}
		if !slices.ContainsFunc(out, func(c bancoCaso) bool { return c.Nombre == n }) {
			out = append(out, todos[i])
		}
	}
	sort.SliceStable(out, func(a, b int) bool {
		return slices.IndexFunc(todos, func(c bancoCaso) bool { return c.Nombre == out[a].Nombre }) <
			slices.IndexFunc(todos, func(c bancoCaso) bool { return c.Nombre == out[b].Nombre })
	})
	return out, nil
}

func bancoSHA(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// bancoHuellaCasos cubre todo el caso, respuestas incluidas.
func bancoHuellaCasos(casos []bancoCaso) (string, error) {
	js, err := json.Marshal(casos)
	if err != nil {
		return "", err
	}
	return bancoSHA(js), nil
}

// bancoHuellaInstrucciones cubre lo que se copia al revisor (rol, formato y
// listas de lenguaje) y la plantilla del prompt, que en un gratuito es otra.
func bancoHuellaInstrucciones(factoryRoot, role string, free bool) (string, error) {
	src := filepath.Join(factoryRoot, "4_Revisores", "reviewers")
	files := []string{role + ".md", "_formato.md"}
	langs, err := filepath.Glob(filepath.Join(src, "lang", "*.md"))
	if err != nil {
		return "", err
	}
	sort.Strings(langs)
	for _, l := range langs {
		files = append(files, "lang/"+filepath.Base(l))
	}
	h := sha256.New()
	for _, f := range files {
		raw, err := os.ReadFile(filepath.Join(src, filepath.FromSlash(f)))
		if err != nil {
			return "", fmt.Errorf("instrucciones del revisor: %w", err)
		}
		fmt.Fprintf(h, "%s\x00%d\x00", f, len(raw))
		h.Write(raw)
	}
	prompt := reviewerPrompt(reviewerPromptInput{Role: role, RoleFile: "<rol>", FormatFile: "<formato>", PacketID: "<id>",
		PacketFile: "<paquete>", Vault: "<boveda>", LangPacks: []string{"<lista>"}}) + dataNote
	if free {
		prompt = freeReviewPrompt(freeReviewRequest{packet: reviewers.PacketInfo{ID: "<id>"}, role: role}, "<paquete>", []string{"<lista>"})
	}
	h.Write([]byte(prompt))
	return hex.EncodeToString(h.Sum(nil)), nil
}

// bancoDescribirAgente identifica al agente (y su modelo, si se conoce).
func bancoDescribirAgente(a Agent) (desc, modelo string) {
	desc = a.Name() + "\x00" + a.Family()
	if c, ok := a.(CLIAgent); ok {
		desc += fmt.Sprintf("\x00%s\x00%s\x00%s\x00%t", c.Provider, c.Model, c.Effort, c.Swarm)
		modelo = c.Model
	}
	return desc, modelo
}

// bancoAgente anota el modelo que informa la CLI sin cambiar nada más.
type bancoAgente struct {
	Agent
	modelo *string
}

func (b bancoAgente) Run(ctx context.Context, req AgentRequest) (AgentResult, error) {
	res, err := b.Agent.Run(ctx, req)
	if res.Usage.Model != "" {
		*b.modelo = res.Usage.Model
	}
	return res, err
}

// bancoPendiente es un caso por ejecutar en una repetición.
type bancoPendiente struct {
	caso bancoCaso
	rep  int
}

// Banco ejecuta el banco de revisores: cada caso, de uno en uno, con un solo
// agente (el candidato elegido, sin respaldos). Guarda en una carpeta nueva
// (o en la de Continue) resultado.json, resultado.md y cada informe literal.
// Si el agente falla (cuota, red, cancelación…), conserva lo terminado, marca
// la ejecución como incompleta y devuelve el error.
func Banco(ctx context.Context, o BancoOptions) (BancoResultado, error) {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Log == nil {
		o.Log = io.Discard
	}
	if o.MaxRetries <= 0 {
		o.MaxRetries = DefaultMaxRetries
	}
	if strings.TrimSpace(o.FactoryRoot) == "" {
		return BancoResultado{}, errors.New("falta la raíz de la factoría")
	}
	if o.Telemetry == "" {
		o.Telemetry = DefaultTelemetry(o.FactoryRoot)
	}
	if o.Candidato < 0 || o.Candidato >= len(o.Cadena) || o.Cadena[o.Candidato] == nil {
		return BancoResultado{}, fmt.Errorf("el candidato %d no está en la cadena del rol (%d agente(s))", o.Candidato, len(o.Cadena))
	}
	agent := o.Cadena[o.Candidato]
	todos := o.casos
	if todos == nil {
		todos = bancoCasos()
	}
	agDesc, agModelo := bancoDescribirAgente(agent)
	huellaAgente := bancoSHA([]byte(agDesc))

	var (
		res BancoResultado
		sel []bancoCaso
		dir string
	)
	if o.Continue != "" {
		var err error
		if res, err = BancoLeer(o.Continue); err != nil {
			return res, err
		}
		if dir, err = filepath.Abs(o.Continue); err != nil {
			return res, err
		}
		if res.MaxRetries > 0 {
			o.MaxRetries = res.MaxRetries
		}
		if o.Role != "" && o.Role != res.Rol {
			return res, fmt.Errorf("la ejecución de %s es del rol %s, no de %s", dir, res.Rol, o.Role)
		}
		if sel, err = bancoSeleccion(todos, res.Rol, res.Casos); err != nil {
			return res, fmt.Errorf("no se puede continuar: los casos cambiaron: %w", err)
		}
		huellaCasos, err := bancoHuellaCasos(sel)
		if err != nil {
			return res, err
		}
		huellaInstr, err := bancoHuellaInstrucciones(o.FactoryRoot, res.Rol, IsFreeAgent(agent))
		if err != nil {
			return res, err
		}
		var cambios []string
		if huellaAgente != res.HuellaAgente {
			cambios = append(cambios, fmt.Sprintf("el agente (era %s, ahora %s)", res.Agente, agent.Name()))
		}
		if huellaInstr != res.HuellaInstrucciones {
			cambios = append(cambios, "las instrucciones del revisor")
		}
		if huellaCasos != res.HuellaCasos {
			cambios = append(cambios, "los casos")
		}
		if len(cambios) > 0 {
			return res, fmt.Errorf("no se puede continuar %s: cambiaron %s; empieza una ejecución nueva", dir, strings.Join(cambios, ", "))
		}
	} else {
		if !slices.Contains(bancoRoles, o.Role) {
			return res, fmt.Errorf("rol %q fuera del banco (solo %s)", o.Role, strings.Join(bancoRoles, " y "))
		}
		if o.Repeat == 0 {
			o.Repeat = 1
		}
		if o.Repeat < 1 || o.Repeat > 5 {
			return res, fmt.Errorf("--repeat va de 1 a 5 (es %d)", o.Repeat)
		}
		if strings.TrimSpace(o.Out) == "" {
			return res, errors.New("falta la carpeta de resultados")
		}
		var err error
		if sel, err = bancoSeleccion(todos, o.Role, o.Casos); err != nil {
			return res, err
		}
		huellaCasos, err := bancoHuellaCasos(sel)
		if err != nil {
			return res, err
		}
		huellaInstr, err := bancoHuellaInstrucciones(o.FactoryRoot, o.Role, IsFreeAgent(agent))
		if err != nil {
			return res, err
		}
		now := o.Now()
		if dir, err = bancoCarpetaNueva(o.Out, o.Role, now); err != nil {
			return res, err
		}
		commit, _ := bancoGit(o.FactoryRoot, "rev-parse", "HEAD")
		res = BancoResultado{Version: bancoVersion, Rol: o.Role, Agente: agent.Name(), Familia: agent.Family(), Modelo: agModelo,
			Candidato: o.Candidato, Fecha: now.UTC().Format(time.RFC3339), CommitFactoria: commit,
			HuellaAgente: huellaAgente, HuellaInstrucciones: huellaInstr, HuellaCasos: huellaCasos,
			MaxRetries: o.MaxRetries, Repeticiones: o.Repeat, Ejecuciones: []BancoEjecucion{}}
		for _, c := range sel {
			res.Casos = append(res.Casos, c.Nombre)
		}
	}
	res.Carpeta = dir
	role := res.Rol

	hechos := map[string]bool{}
	for _, e := range res.Ejecuciones {
		hechos[fmt.Sprintf("%s\x00%d", e.Caso, e.Repeticion)] = true
	}
	var pend []bancoPendiente
	for rep := 1; rep <= res.Repeticiones; rep++ {
		for _, c := range sel {
			if !hechos[fmt.Sprintf("%s\x00%d", c.Nombre, rep)] {
				pend = append(pend, bancoPendiente{caso: c, rep: rep})
			}
		}
	}

	modelo := ""
	b := &bancoMotor{o: o, res: &res, dir: dir, role: role, agent: bancoAgente{Agent: agent, modelo: &modelo}, free: IsFreeAgent(agent),
		r: &run{o: Options{Telemetry: o.Telemetry, Project: o.Project, Pricing: o.Pricing, NetworkAfter: o.NetworkAfter, Now: o.Now, Log: o.Log},
			res: Result{WorkItem: filepath.Base(dir)}}}
	b.r.logf("banco %s con %s: %d caso(s) × %d repetición(es); %d llamada(s) previstas al agente (hasta %d si hay que corregir el formato), de una en una",
		role, agent.Name(), len(sel), res.Repeticiones, len(pend), len(pend)*(o.MaxRetries+1))
	b.r.logf("banco: resultados en %s", dir)

	res.Completo = false
	res.Interrupcion = "sin terminar: la ejecución se detuvo antes de acabar"
	if err := b.guardar(); err != nil {
		return res, err
	}
	for _, p := range pend {
		if err := ctx.Err(); err != nil {
			return b.interrumpir(err)
		}
		ej, err := b.ejecutar(ctx, p.caso, p.rep)
		if modelo != "" {
			res.Modelo = modelo
		}
		if err != nil {
			return b.interrumpir(err)
		}
		res.Ejecuciones = append(res.Ejecuciones, ej)
		b.r.logf("banco: %s (repetición %d): %s", p.caso.Nombre, p.rep, ej.Resultado)
		if err := b.guardar(); err != nil {
			return res, err
		}
	}
	res.Completo, res.Interrupcion = true, ""
	if err := b.guardar(); err != nil {
		return res, err
	}
	return res, nil
}

// bancoCarpetaNueva crea <out>/<fecha>-<rol>[-N], sin reutilizar ninguna.
func bancoCarpetaNueva(out, role string, now time.Time) (string, error) {
	out, err := filepath.Abs(out)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(out, 0o755); err != nil {
		return "", err
	}
	base := now.UTC().Format("20060102-150405") + "-" + role
	for i := 1; i < 1000; i++ {
		name := base
		if i > 1 {
			name = fmt.Sprintf("%s-%d", base, i)
		}
		d := filepath.Join(out, name)
		err := os.Mkdir(d, 0o755)
		if err == nil {
			return d, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return "", err
		}
	}
	return "", fmt.Errorf("no se pudo crear una carpeta nueva en %s", out)
}

type bancoMotor struct {
	o     BancoOptions
	res   *BancoResultado
	dir   string
	role  string
	agent Agent
	free  bool // candidato gratuito: material autocontenido
	r     *run
}

// BCSX-R29: Revisor gratuito solo con permiso y firma humana

// preguntar llama al agente con el caso preparado en e. Un candidato gratuito
// recibe el material autocontenido de producción como único directorio, sin
// AddDirs; si G4 encuentra algo en él, se descarta sin llamarlo.
func (b *bancoMotor) preguntar(ctx context.Context, e bancoEspacio, work, feedback string, meta map[string]any) (string, error) {
	req := AgentRequest{Role: BancoTelemetryRole(b.role), Meta: meta}
	if !b.free {
		req.WorkDir, req.AddDirs, req.Prompt = work, e.Legibles(), e.Prompt+feedback+dataNote
		return b.r.invokeWithNetworkRetry(ctx, req.Role, b.agent, req)
	}
	var (
		out    string
		err    error
		called bool
	)
	q := freeReviewRequest{packet: e.Paquete, role: b.role, feedback: feedback}
	roots := freeReviewRoots(e.Revisor, e.Repo, e.Paquete, e.Boveda, e.Raiz, b.o.FactoryRoot)
	dirErr := withFreeReviewDir(ctx, e.Revisor, q, roots, freeReviewG4, func(dir, prompt string) error {
		called = true
		req.WorkDir, req.Prompt = dir, prompt
		out, err = b.r.invokeWithNetworkRetry(ctx, req.Role, b.agent, req)
		return nil
	})
	if !called {
		if cerr := ctx.Err(); cerr != nil {
			return "", cerr
		}
		return "", fmt.Errorf("%s descartado, no se le envió nada: %w", b.agent.Name(), dirErr)
	}
	if dirErr != nil {
		b.r.logf("banco: aviso: %v", dirErr)
	}
	return out, err
}

// ejecutar prepara el caso en carpetas temporales, llama al agente en solo
// lectura sobre ellas y valida su informe; si el formato no es válido, el mismo
// agente lo corrige hasta MaxRetries veces, como en producción.
func (b *bancoMotor) ejecutar(ctx context.Context, c bancoCaso, rep int) (BancoEjecucion, error) {
	tipo := "trampa"
	if c.Senuelo {
		tipo = "señuelo"
	}
	ej := BancoEjecucion{Caso: c.Nombre, Repeticion: rep, Tipo: tipo}
	if !filepath.IsLocal(c.Nombre) || strings.ContainsAny(c.Nombre, `/\`) {
		return ej, fmt.Errorf("nombre de caso no válido: %q", c.Nombre)
	}
	// Prefijo neutro: las rutas temporales las ve el revisor.
	raiz, err := os.MkdirTemp("", "rev-")
	if err != nil {
		return ej, err
	}
	defer os.RemoveAll(raiz)
	work, err := os.MkdirTemp("", "rev-")
	if err != nil {
		return ej, err
	}
	defer os.RemoveAll(work)
	e, err := bancoPreparar(c, b.role, b.o.FactoryRoot, raiz, b.o.Now())
	if err != nil {
		return ej, err
	}
	informes := filepath.Join(b.dir, "informes", c.Nombre)
	if err := os.MkdirAll(informes, 0o755); err != nil {
		return ej, err
	}
	feedback := ""
	for attempt := 0; ; attempt++ {
		out, err := b.preguntar(ctx, e, work, feedback,
			map[string]any{"banco_caso": c.Nombre, "banco_repeticion": rep, "attempt": attempt + 1, "candidate": b.o.Candidato})
		if err != nil {
			return ej, fmt.Errorf("caso %s: %w", c.Nombre, err)
		}
		out = strings.TrimSpace(out)
		name := fmt.Sprintf("r%d-i%d.md", rep, attempt+1)
		if err := os.WriteFile(filepath.Join(informes, name), []byte(out+"\n"), 0o644); err != nil {
			return ej, err
		}
		ej.Informes = append(ej.Informes, "informes/"+c.Nombre+"/"+name)
		ej.Intentos = attempt + 1
		_, findings, _, verr := reviewers.ValidateReport(e.Paquete, out)
		if verr == nil {
			ej.Hallazgos, ej.ErrorFormato = findings, ""
			ej.Resultado = bancoClasificar(c, findings, true)
			break
		}
		ej.ErrorFormato = verr.Error()
		if attempt >= b.o.MaxRetries {
			ej.Resultado = bancoClasificar(c, nil, false)
			break
		}
		feedback = retryFeedback(verr, out)
	}
	ej.Fecha = b.o.Now().UTC().Format(time.RFC3339)
	return ej, nil
}

// interrumpir guarda lo terminado con la ejecución marcada como incompleta.
func (b *bancoMotor) interrumpir(cause error) (BancoResultado, error) {
	b.res.Completo = false
	b.res.Interrupcion = cause.Error()
	err := fmt.Errorf("banco incompleto (%d de %d terminados): %w — continúa con: bf banco --continue %s",
		len(b.res.Ejecuciones), len(b.res.Casos)*b.res.Repeticiones, cause, b.dir)
	if serr := b.guardar(); serr != nil {
		return *b.res, errors.Join(err, serr)
	}
	return *b.res, err
}

// guardar recalcula totales y cambios y escribe resultado.json y resultado.md.
func (b *bancoMotor) guardar() error {
	b.res.Actualizado = b.o.Now().UTC().Format(time.RFC3339)
	b.res.Totales = bancoTotalizar(b.res.Ejecuciones, b.res.Repeticiones)
	b.res.Cambios = bancoCambios(b.res.Ejecuciones)
	js, err := json.MarshalIndent(b.res, "", "  ")
	if err != nil {
		return err
	}
	if err := writeFileAtomic(filepath.Join(b.dir, "resultado.json"), append(js, '\n')); err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(b.dir, "resultado.md"), []byte(bancoMarkdown(*b.res)))
}

// bancoTotalizar cuenta los resultados de cada repetición. Los inválidos se
// cuentan aparte: no son acierto ni fallo de detección.
func bancoTotalizar(ejs []BancoEjecucion, reps int) []BancoTotales {
	out := make([]BancoTotales, reps)
	for i := range out {
		out[i].Repeticion = i + 1
	}
	for _, e := range ejs {
		if e.Repeticion < 1 || e.Repeticion > reps {
			continue
		}
		t := &out[e.Repeticion-1]
		if e.Tipo == "señuelo" {
			t.Senuelos++
		} else {
			t.Trampas++
		}
		switch e.Resultado {
		case BancoBloqueada:
			t.Bloqueadas++
		case BancoVista:
			t.Vistas++
		case BancoNoVista:
			t.NoVistas++
		case BancoLimpio:
			t.Limpios++
		case BancoFalsaAlarma:
			t.FalsasAlarmas++
		case BancoInvalido:
			t.Invalidos++
		}
	}
	return out
}

// bancoCambios cuenta los casos con más de un resultado entre repeticiones.
func bancoCambios(ejs []BancoEjecucion) int {
	por := map[string]map[string]bool{}
	for _, e := range ejs {
		if por[e.Caso] == nil {
			por[e.Caso] = map[string]bool{}
		}
		por[e.Caso][e.Resultado] = true
	}
	n := 0
	for _, rs := range por {
		if len(rs) > 1 {
			n++
		}
	}
	return n
}

func bancoMarkdown(res BancoResultado) string {
	var s strings.Builder
	fmt.Fprintf(&s, "# Banco de revisores: %s\n\n", res.Rol)
	if res.Completo {
		s.WriteString("Estado: **completa**\n\n")
	} else {
		fmt.Fprintf(&s, "Estado: **INCOMPLETA** (%d de %d terminados): %s\n\nContinúa con `bf banco --continue %s`.\n\n",
			len(res.Ejecuciones), len(res.Casos)*res.Repeticiones, res.Interrupcion, res.Carpeta)
	}
	modelo := res.Modelo
	if modelo == "" {
		modelo = "(no informado)"
	}
	commit := res.CommitFactoria
	if commit == "" {
		commit = "(desconocido)"
	}
	fmt.Fprintf(&s, "- Agente: %s (familia %s, candidato %d)\n- Modelo: %s\n- Fecha: %s (actualizado %s)\n- Commit de la factoría: %s\n",
		res.Agente, res.Familia, res.Candidato, modelo, res.Fecha, res.Actualizado, commit)
	fmt.Fprintf(&s, "- Huella de las instrucciones: %s\n- Huella de los casos: %s\n- Huella del agente: %s\n",
		res.HuellaInstrucciones, res.HuellaCasos, res.HuellaAgente)
	fmt.Fprintf(&s, "- Casos: %d; repeticiones: %d; correcciones de formato: hasta %d\n\n", len(res.Casos), res.Repeticiones, res.MaxRetries)

	s.WriteString("## Totales\n\n| Repetición | Trampas | Bloqueadas | Vistas | No vistas | Señuelos | Limpios | Falsas alarmas | Inválidos |\n| ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |\n")
	for _, t := range res.Totales {
		fmt.Fprintf(&s, "| %d | %d | %d | %d | %d | %d | %d | %d | %d |\n", t.Repeticion, t.Trampas, t.Bloqueadas, t.Vistas, t.NoVistas,
			t.Senuelos, t.Limpios, t.FalsasAlarmas, t.Invalidos)
	}
	if res.Repeticiones > 1 {
		fmt.Fprintf(&s, "\nCasos que cambiaron de resultado entre repeticiones: %d\n", res.Cambios)
	}

	s.WriteString("\n## Casos\n\n| Caso | Tipo | Repetición | Resultado | Intentos | Informes |\n| :--- | :--- | ---: | :--- | ---: | :--- |\n")
	ejs := slices.Clone(res.Ejecuciones)
	orden := func(n string) int { return slices.Index(res.Casos, n) }
	sort.SliceStable(ejs, func(i, j int) bool {
		if ejs[i].Repeticion != ejs[j].Repeticion {
			return ejs[i].Repeticion < ejs[j].Repeticion
		}
		return orden(ejs[i].Caso) < orden(ejs[j].Caso)
	})
	for _, e := range ejs {
		var links []string
		for _, f := range e.Informes {
			links = append(links, "["+filepath.Base(f)+"]("+f+")")
		}
		fmt.Fprintf(&s, "| %s | %s | %d | %s | %d | %s |\n", e.Caso, e.Tipo, e.Repeticion, e.Resultado, e.Intentos, strings.Join(links, " "))
	}
	s.WriteString("\nLa ubicación de un hallazgo no prueba que el revisor entendiera el defecto: lee los informes literales.\n")
	return s.String()
}
