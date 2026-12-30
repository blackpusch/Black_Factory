package orchestrator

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
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	approver "blackfactory/approver"
	builder "blackfactory/builder"
	intake "blackfactory/intake"
	bfcore "blackfactory/pkg/bfcore"
	reviewers "blackfactory/reviewers"
	riskgate "blackfactory/riskgate"
	specwriter "blackfactory/specwriter"
	ring "gengiswap/ring"
)

// Etapas en las que el orquestador se detiene o termina.
const (
	StageConsulta     = "consulta"      // la petición no autoriza cambios
	StageAclarar      = "aclarar"       // hay que preguntar al usuario
	StageSpecApproval = "spec-approval" // ASDD: una persona debe aprobar la spec
	StageAborted      = "aborted"       // GengiSWAP abortó la tarea
	StageIncomplete   = "incomplete"    // la construcción no terminó
	StageEscalated    = "escalated"     // 5_Cycle_Approver escaló a una persona
	StageHITL         = "hitl"          // 6_Filtro_de_Riesgo exige aprobación humana
	StageReady        = "ready"         // vía rápida, sin --target: lista para integrar
	StageIntegrated   = "integrated"    // integrada en la rama destino
	StageNeedsAction  = "needs-action"  // gate integrate requiere acción
	StagePlanDraft    = "plan-draft"    // ASDD: plan creado, pendiente de redactar
	StageBuilding     = "building"      // tarea creada: construcción en curso
	StageIntake       = "intake"        // WorkItem creado, triaje pendiente
	StageDocDraft     = "doc-draft"     // documento creado, contenido pendiente
	StagePaused       = "paused-quota"  // pausa reanudable por cuota, tiempo límite, red o porque ningún revisor pudo ver la captura
)

// Options configura una ejecución de bf.
type Options struct {
	FactoryRoot     string // raíz de Black Factory (skills y prompts de revisores)
	Request         string
	Title           string
	Repo            string // repositorio destino
	Vault           string // bóveda de 0_Brain
	Project         string // proyecto en la bóveda
	WorkDir         string // estado de bf: wi/, gengis/gengis_task, worktrees/, runs/
	Telemetry       string // events.jsonl de la factoría (por defecto DefaultTelemetry)
	Pricing         map[string]ModelPricing
	ConfigPath      string // models.json usado (se guarda en runs/<WI>.json para bf resume)
	derivedProject  bool   // el proyecto se dedujo del nombre del repositorio
	Author          string
	Target          string   // rama destino para gate integrate (vacío = no integrar)
	Tests           []string // pruebas del proyecto para gate integrate
	AutoDecide      bool     // decisiones del Autor en GengiSWAP por política (si no, pregunta a una persona)
	MaxCycles       int
	MaxRetries      int // reintentos de agente ante una compuerta fallida (por defecto 2)
	Maturity        string
	Formatters      []bfcore.FormatterRule
	Sidecars        []string
	IgnoreGenerated []string
	// prepTimeout limita cada comando de la comprobación previa de prepare.
	// 0 usa el de la verificación real (ring.QATimeout). Solo lo cambian las pruebas.
	prepTimeout time.Duration
	// EnforceDistinct exige que ningún revisor sea de la familia del chef.
	EnforceDistinct bool
	Agents          map[string]Agent
	// Fallbacks: primer agente de respaldo por rol (compatibilidad).
	Fallbacks map[string]Agent
	// FallbackChains: cadena ordenada de agentes de respaldo por rol si el principal agota cuota o supera timeout.
	FallbackChains map[string][]Agent
	// NetworkAfter permite simular la espera entre reintentos de red. nil usa time.After.
	NetworkAfter func(time.Duration) <-chan time.Time
	// Ask hace una pregunta a una persona (aprobación del plan o decisiones del
	// Autor cuando no hay AutoDecide). nil = no hay persona disponible.
	Ask func(question string) (string, error)
	// OpenPR sube la rama del carril corto y abre un PR en borrador; nil usa
	// git push y gh pr create --draft.
	OpenPR func(dir, branch, base, title, body string) (string, error)
	Now    func() time.Time
	Log    io.Writer
}

// Result resume una ejecución.
type Result struct {
	Stage    string   `json:"stage"`
	WorkItem string   `json:"work_item"`
	Doc      string   `json:"doc,omitempty"`
	TaskDir  string   `json:"task_dir,omitempty"`
	Cycles   int      `json:"cycles"`
	Message  string   `json:"message"`
	Missing  []string `json:"missing,omitempty"`
	// PR es la URL del PR en borrador del carril corto.
	PR string `json:"pr,omitempty"`
	// ResumeStage es la etapa desde la que continuar tras una pausa.
	ResumeStage string `json:"resume_stage,omitempty"`
}

type run struct {
	o            Options
	res          Result
	autoSyncs    int
	mu           sync.Mutex // eventos desde revisores en paralelo y familias del chef
	chefFamilies map[string]bool
	freeAllowed  *bool // permiso de proveedores gratuitos del repo (se lee una vez)
	// answeredBy es el último agente que respondió en cada rol: la procedencia
	// de los informes de revisión.
	answeredBy map[string]Agent
	// waiting es el record que lee Resume, hasta que la corrida continúa (endWait).
	waiting     *Record
	waitingPath string
}

// freeProvidersAllowed lee una sola vez el permiso del repositorio destino
// (.blackfactory.json de HEAD); fallo cerrado.
func (r *run) freeProvidersAllowed() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.freeAllowed == nil {
		ok := FreeProvidersAllowed(r.o.Repo, "HEAD")
		r.freeAllowed = &ok
	}
	return *r.freeAllowed
}

// DefaultMaxRetries son los reintentos de agente por defecto ante una compuerta
// fallida (también el límite de correcciones de formato del banco de revisores).
const DefaultMaxRetries = 2

func (o *Options) defaults() error {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Log == nil {
		o.Log = io.Discard
	}
	if o.MaxRetries <= 0 {
		o.MaxRetries = DefaultMaxRetries
	}
	for _, p := range []*string{&o.FactoryRoot, &o.Repo, &o.Vault, &o.WorkDir} {
		if strings.TrimSpace(*p) == "" {
			return errors.New("faltan rutas obligatorias (factoría, repo, bóveda o directorio de trabajo)")
		}
		abs, err := filepath.Abs(*p)
		if err != nil {
			return err
		}
		*p = abs
	}
	if o.Project == "" {
		// Sin --project, la identidad es el nombre del repositorio: con un «default»
		// común, dos repositorios compartirían FTD, lecciones y zonas de riesgo.
		o.Project = ProjectFromRepo(o.Repo)
		o.derivedProject = true
	}
	if o.Telemetry == "" {
		o.Telemetry = DefaultTelemetry(o.FactoryRoot)
	} else {
		abs, err := filepath.Abs(o.Telemetry)
		if err != nil {
			return err
		}
		o.Telemetry = abs
	}
	for _, r := range RequiredRoles {
		if o.Agents[r] == nil {
			return fmt.Errorf("falta el agente del rol %s", r)
		}
	}
	if o.EnforceDistinct {
		return CheckDistinctFamilies(o.Agents)
	}
	return nil
}

func (r *run) logf(format string, a ...any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	fmt.Fprintf(r.o.Log, "[bf] "+format+"\n", a...)
}

// event añade un evento a la telemetría de la factoría (por etapa y por agente).
func (r *run) event(stage, actor, outcome string, d time.Duration, extra map[string]any) {
	ev := map[string]any{"ts": r.o.Now().Format(time.RFC3339), "project": r.o.Project, "work_item": filepath.Base(r.res.WorkItem), "stage": stage,
		"actor": actor, "outcome": outcome, "duration_ms": d.Milliseconds()}
	for k, v := range extra {
		ev[k] = v
	}
	appendEvent(r.o.Telemetry, ev)
}

func (r *run) fallbacksFor(role string) []Agent {
	if list := r.o.FallbackChains[role]; len(list) > 0 {
		return list
	}
	if fb := r.o.Fallbacks[role]; fb != nil {
		return []Agent{fb}
	}
	return nil
}

func (r *run) recordChefFamily(fam string) {
	if fam == "" || fam == FamilyMock {
		return
	}
	r.mu.Lock()
	if r.chefFamilies == nil {
		r.chefFamilies = map[string]bool{}
	}
	r.chefFamilies[fam] = true
	r.mu.Unlock()
}

func (r *run) chefFamiliesList() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.chefFamilies) == 0 {
		return nil
	}
	out := make([]string, 0, len(r.chefFamilies))
	for f := range r.chefFamilies {
		out = append(out, f)
	}
	sort.Strings(out)
	return out
}

func (r *run) chefFamiliesSnapshot() map[string]bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	cp := make(map[string]bool, len(r.chefFamilies))
	for f := range r.chefFamilies {
		cp[f] = true
	}
	return cp
}

// effectiveChefFamilies devuelve las familias que han construido código en la
// tarea; si el chef aún no ha editado nada, usa la familia del chef principal.
func (r *run) effectiveChefFamilies() map[string]bool {
	cp := r.chefFamiliesSnapshot()
	if len(cp) == 0 {
		if chef := r.o.Agents["chef"]; chef != nil && chef.Family() != "" && chef.Family() != FamilyMock {
			cp[chef.Family()] = true
		}
	}
	return cp
}

func sortedFamilyKeys(m map[string]bool) string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return strings.Join(ks, ", ")
}

// chefCandidateAllowed verifica que añadir cand a las familias constructoras de
// la tarea deje al menos un candidato revisor de otra familia en cada rol
// reviewer:*. Los gratuitos no cuentan, como en CheckFallbackViability.
func (r *run) chefCandidateAllowed(cand Agent) error {
	if !r.o.EnforceDistinct || cand == nil || cand.Family() == "" || cand.Family() == FamilyMock {
		return nil
	}
	fams := r.chefFamiliesSnapshot()
	fams[cand.Family()] = true
	var blocked []string
	for _, role := range RequiredRoles {
		if !strings.HasPrefix(role, "reviewer:") {
			continue
		}
		cands := append([]Agent{r.o.Agents[role]}, r.fallbacksFor(role)...)
		ok := false
		for _, rc := range cands {
			if rc != nil && !IsFreeAgent(rc) && (rc.Family() == FamilyMock || !fams[rc.Family()]) {
				ok = true
				break
			}
		}
		if !ok {
			blocked = append(blocked, role)
		}
	}
	if len(blocked) > 0 {
		sort.Strings(blocked)
		return fmt.Errorf("ningún revisor independiente disponible para %s frente a familias constructoras (%s)", strings.Join(blocked, ", "), sortedFamilyKeys(fams))
	}
	return nil
}

// worktreeFingerprint resume el estado actual de git del worktree para saber si
// un intento fallido o con timeout del chef dejó cambios reales en disco.
func worktreeFingerprint(worktree string) string {
	if strings.TrimSpace(worktree) == "" {
		return ""
	}
	head, err := exec.Command("git", "-C", worktree, "rev-parse", "HEAD").Output()
	if err != nil {
		return ""
	}
	status, err := exec.Command("git", "-C", worktree, "status", "--porcelain=v1", "-z", "--untracked-files=all").Output()
	if err != nil {
		return ""
	}
	diff, _ := exec.Command("git", "-C", worktree, "diff", "--binary", "HEAD").Output()
	h := sha256.New()
	h.Write(bytes.TrimSpace(head))
	h.Write([]byte{0})
	h.Write(status)
	h.Write([]byte{0})
	h.Write(diff)
	for _, e := range parseGitStatusZ(status) {
		if e.xy == "??" {
			if fi, lerr := os.Lstat(filepath.Join(worktree, filepath.FromSlash(e.path))); lerr == nil {
				fmt.Fprintf(h, "\x00%s:%d:%d", e.path, fi.Size(), fi.ModTime().UnixNano())
			}
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

func (r *run) agent(ctx context.Context, role string, req AgentRequest) (string, error) {
	return r.agentWithFree(ctx, role, req, nil)
}

// freeIntakeRequest es lo que recibe un candidato gratuito del intake en
// lugar de las carpetas y el prompt de los demás: su prompt propio y la skill
// que se copia como criterios.md en su carpeta aislada.
type freeIntakeRequest struct {
	prompt   string
	criteria string
}

// agentWithFree recorre la cadena del rol como agent. En intake, un candidato
// gratuito con free != nil recibe una carpeta aislada (copia de HEAD y
// criterios) como único directorio de trabajo, sin AddDirs y con free.prompt;
// si no se puede preparar, se descarta sin llamarlo. En reviewer:security y
// reviewer:quality, un candidato gratuito permitido recibe del mismo modo la
// carpeta y el prompt de req.freeReview (ver free_reviewer.go). Cualquier error
// de un gratuito que no sea una cancelación pasa al siguiente candidato; si no
// queda ninguno, se devuelve la cuota o el tiempo agotado de un no gratuito
// anterior y, si no lo hubo, el error del gratuito.
func (r *run) agentWithFree(ctx context.Context, role string, req AgentRequest, free *freeIntakeRequest) (string, error) {
	return r.agentChain(ctx, role, req, free, r.invokeWithNetworkRetry)
}

// agentCall invoca a un candidato de la cadena de un rol.
type agentCall func(ctx context.Context, role string, a Agent, req AgentRequest) (string, error)

// agentChain es agentWithFree con la invocación de cada candidato en call. Si
// call devuelve errIrisNotSeen, pasa al siguiente como con la cuota; si al final
// ninguno sirvió y alguno no pudo ver, el error es errIrisBlind.
func (r *run) agentChain(ctx context.Context, role string, req AgentRequest, free *freeIntakeRequest, call agentCall) (string, error) {
	req.Role = role
	candidates := append([]Agent{r.o.Agents[role]}, r.fallbacksFor(role)...)
	isReviewer := strings.HasPrefix(role, "reviewer:")
	usedChef := r.effectiveChefFamilies()

	var (
		lastOut            string
		lastErr            error
		prevName           string
		lastReason         string
		rotatedFromPrimary Agent
		freeOut            string
		freeErr            error    // último error de un gratuito
		failures           []string // por qué no sirvió cada candidato invocado
		blind              bool     // alguno no demostró que ve la captura
	)

	for i, cand := range candidates {
		if cand == nil {
			continue
		}
		// BCSX-R29: Revisor gratuito solo con permiso y firma humana
		isFree := IsFreeAgent(cand)
		if isFree {
			if why := r.freeAgentDenied(role, req.freeReview); why != "" {
				r.logf("%s: %s descartado: proveedor gratuito no permitido aquí (%s)", role, cand.Name(), why)
				continue
			}
		}
		if role == "chef" && i > 0 {
			if ferr := r.chefCandidateAllowed(cand); ferr != nil {
				r.logf("respaldo de chef (%s) descartado: %v", cand.Name(), ferr)
				continue
			}
		}
		if isReviewer && r.o.EnforceDistinct && cand.Family() != FamilyMock && usedChef[cand.Family()] {
			if i == 0 {
				rotatedFromPrimary = cand
				continue
			}
			r.logf("respaldo de %s (%s) descartado: comparte familia con el constructor (%s)", role, cand.Name(), cand.Family())
			continue
		}

		if rotatedFromPrimary != nil {
			r.logf("%s: %s comparte familia con el chef (%s); rota automáticamente a %s", role, rotatedFromPrimary.Name(), rotatedFromPrimary.Family(), cand.Name())
			rotatedFromPrimary = nil
		} else if lastErr != nil {
			r.logf("%s: %s en %s; uso el respaldo %s", role, lastReason, prevName, cand.Name())
		}

		var (
			out string
			err error
			// isolate prepara la carpeta aislada de un gratuito y llama a fn con
			// ella y con su prompt; nil si el candidato recibe lo de siempre. El
			// permiso ya se comprobó arriba: sin él no se copia nada.
			isolate func(fn func(dir, prompt string) error) error
		)
		switch {
		case isFree && isReviewer:
			isolate = func(fn func(dir, prompt string) error) error {
				return r.withFreeReviewerDir(ctx, *req.freeReview, fn)
			}
		case isFree && role == "intake" && free != nil:
			isolate = func(fn func(dir, prompt string) error) error {
				return withFreeIntakeDir(ctx, r.o.Repo, free.criteria, func(dir string) error { return fn(dir, free.prompt) })
			}
		}
		if isolate != nil {
			called := false
			dirErr := isolate(func(dir, prompt string) error {
				called = true
				freq := req
				freq.WorkDir, freq.AddDirs, freq.Prompt, freq.freeReview = dir, nil, prompt, nil
				out, err = call(ctx, role, cand, freq)
				return nil
			})
			if !called {
				if cerr := ctx.Err(); cerr != nil {
					return "", cerr
				}
				why := fmt.Errorf("no se pudo preparar su carpeta aislada: %w", dirErr)
				var private *freePrivacyError
				if errors.As(dirErr, &private) {
					why = fmt.Errorf("no se le envió nada: %w", private)
				}
				r.logf("%s: %s descartado: %v", role, cand.Name(), why)
				freeOut, freeErr = "", fmt.Errorf("%s (%s): %w", cand.Name(), role, why)
				continue
			}
			if dirErr != nil {
				r.logf("%s: aviso: %v", role, dirErr)
			}
		} else {
			out, err = call(ctx, role, cand, req)
		}
		isQuota := errors.Is(err, ErrQuota)
		isTimeout := errors.Is(err, ErrTimeout)
		notSeen := errors.Is(err, errIrisNotSeen)
		if err == nil {
			r.setAnsweredBy(role, cand)
			return out, nil
		}
		if isFree {
			if cerr := ctx.Err(); cerr != nil {
				return out, err
			}
			r.logf("%s: el proveedor gratuito %s falló (%v); paso al siguiente candidato", role, cand.Name(), err)
			freeOut, freeErr = out, err
			continue
		}
		if !isQuota && !isTimeout && !notSeen {
			return out, err
		}
		lastOut, lastErr = out, err
		prevName = cand.Name()
		switch {
		case notSeen:
			lastReason, blind = "prueba de que ve la captura no superada", true
		case isTimeout:
			lastReason = "tiempo límite agotado"
		default:
			lastReason = "cuota agotada"
		}
		failures = append(failures, prevName+": "+lastReason)
	}

	if blind {
		return "", fmt.Errorf("%w (%s; %s)", errIrisBlind, role, strings.Join(failures, "; "))
	}
	if lastErr != nil {
		return lastOut, lastErr
	}
	if freeErr != nil {
		return freeOut, freeErr
	}
	return "", fmt.Errorf("%s: ningún agente disponible fuera de las familias que construyeron el código (%s)", role, sortedFamilyKeys(usedChef))
}

// Los respaldos comparten la red. Cada intento conserva su telemetría y
// registra los cambios del chef antes de una posible espera.
func (r *run) invokeWithNetworkRetry(ctx context.Context, role string, a Agent, req AgentRequest) (string, error) {
	delays := [...]time.Duration{30 * time.Second, time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute}
	after := r.o.NetworkAfter
	if after == nil {
		after = time.After
	}
	for attempt := 0; ; attempt++ {
		var beforeFP string
		if role == "chef" {
			beforeFP = worktreeFingerprint(req.WorkDir)
		}
		out, err := r.invoke(ctx, role, a, req)
		retry := errors.Is(err, ErrNetwork) && !errors.Is(err, ErrQuota) && attempt < len(delays)
		if role == "chef" {
			// También en el último fallo de red (sin más reintentos): la
			// corrida queda en pausa y no debe conservar cambios fuera de alcance.
			if errors.Is(err, ErrTimeout) || errors.Is(err, ErrNetwork) {
				r.cleanOutOfScopeOnTimeout(req.WorkDir)
			}
			afterFP := worktreeFingerprint(req.WorkDir)
			if err == nil || (beforeFP != "" && afterFP != "" && beforeFP != afterFP) {
				r.recordChefFamily(a.Family())
				if strings.TrimSpace(r.res.WorkItem) != "" {
					_ = r.save()
				}
			}
		}
		if !retry {
			return out, err
		}
		delay := delays[attempt]
		r.logf("%s: red caída en %s; reintento %d de %d en %s", role, a.Name(), attempt+1, len(delays), delay)
		select {
		case <-ctx.Done():
		case <-after(delay):
		}
		// Si ambos canales estaban listos, prevalece la cancelación.
		if err := ctx.Err(); err != nil {
			return out, err
		}
	}
}

func (r *run) invoke(ctx context.Context, role string, a Agent, req AgentRequest) (string, error) {
	r.logf("%s → %s", role, a.Name())
	res, err := a.Run(ctx, req)
	outcome := "ok"
	switch {
	case errors.Is(err, ErrQuota):
		outcome = "quota"
	case errors.Is(err, ErrTimeout):
		outcome = "timeout"
	case errors.Is(err, ErrNetwork):
		outcome = "network"
	case err != nil:
		outcome = "error"
	}
	u := res.Usage
	extra := map[string]any{"role": role, "family": a.Family(), "model": u.Model,
		"tokens_in": u.Input, "tokens_out": u.Output, "tokens_cache_read": u.CacheRead, "tokens_cache_write": u.CacheWrite,
		"tokens_reasoning": u.Reasoning, "cost_usd": u.CostUSD, "prompt_bytes": len(req.Prompt)}
	if u.CostUSD == 0 {
		if est, ok := EstimateCostUSD(r.o.Pricing, u.Model, u); ok && est > 0 {
			extra["cost_estimated_usd"] = est
		}
	}
	for k, v := range req.Meta {
		extra[k] = v
	}
	if req.seen != nil && err == nil {
		extra["seen"] = req.seen(res.Output)
	}
	r.event(role, a.Name(), outcome, res.Duration, extra)
	return res.Output, err
}

// finish cierra la corrida (ver settle) y anota desde cuándo y por qué espera.
func (r *run) finish(err error) (Result, error) {
	res, ferr := r.settle(err)
	r.markStop(err)
	return res, ferr
}

// settle convierte los fallos de cuota, tiempo límite o red, y que ningún
// revisor pueda ver la captura, en pausas reanudables.
func (r *run) settle(err error) (Result, error) {
	var when string
	switch {
	case errors.Is(err, errIrisBlind):
		when = "cuando el revisor o uno de sus respaldos en models.json pueda abrir imágenes"
	case errors.Is(err, ErrQuota), errors.Is(err, ErrTimeout):
		when = "cuando se restablezca la cuota o quieras reintentar (o con un fallback en models.json)"
	case errors.Is(err, ErrNetwork):
		when = "cuando vuelva la red"
	default:
		// Cualquier otro error deja el registro como estaba: sigue siendo
		// reanudable. Se dice cómo, sin disfrazarlo de pausa por cuota o red.
		if r.res.TaskDir != "" && r.res.WorkItem != "" && !slices.Contains(Stages(), r.res.Stage) && !strings.Contains(err.Error(), "bf resume ") {
			hint := "se puede reanudar: bf resume " + r.recordPath()
			r.res.Message = hint
			err = fmt.Errorf("%w — %s", err, hint)
		}
		return r.res, err
	}
	if r.res.Stage != StagePaused {
		r.res.ResumeStage = r.res.Stage
	}
	r.res.Stage = StagePaused
	r.res.Message = err.Error() + " — " + when + ": bf resume " + r.recordPath()
	return r.res, r.save()
}

func (r *run) skill(rel string) string {
	return filepath.Join(r.o.FactoryRoot, filepath.FromSlash(rel))
}

// Run ejecuta la tubería completa para una petición nueva.
func Run(ctx context.Context, o Options) (_ Result, err error) {
	var r *run
	defer func() { r.closeTask() }()
	if err := o.defaults(); err != nil {
		return Result{}, err
	}
	if strings.TrimSpace(o.Request) == "" {
		return Result{}, errors.New("falta la petición")
	}
	if _, err := MigrateLegacyEvents(o.WorkDir, o.Telemetry, o.Project); err != nil {
		return Result{}, err
	}
	RegisterWorkdir(o.Telemetry, o.WorkDir)
	for _, d := range []string{"wi", "gengis/gengis_task", "worktrees"} {
		if err := os.MkdirAll(filepath.Join(o.WorkDir, filepath.FromSlash(d)), 0o755); err != nil {
			return Result{}, err
		}
	}
	r = &run{o: o}
	title := o.Title
	if title == "" {
		title = firstWords(o.Request, 8)
	}
	if o.derivedProject {
		r.logf("proyecto %q (deducido del repositorio; indícalo con --project para fijarlo)", o.Project)
	}
	baseCfg, err := bfcore.LoadProjectConfigFromGit(o.Repo, "HEAD")
	if err != nil {
		return r.res, fmt.Errorf("cargando .blackfactory.json: %w", err)
	}
	mergedCfg, err := bfcore.MergeProjectConfig(baseCfg, bfcore.ProjectConfig{
		Maturity:        o.Maturity,
		Formatters:      o.Formatters,
		Sidecars:        o.Sidecars,
		IgnoreGenerated: o.IgnoreGenerated,
	})
	if err != nil {
		return r.res, err
	}
	wi, err := intake.New(intake.NewOptions{Dir: filepath.Join(o.WorkDir, "wi"), Title: title, Request: o.Request, Source: "cli", Project: o.Project, Maturity: mergedCfg.Maturity, Now: o.Now()})
	if err != nil {
		return r.res, err
	}
	r.res.WorkItem, r.res.Stage = wi, StageIntake
	if err := r.save(); err != nil {
		return r.res, err
	}
	return r.finish(r.fromIntake(ctx))
}

// fromIntake tría el WorkItem y crea el documento del carril.
func (r *run) fromIntake(ctx context.Context) error {
	if stop, err := r.triage(ctx); err != nil || stop {
		if err == nil {
			err = r.save()
		}
		return err
	}
	if done, err := r.shortLane(ctx); err != nil || done {
		if err == nil {
			err = r.save()
		}
		return err
	}
	doc, err := specwriter.New(specwriter.NewOptions{WorkItemPath: r.res.WorkItem, Vault: r.o.Vault, Project: r.o.Project, Author: r.o.Author, Now: r.o.Now()})
	if err != nil {
		return err
	}
	r.res.Doc, r.res.Stage = doc, StageDocDraft
	if err := r.save(); err != nil {
		return err
	}
	return r.fromDoc(ctx)
}

// fromDoc redacta el documento y, en FTD, construye. Si al redactar el FTD
// aparecen decisiones de la persona, lo promueve a spec ASDD y se detiene ahí.
func (r *run) fromDoc(ctx context.Context) error {
	w, err := intake.Load(r.res.WorkItem)
	if err != nil {
		return err
	}
	if w.Lane == intake.LaneASDD {
		// Un WorkItem en ASDD con un FTD es una promoción cortada: se termina.
		if isFTD(r.res.Doc) {
			if err := r.promoteFTD(w); err != nil {
				return err
			}
		}
		return r.specForApproval(ctx)
	}
	// Al reanudar, un FTD que ya pasa su gate no se vuelve a redactar; uno con
	// decisiones del redactor ya anotadas, tampoco.
	if rep, err := specwriter.Gate(r.res.Doc, false); err != nil || len(ftdIssues(rep)) > 0 {
		if err := r.writeFTD(ctx); err != nil {
			return err
		}
	}
	if len(pendingDecisions(r.res.Doc)) > 0 {
		if err := r.promoteFTD(w); err != nil {
			return err
		}
		return r.specForApproval(ctx)
	}
	_, err = r.build(ctx, r.res.Doc)
	return err
}

func isFTD(path string) bool {
	raw, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	d, err := bfcore.ParseDocument(filepath.Base(path), string(raw))
	return err == nil && d.Meta.Type == specwriter.TypeFTD
}

// promoteFTD pasa el FTD actual a spec ASDD con las decisiones que dejó el
// redactor y sigue la corrida con la spec. Repetirla tras un corte la termina.
func (r *run) promoteFTD(w intake.WorkItem) error {
	decisions := pendingDecisions(r.res.Doc)
	if len(decisions) == 0 {
		// Una persona pudo editar el FTD tras el corte: el WorkItem ya las tiene.
		for _, d := range w.OpenDecisions {
			if _, _, ok := intake.ParseDecision(d); ok {
				decisions = append(decisions, d)
			}
		}
	}
	p, err := specwriter.PromotePending(specwriter.PromotePendingOptions{
		FTDPath: r.res.Doc, WorkItemPath: r.res.WorkItem, Decisions: decisions,
		Reason: "ni el pedido, ni el repositorio, ni la bóveda las responden", Now: r.o.Now()})
	if err != nil {
		return fmt.Errorf("promoción del FTD a ASDD: %w", err)
	}
	r.event("2_Spec_Writer", "spec", "promoted", 0, map[string]any{"doc": filepath.Base(p.Spec), "decisions": len(decisions)})
	r.logf("al redactar el FTD aparecieron %d decisión(es) para la persona: pasa a ASDD (%s)", len(decisions), p.Spec)
	r.res.Doc = p.Spec
	return r.save()
}

// specForApproval redacta la spec y detiene la corrida hasta que una persona
// la apruebe.
func (r *run) specForApproval(ctx context.Context) error {
	if err := r.writeSpec(ctx); err != nil {
		return err
	}
	raw, err := os.ReadFile(r.res.Doc)
	if err != nil {
		return err
	}
	r.res.Stage = StageSpecApproval
	// Las rutas pueden contener espacios o caracteres que interpreta el shell.
	quote := func(path string) string { return "'" + strings.ReplaceAll(path, "'", "'\\''") + "'" }
	approve := "2_Spec_Writer/spec approve " + quote(r.res.Doc) + " --by \"…\""
	if r.o.Repo != "" {
		approve += " --repo " + quote(r.o.Repo)
	}
	n := waitingDecisions(string(raw))
	decide := ""
	if n > 0 {
		decide = "resolver sus decisiones pendientes (2_Spec_Writer/spec decide " + quote(r.res.Doc) + "), "
	}
	r.res.Message = "spec ASDD redactada: una persona debe " + decide + "aprobarla (" + approve + ") y después ejecutar bf resume " + quote(r.recordPath())
	if n > 0 && isPromotedSpec(string(raw)) {
		r.res.Message += fmt.Sprintf(". Al redactar el FTD aparecieron decisiones para la persona: %d decisión(es) esperan respuesta en «Open decisions» antes de aprobar", n)
	}
	return r.save()
}

func firstWords(s string, n int) string {
	f := strings.Fields(s)
	if len(f) > n {
		f = f[:n]
	}
	t := strings.Join(f, " ")
	if t == "" {
		t = "Petición"
	}
	return t
}

// ---------------------------------------------------------------- 1_Intake

func issueLines[T fmt.Stringer](issues []T) string {
	var b strings.Builder
	for _, i := range issues {
		b.WriteString("- " + i.String() + "\n")
	}
	return b.String()
}

// ---------------------------------------------------------------- 2_Spec_Writer

// ---------------------------------------------------------------- 3_Builder + GengiSWAP

// irisPrecheckError detiene build antes de crear la tarea: el documento
// declara en covers_paths archivos de interfaz concretos que ninguna pantalla
// ni ninguna exención de no_screen del .blackfactory.json de HEAD cubre.
type irisPrecheckError struct {
	Files  []string
	Record string
}

func (e *irisPrecheckError) Error() string {
	return "IRIS: interfaz sin pantalla declarada: " + bfcore.RedactAllG4(strings.Join(e.Files, ", ")) +
		" (declara su pantalla en el bloque iris del .blackfactory.json de la rama base y reanuda: bf resume " + e.Record + ")"
}

// irisCoverIsConcrete indica si p (de covers_paths) es una ruta concreta de
// archivo: sin comodines, sin barra final y que no sea un directorio en HEAD
// del repositorio ni en su árbol de trabajo.
func irisCoverIsConcrete(repo, p string) bool {
	raw := strings.ReplaceAll(strings.TrimSpace(p), `\`, "/")
	norm := bfcore.NormalizeCoverPath(raw)
	if norm == "" || strings.HasSuffix(raw, "/") || strings.ContainsAny(norm, "*?[") {
		return false
	}
	if t, err := gitOutput(repo, "cat-file", "-t", "HEAD:"+norm); err == nil && strings.TrimSpace(t) == "tree" {
		return false
	}
	if fi, err := os.Stat(filepath.Join(repo, filepath.FromSlash(norm))); err == nil && fi.IsDir() {
		return false
	}
	return true
}

// irisBuildPrecheck es el bloqueo previo de IRIS al inicio de build, antes de
// builder.Task: con el bloque iris del .blackfactory.json de HEAD, las rutas
// concretas de covers_paths del documento pasan por IrisRequired y, si alguna
// es interfaz sin pantalla, devuelve *irisPrecheckError sin tocar la etapa (así
// bf resume repite la comprobación). Los patrones y directorios solo se anotan.
func (r *run) irisBuildPrecheck(doc string) error {
	cfg, err := bfcore.LoadProjectConfigFromGit(r.o.Repo, "HEAD")
	if err != nil {
		return fmt.Errorf("cargando .blackfactory.json: %w", err)
	}
	if cfg.Iris == nil {
		return nil
	}
	raw, err := os.ReadFile(doc)
	if err != nil {
		return fmt.Errorf("IRIS: no se puede leer el documento: %w", err)
	}
	d, err := bfcore.ParseDocument(filepath.Base(doc), string(raw))
	if err != nil {
		return fmt.Errorf("IRIS: %w", err)
	}
	var concrete []string
	for _, p := range d.Meta.CoversPaths {
		if irisCoverIsConcrete(r.o.Repo, p) {
			concrete = append(concrete, bfcore.NormalizeCoverPath(p))
			continue
		}
		r.logf("IRIS: «%s» de covers_paths es un patrón o un directorio: la comprobación previa no lo evalúa (se comprueban los archivos cambiados tras construir)", p)
	}
	if len(concrete) == 0 {
		return nil
	}
	_, unscreened, _ := reviewers.IrisRequired(cfg, concrete)
	if len(unscreened) == 0 {
		return nil
	}
	e := &irisPrecheckError{Files: unscreened, Record: r.recordPath()}
	r.logf("%s", e.Error())
	return e
}

func (r *run) build(ctx context.Context, doc string) (Result, error) {
	if err := r.irisBuildPrecheck(doc); err != nil {
		return r.res, err
	}
	res, err := builder.Task(builder.TaskOptions{
		DocPath:         doc,
		Repo:            r.o.Repo,
		TasksRoot:       filepath.Join(r.o.WorkDir, "gengis", "gengis_task"),
		WorktreeRoot:    filepath.Join(r.o.WorkDir, "worktrees"),
		Maturity:        r.o.Maturity,
		Formatters:      r.o.Formatters,
		Sidecars:        r.o.Sidecars,
		IgnoreGenerated: r.o.IgnoreGenerated,
		Now:             r.o.Now(),
	})
	if err != nil {
		return r.res, err
	}
	r.res.TaskDir, r.res.Stage = res.TaskDir, StageBuilding
	if err := r.save(); err != nil {
		return r.res, err
	}
	if err := r.prepare(ctx, res.TaskDir, res.Worktree); err != nil {
		return r.res, err
	}
	if err := r.plan(ctx); err != nil {
		return r.res, err
	}
	return r.afterPlan(ctx)
}

func (r *run) gengisCfg(in string) ring.CLIConfig {
	return ring.CLIConfig{GengisRoot: filepath.Join(r.o.WorkDir, "gengis"), TaskDir: r.res.TaskDir, Now: r.o.Now, In: strings.NewReader(in), Out: r.o.Log}
}

func (r *run) plan(ctx context.Context) error {
	answer := "s\nbf: plan aprobado por política (AutoDecide)\n"
	if !r.o.AutoDecide {
		if r.o.Ask == nil {
			return errors.New("aprobar el plan de GengiSWAP requiere una persona (o --auto-decide)")
		}
		a, err := r.o.Ask("¿Aprobar el plan de GengiSWAP de " + filepath.Base(r.res.TaskDir) + "? (revisa " + filepath.Join(r.res.TaskDir, "chunks") + ") [s/N]")
		if err != nil {
			return err
		}
		answer = a + "\nbf: decisión de la persona\n"
	}
	if err := ring.PlanTask(ctx, r.gengisCfg(answer)); err != nil {
		return fmt.Errorf("gengis plan: %w", err)
	}
	st, err := loadState(r.res.TaskDir)
	if err != nil {
		return err
	}
	if !st.PlanApproved {
		return errors.New("el plan de GengiSWAP no se aprobó")
	}
	return nil
}

func loadState(taskDir string) (ring.State, error) {
	var st ring.State
	raw, err := os.ReadFile(filepath.Join(taskDir, ".ring", "state.json"))
	if err != nil {
		return st, err
	}
	return st, json.Unmarshal(raw, &st)
}

// ringLoop lleva cada chunk pendiente: el Chef edita, gengis check verifica y
// el Autor (persona o política) decide.
func (r *run) ringLoop(ctx context.Context) error {
	man, err := readManifest(r.res.TaskDir)
	if err != nil {
		return err
	}
	for guard := 0; guard < 200; guard++ {
		st, err := loadState(r.res.TaskDir)
		if err != nil {
			return err
		}
		switch {
		case st.Status == "DONE":
			return nil
		case st.Status == "ABORTED":
			r.res.Stage, r.res.Message = StageAborted, "GengiSWAP abortó la tarea"
			if st.Index >= 0 && st.Index < len(st.Chunks) {
				attempts := st.Chunks[st.Index].Attempts
				if n := len(attempts); n > 0 {
					if v := attempts[n-1].Verdict; v != nil && (strings.HasPrefix(v.Comment, repeatedFailurePrefix) ||
						strings.HasPrefix(v.Comment, notExecutablePrefix)) {
						r.res.Message += ": " + v.Comment
					}
				}
			}
			return errStop
		case st.Index >= len(st.Chunks):
			return nil
		}
		c := st.Chunks[st.Index]
		pending := false // QA ya registrado, falta la decisión del Autor (reanudación)
		if n := len(c.Attempts); n > 0 && c.Attempts[n-1].QADone && c.Attempts[n-1].Verdict == nil {
			pending = true
		}
		var beforeFP, cleanOut string
		if !pending {
			if r.o.AutoDecide {
				beforeFP = worktreeFingerprint(man.Worktree)
			}
			chefOut, err := r.chefWithOutput(ctx, man, c)
			if err != nil {
				return err
			}
			r.autoFormat(ctx, man, st.Scope, c.Scope)
			cfg := r.gengisCfg("")
			cleanOut = bfcore.RedactAllG4(strings.TrimSpace(chefOut))
			cfg.ChefOutput = cleanOut
			r.checksStart(checksChunk, len(c.VerifyCommands)+len(c.RedChecks))
			if err := ring.CheckChunk(ctx, cfg); err != nil {
				return fmt.Errorf("gengis check: %w", err)
			}
		}
		st, err = loadState(r.res.TaskDir)
		if err != nil {
			return err
		}
		cc := st.Chunks[st.Index]
		att := cc.Attempts[len(cc.Attempts)-1]
		if !pending { // un intento ya comprobado antes de reanudar no se cuenta otra vez
			r.checksDone(checksChunk, append(timedEvidence(att.Evidence, false), timedEvidence(att.RedEvidence, true)...),
				map[string]any{"chunk": cc.ID, "attempt": att.N})
		}
		if r.o.AutoDecide && !att.QAPassed && beforeFP != "" && chefNeedsClarification(cleanOut) &&
			worktreeFingerprint(man.Worktree) == beforeFP {
			// Dejar listo el siguiente intento para bf resume, sin iniciarlo aquí.
			if att.N < st.MaxRetries {
				const retry = "RETRY_CHUNK\nn\nbf: chef declaró bloqueo o pregunta; pausa para el Autor\n"
				if err := r.applyChunkDecision(ctx, cc.ID, att.QAPassed, retry); err != nil {
					return err
				}
			}
			r.res.Stage = StageAclarar
			r.res.Message = fmt.Sprintf("chef bloqueado o con pregunta en %s: %s", cc.ID, oneLineNotes(cleanOut))
			return errStop
		}
		answer, err := r.decide(cc, att, st.MaxRetries)
		if err != nil {
			return err
		}
		if err := r.applyChunkDecision(ctx, cc.ID, att.QAPassed, answer); err != nil && !errors.Is(err, ring.ErrAborted) {
			return err
		}
	}
	return errors.New("demasiadas iteraciones en el anillo")
}

func chefNeedsClarification(cleanOut string) bool {
	if strings.HasSuffix(cleanOut, "?") {
		return true
	}
	lower := strings.ToLower(cleanOut)
	for _, marker := range []string{
		"contradicción", "contradice", "autorización", "bloqueo", "bloqueado",
		"me detengo", "detengo y pregunto", "necesito confirmar", "stop and ask", "aclaración",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

func (r *run) applyChunkDecision(ctx context.Context, id string, qaPassed bool, answer string) error {
	decision, _, _ := strings.Cut(answer, "\n")
	r.event("GengiSWAP", "autor", decision, 0, map[string]any{"chunk": id, "qa_passed": qaPassed})
	if err := ring.DecideChunk(ctx, r.gengisCfg(answer), ring.DecideOptions{AutoDecide: r.o.AutoDecide}); err != nil {
		return fmt.Errorf("gengis decide: %w", err)
	}
	return nil
}

// decide devuelve la entrada para gengis decide: la decisión del Autor.
func (r *run) decide(c ring.Chunk, att ring.Attempt, maxRetries int) (string, error) {
	if !r.o.AutoDecide {
		if r.o.Ask == nil {
			return "", errors.New("las decisiones del Autor en GengiSWAP requieren una persona (o --auto-decide)")
		}
		allowed := []string{"RETRY_CHUNK", "ABORT"}
		if att.QAPassed && len(att.ScopeViolations) == 0 {
			allowed = append([]string{"GO_NEXT"}, allowed...)
		}
		for try := 0; try < 3; try++ {
			a, err := r.o.Ask(fmt.Sprintf("Chunk %s intento %d — QA %v (%s). Decisión [%s]", c.ID, att.N, att.QAPassed, oneLineNotes(att.QANotes), strings.Join(allowed, " | ")))
			if err != nil {
				return "", err
			}
			a = strings.ToUpper(strings.TrimSpace(a))
			for _, ok := range allowed {
				if a == ok {
					if a == "RETRY_CHUNK" {
						return "RETRY_CHUNK\nn\nbf: decisión de la persona\n", nil
					}
					return a + "\nbf: decisión de la persona\n", nil
				}
			}
		}
		return "", errors.New("decisión del Autor no válida tras 3 intentos")
	}
	// Política determinista (opt-in).
	if att.QAPassed && len(att.ScopeViolations) == 0 {
		return "GO_NEXT\nbf: QA PASS sin violaciones de alcance (política)\n", nil
	}
	if note := notExecutableNote(att); note != "" {
		return "ABORT\n" + note + "\n", nil
	}
	if att.N >= maxRetries {
		return "ABORT\nbf: reintentos agotados (política)\n", nil
	}
	if note := repeatedFailureNote(c, att); note != "" {
		return "ABORT\n" + note + "\n", nil
	}
	return "RETRY_CHUNK\nn\nbf: QA FAIL (" + oneLineNotes(att.QANotes) + "); reintento por política\n", nil
}

func oneLineNotes(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > 300 {
		s = s[:300] + "…"
	}
	return s
}

var errStop = errors.New("parada controlada")

func readManifest(taskDir string) (builder.Manifest, error) {
	var man builder.Manifest
	raw, err := os.ReadFile(filepath.Join(taskDir, "build.json"))
	if err != nil {
		return man, err
	}
	return man, json.Unmarshal(raw, &man)
}

// ---------------------------------------------------------------- 4 → 6

func (r *run) afterPlan(ctx context.Context) (Result, error) {
	for {
		if err := r.ringLoop(ctx); err != nil {
			if errors.Is(err, errStop) {
				return r.res, r.save()
			}
			return r.res, err
		}
		if _, err := builder.Evidence(r.res.TaskDir); err != nil {
			return r.res, fmt.Errorf("build evidence: %w", err)
		}
		// Todas las verificaciones deben cumplirse sobre el HEAD final (un chunk
		// pudo verificar un estado intermedio): se comprueba antes de gastar revisores.
		planned, _ := builder.VerifyCommands(r.res.TaskDir) // solo para el aviso: Reverify da el error
		r.checksStart(checksReverify, distinctCommands(planned))
		start := r.o.Now()
		rv, outputs, err := builder.Reverify(r.res.TaskDir, start)
		if err != nil {
			return r.res, fmt.Errorf("build reverify: %w", err)
		}
		elapsed := r.o.Now().Sub(start)
		r.checksDone(checksReverify, timedResults(rv.Results), nil)
		r.event("3_Builder", "reverify", fmt.Sprintf("passed=%v", rv.Passed), elapsed, nil)
		if !rv.Passed {
			var bad []string
			for i, c := range rv.Results {
				if c.ExitCode != 0 {
					bad = append(bad, fmt.Sprintf("%s: `%s` → %d %s", c.Chunk, c.Command, c.ExitCode, oneLineNotes(outputs[i])))
				}
			}
			r.res.Stage, r.res.Missing = StageIncomplete, bad
			r.res.Message = "una verificación de la tarea ya no se cumple sobre el HEAD final (¿un chunk verificaba un estado intermedio?)"
			return r.res, r.save()
		}
		// BCSX-R27: Capturas de IRIS del commit revisado
		// IRIS: las pantallas que exige el cambio se capturan sobre el HEAD final
		// antes de gastar revisores (y de nuevo tras cada REWORK, con el commit
		// nuevo). Sin pantalla declarada o con un fallo, la tarea queda incompleta
		// sin llamar a ningún revisor.
		if err := r.irisCapture(ctx, r.res.TaskDir); err != nil {
			if ctx.Err() != nil {
				return r.res, err
			}
			r.res.Stage, r.res.Message, r.res.Missing = StageIncomplete, irisFailureMessage(err), irisFailureMissing(err)
			r.logf("%s", r.res.Message)
			return r.res, r.save()
		}
		d, err := r.reviewAndDecide(ctx)
		if err != nil {
			return r.res, err
		}
		r.res.Cycles = d.Cycle
		switch d.Verdict {
		case approver.VerdictApprove:
			return r.gate(ctx)
		case approver.VerdictRework:
			id, err := builder.Rework(r.res.TaskDir, r.o.Now())
			if err != nil {
				return r.res, fmt.Errorf("build rework: %w", err)
			}
			r.logf("REWORK: chunk %s dentro del anillo", id)
			continue
		case approver.VerdictIncomplete:
			r.res.Stage, r.res.Message, r.res.Missing = StageIncomplete, "la construcción no está completa", d.Missing
		default:
			r.res.Stage, r.res.Message = StageEscalated, "5_Cycle_Approver escaló la tarea: decide una persona ("+d.Reason+")"
		}
		return r.res, r.save()
	}
}

func (r *run) reviewAndDecide(ctx context.Context) (approver.Decision, error) {
	start := r.o.Now()
	p, err := reviewers.Packet(r.res.TaskDir, r.o.Vault, start)
	if err != nil {
		return approver.Decision{}, fmt.Errorf("review packet: %w", err)
	}
	r.event("4_Revisores", "packet", fmt.Sprintf("tier-%d", p.Tier), r.o.Now().Sub(start), map[string]any{"required": p.Required})
	// Un informe del mismo paquete con el worktree sin cambios sigue valiendo
	// (p. ej., tras reanudar por un review submit agotado, cuota o red): solo
	// se lanzan los revisores que faltan.
	toRun := p.Required
	if st, err := reviewers.GetStatus(r.res.TaskDir); err == nil && st.Current {
		var reused []string
		for _, role := range p.Required {
			if !slices.Contains(st.Missing, role) {
				reused = append(reused, role)
			}
		}
		if len(reused) > 0 {
			r.logf("revisión: se reutilizan los informes vigentes de %s (paquete %s)", strings.Join(reused, ", "), p.ID)
		}
		toRun = st.Missing
		if len(reused) > 0 {
			r.event("4_Revisores", "reuse", "ok", 0, map[string]any{"reused": reused, "missing": toRun})
		}
	}
	if p.IrisCommit != "" {
		if err := irisCleanControls(r.res.TaskDir); err != nil {
			return approver.Decision{}, fmt.Errorf("IRIS: imágenes de control: %w", err)
		}
	}
	var wg sync.WaitGroup
	errs := make([]error, len(toRun))
	for i, role := range toRun {
		wg.Add(1)
		go func(i int, role string) {
			defer wg.Done()
			errs[i] = r.reviewer(ctx, p, role)
		}(i, role)
	}
	wg.Wait()
	// Que ningún revisor pueda ver la captura manda sobre los demás fallos, que
	// se anotan: es la pausa que debe leer la persona.
	if i := slices.IndexFunc(errs, func(e error) bool { return errors.Is(e, errIrisBlind) }); i >= 0 {
		for j, e := range errs {
			if e != nil && j != i {
				r.logf("reviewer:%s: %v", toRun[j], e)
			}
		}
		return approver.Decision{}, errs[i]
	}
	for _, e := range errs {
		if e != nil {
			return approver.Decision{}, e
		}
	}
	d, err := approver.Decide(r.res.TaskDir, r.o.MaxCycles, r.o.Now())
	if err != nil {
		return d, fmt.Errorf("cycle decide: %w", err)
	}
	r.event("5_Cycle_Approver", "cycle", d.Verdict, 0, map[string]any{"cycle": d.Cycle, "blocking": len(d.Blocking), "notes": len(d.Notes)})
	r.logf("ciclo %d: %s (%s)", d.Cycle, d.Verdict, d.Reason)
	return d, nil
}

// reviewer lanza un revisor sin contexto previo: solo su prompt, el formato y
// el paquete. Su respuesta se entrega literal; si el formato no es válido, el
// mismo revisor la corrige. Con capturas exigidas por IRIS, ui y ux reciben las
// imágenes y deben demostrar que las ven (readOnlySeeing).
func (r *run) reviewer(ctx context.Context, p reviewers.PacketInfo, role string) error {
	man, err := readManifest(r.res.TaskDir)
	if err != nil {
		return err
	}
	prompt := reviewerPrompt(reviewerPromptInput{
		Role:       role,
		RoleFile:   r.skill("4_Revisores/reviewers/" + role + ".md"),
		FormatFile: r.skill("4_Revisores/reviewers/_formato.md"),
		PacketID:   p.ID,
		PacketFile: filepath.Join(r.res.TaskDir, "review", "packet.md"),
		Vault:      r.o.Vault,
		LangPacks:  langPacks(r.o.FactoryRoot, p.ChangedFiles),
	})
	if len(p.Chunks) > 0 {
		return r.chunkedReviewer(ctx, p, role, man.Worktree, prompt)
	}
	feedback, freeFeedback := "", ""
	for attempt := 0; ; attempt++ {
		out, err := r.askReviewer(ctx, role, man.Worktree, prompt+r.lessons("reviewer")+feedback, irisSeesCapture(p, role),
			freeReviewRequest{packet: p, role: role, feedback: freeFeedback})
		if err != nil {
			return err
		}
		from := r.provenance(role)
		file := filepath.Join(r.res.TaskDir, "review", role+"_respuesta.md")
		if err := os.WriteFile(file, []byte(strings.TrimSpace(out)+"\n"), 0o644); err != nil {
			return err
		}
		if _, err := reviewers.SubmitFrom(r.res.TaskDir, p.ID, role, file, from, r.o.Now()); err != nil {
			if attempt >= r.o.MaxRetries {
				return fmt.Errorf("review submit (%s): %w", role, err)
			}
			feedback = retryFeedback(err, out)
			freeFeedback = freeReviewFeedback(from, feedback)
			continue
		}
		return nil
	}
}

// askReviewer hace una pregunta a un revisor con el contexto de lectura de la
// tarea; con visual, además con las imágenes de IRIS y la prueba de que las ve.
// Un candidato gratuito recibe free en lugar de ese contexto y de prompt.
func (r *run) askReviewer(ctx context.Context, role, worktree, prompt string, visual bool, free freeReviewRequest) (string, error) {
	dirs := []string{worktree, r.res.TaskDir, r.o.Vault, r.o.FactoryRoot, filepath.Dir(r.res.Doc)}
	// BCSX-R28: Los revisores de interfaz ven la captura
	if visual {
		return r.readOnlySeeing(ctx, "reviewer:"+role, dirs, prompt, free.packet)
	}
	return r.readOnlyRequest(ctx, "reviewer:"+role, AgentRequest{AddDirs: dirs, Prompt: prompt, freeReview: &free}, nil)
}

// chunkedReviewer revisa un diff grande por trozos (BCSX-R25): una pasada del
// mismo revisor por cada review/packet-NN.md, cada respuesta validada (y
// corregida por el revisor si hace falta) y todas fundidas en un solo informe
// con reviewers.MergeChunkReports antes de entregarlo. Las imágenes de IRIS y
// la prueba de que se ven van solo en la primera pasada. Si un revisor gratuito
// hizo alguna pasada, el informe fundido es de un revisor gratuito.
func (r *run) chunkedReviewer(ctx context.Context, p reviewers.PacketInfo, role, worktree, prompt string) error {
	var parts []string
	var from reviewers.Provenance
	for i, chunk := range p.Chunks {
		chunkPrompt := prompt + reviewerChunkPrompt(i+1, len(p.Chunks), filepath.Join(r.res.TaskDir, "review", chunk))
		visual := irisSeesCapture(p, role) && i == 0
		if visual {
			chunkPrompt += irisFirstChunkNote
		} else if irisSeesCapture(p, role) {
			chunkPrompt += irisOtherChunksNote
		}
		feedback, freeFeedback := "", ""
		for attempt := 0; ; attempt++ {
			out, err := r.askReviewer(ctx, role, worktree, chunkPrompt+r.lessons("reviewer")+feedback, visual,
				freeReviewRequest{packet: p, role: role, chunk: i + 1, feedback: freeFeedback})
			if err != nil {
				return err
			}
			passFrom := r.provenance(role)
			out = strings.TrimSpace(out)
			if _, _, _, err := reviewers.ValidateReport(p, out); err != nil {
				if attempt >= r.o.MaxRetries {
					return fmt.Errorf("review submit (%s, trozo %d): %w", role, i+1, err)
				}
				feedback = retryFeedback(err, out)
				freeFeedback = freeReviewFeedback(passFrom, feedback)
				continue
			}
			if !from.Free {
				from = passFrom
			}
			parts = append(parts, out)
			break
		}
	}
	merged, err := reviewers.MergeChunkReports(parts)
	if err != nil {
		return err
	}
	file := filepath.Join(r.res.TaskDir, "review", role+"_respuesta.md")
	if err := os.WriteFile(file, []byte(merged), 0o644); err != nil {
		return err
	}
	if _, err := reviewers.SubmitFrom(r.res.TaskDir, p.ID, role, file, from, r.o.Now()); err != nil {
		return fmt.Errorf("review submit (%s, informe fundido): %w", role, err)
	}
	return nil
}

// reviewerPromptInput reúne las rutas con las que se arma el prompt de un
// revisor: en producción salen de la factoría y de la tarea; el banco de
// revisores (bf banco) las apunta a sus copias temporales.
type reviewerPromptInput struct {
	Role       string   // security, quality, ui, ux…
	RoleFile   string   // instrucciones del rol (<rol>.md)
	FormatFile string   // _formato.md
	PacketID   string   // ID del paquete de revisión
	PacketFile string   // review/packet.md
	Vault      string   // bóveda de 0_Brain
	LangPacks  []string // checklists de lenguaje (solo se citan a quality y security)
}

// reviewerPrompt arma el texto que recibe un revisor (antes de las lecciones y
// de la nota de datos). Lo usan (*run).reviewer y, por trozos,
// (*run).chunkedReviewer; su salida no debe cambiar ni un byte.
func reviewerPrompt(in reviewerPromptInput) string {
	prompt := fmt.Sprintf(`Lee y sigue exactamente estas instrucciones de revisor:
1. Tu rol: %s
2. Formato obligatorio de tu respuesta: %s
3. Paquete de revisión (ID %s): %s
4. Bóveda de 0_Brain: %s
Puedes leer los archivos que cita el paquete (documento aprobado y worktree). No modifiques nada.
Tu respuesta final debe ser ÚNICAMENTE el informe, en el formato de _formato.md, sin texto antes ni después.`,
		in.RoleFile, in.FormatFile, in.PacketID, in.PacketFile, in.Vault)
	if in.Role == "quality" || in.Role == "security" {
		for i, pack := range in.LangPacks {
			prompt += fmt.Sprintf("\n%d. Checklist del lenguaje del diff (aplica la sección de tu rol): %s", 5+i, pack)
		}
	}
	return prompt
}

// reviewerChunkPrompt es lo que se añade al prompt del revisor en la pasada
// del trozo n de total (chunkFile: review/packet-NN.md).
func reviewerChunkPrompt(n, total int, chunkFile string) string {
	return fmt.Sprintf("\n\nEl diff es grande y se revisa por trozos. En esta pasada revisa SOLO el trozo %d de %d: %s (el resto lo revisan otras pasadas; si este trozo no tiene hallazgos, responde LGTM).",
		n, total, chunkFile)
}

// langExt asocia extensiones con su checklist en 4_Revisores/reviewers/lang/.
var langExt = map[string]string{".go": "go", ".py": "python", ".ts": "typescript", ".tsx": "typescript", ".js": "typescript", ".rs": "rust"}

// langPacks devuelve los checklists de lenguaje existentes para los archivos cambiados.
func langPacks(root string, files []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, f := range files {
		lang, ok := langExt[strings.ToLower(filepath.Ext(f))]
		if !ok || seen[lang] {
			continue
		}
		seen[lang] = true
		if p := filepath.Join(root, "4_Revisores", "reviewers", "lang", lang+".md"); fileExists(p) {
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out
}

func (r *run) gate(ctx context.Context) (Result, error) {
	start := r.o.Now()
	g, err := riskgate.Check(r.res.TaskDir, nil, start)
	if err != nil {
		return r.res, fmt.Errorf("gate check: %w", err)
	}
	r.event("6_Filtro_de_Riesgo", "gate", g.Route, r.o.Now().Sub(start), map[string]any{
		"reasons": g.Reasons, "soft_notes": g.SoftNotes, "level": g.Level,
	})
	if g.Route == riskgate.RouteHITL {
		return r.stopForHITL(g.Reasons)
	}
	return r.integrate(ctx)
}

func (r *run) stopForHITL(reasons []string) (Result, error) {
	r.res.Stage = StageHITL
	approve := "6_Filtro_de_Riesgo/gate approve " + r.res.TaskDir + ` --by "…"`
	record := r.recordPath()
	r.res.Message = "revisión humana obligatoria: " + strings.Join(reasons, "; ") + ". Una persona ejecuta " + approve +
		" en su terminal y después bf resume " + record + " — o en un solo paso: " + approve + " --resume"
	if err := r.save(); err != nil {
		return r.res, err
	}
	dir := filepath.Join(r.res.TaskDir, "gate")
	err := os.MkdirAll(dir, 0o755)
	if err == nil {
		err = os.WriteFile(filepath.Join(dir, "run_record"), []byte(record+"\n"), 0o644)
	}
	if err != nil {
		r.res.Message += fmt.Sprintf(" (aviso: no se pudo escribir gate/run_record: %v; usa bf resume %s tras aprobar)", err, record)
	}
	return r.res, nil
}

func (r *run) integrate(ctx context.Context) (Result, error) {
	if r.o.Target == "" {
		r.res.Stage, r.res.Message = StageReady, "vía rápida: lista para gate integrate (indica --target y --test para integrar)"
		return r.res, r.save()
	}
	planned, _ := builder.VerifyCommands(r.res.TaskDir) // solo para el aviso: Integrate da el error
	for _, t := range r.o.Tests {
		if strings.TrimSpace(t) != "" {
			planned = append(planned, builder.CheckResult{Command: t})
		}
	}
	r.checksStart(checksIntegrate, distinctCommands(planned))
	start := r.o.Now()
	in, err := riskgate.Integrate(r.res.TaskDir, riskgate.IntegrateOptions{Target: r.o.Target, Tests: r.o.Tests, Apply: true, Now: start})
	elapsed := r.o.Now().Sub(start)
	r.checksDone(checksIntegrate, timedResults(in.Checks), nil)
	r.event("6_Filtro_de_Riesgo", "integrate", fmt.Sprintf("applied=%v", in.Applied), elapsed, map[string]any{"actions": in.Actions})
	switch {
	case in.Applied:
		r.res.Stage, r.res.Message = StageIntegrated, fmt.Sprintf("%s avanzó a %s", r.o.Target, in.MergeCommit)
	case err != nil && !errors.Is(err, riskgate.ErrNotCleared):
		return r.res, fmt.Errorf("gate integrate: %w", err)
	default:
		r.res.Stage, r.res.Message = StageNeedsAction, "gate integrate requiere acción: "+strings.Join(in.Actions, "; ")
		merged, err := r.autoSync(ctx, in)
		if err != nil {
			return r.res, err
		}
		if merged {
			r.res.Stage, r.res.Message = StageBuilding, ""
			if err := r.save(); err != nil {
				return r.res, err
			}
			return r.afterPlan(ctx)
		}
	}
	return r.res, r.save()
}

func (r *run) autoSync(ctx context.Context, in riskgate.Integration) (bool, error) {
	if r.autoSyncs > 0 || in.Conflict != "" || len(in.Overlap) == 0 || !in.ChecksPassed {
		return false, nil
	}
	man, err := readManifest(r.res.TaskDir)
	if err != nil {
		return false, err
	}
	r.autoSyncs++
	start := time.Now()
	out, err := exec.CommandContext(ctx, "git", "-C", man.Worktree, "merge", "--no-ff", "--no-edit", "--", r.o.Target).CombinedOutput()
	if err != nil {
		detail := strings.TrimSpace(string(out))
		if detail == "" {
			detail = err.Error()
		}
		r.res.Message += fmt.Sprintf("; sincronizacion automatica con %s fallo: %s", r.o.Target, detail)
		// Hay que limpiar la fusión incluso si se canceló el contexto.
		if abortOut, abortErr := exec.Command("git", "-C", man.Worktree, "merge", "--abort").CombinedOutput(); abortErr != nil {
			r.res.Message += fmt.Sprintf("; git merge --abort: %v: %s", abortErr, strings.TrimSpace(string(abortOut)))
		}
		r.event("6_Filtro_de_Riesgo", "auto-sync", "failed", time.Since(start), map[string]any{"overlap": in.Overlap})
		return false, nil
	}
	r.logf("sincronizacion automatica: %s fusionado en la rama de la tarea; se repiten verificacion, revision y gate", r.o.Target)
	r.event("6_Filtro_de_Riesgo", "auto-sync", "merged", time.Since(start), map[string]any{"overlap": in.Overlap})
	return true, nil
}

// ---------------------------------------------------------------- registro y reanudación

// Record es el registro de una ejecución (WorkDir/runs/<WI>.json), para bf resume.
type Record struct {
	Result
	Project         string                 `json:"project"`
	Maturity        string                 `json:"maturity,omitempty"`
	Formatters      []bfcore.FormatterRule `json:"formatters,omitempty"`
	Sidecars        []string               `json:"sidecars,omitempty"`
	IgnoreGenerated []string               `json:"ignore_generated,omitempty"`
	ChefFamilies    []string               `json:"chef_families,omitempty"`
	// Parámetros de la corrida: bf resume los reutiliza si no se repiten las banderas.
	Repo       string   `json:"repo,omitempty"`
	Vault      string   `json:"vault,omitempty"`
	Config     string   `json:"config,omitempty"`
	Telemetry  string   `json:"telemetry,omitempty"`
	Target     string   `json:"target,omitempty"`
	Tests      []string `json:"tests,omitempty"`
	AutoDecide bool     `json:"auto_decide,omitempty"`
	MaxCycles  int      `json:"max_cycles,omitempty"`
	// Cuándo y por qué se detuvo la corrida (ver markStop). Vacíos en registros
	// antiguos, en tareas terminadas y mientras la corrida trabaja.
	PausedAt     string `json:"paused_at,omitempty"`
	PausedReason string `json:"paused_reason,omitempty"`
}

// ReadRecord lee el estado de una ejecución (runs/<WI>.json).
func ReadRecord(path string) (Record, error) {
	var rec Record
	raw, err := os.ReadFile(path)
	if err != nil {
		return rec, err
	}
	if err := json.Unmarshal(raw, &rec); err != nil {
		return rec, fmt.Errorf("%s: %w", path, err)
	}
	return rec, nil
}

// WorkDirFromRecord deduce el directorio de trabajo de bf de la ruta de su
// record: <workdir>/runs/<WI>.json.
func WorkDirFromRecord(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = path
	}
	return filepath.Dir(filepath.Dir(abs))
}

func (r *run) recordPath() string {
	return filepath.Join(r.o.WorkDir, "runs", strings.TrimSuffix(filepath.Base(r.res.WorkItem), ".md")+".json")
}

func (r *run) save() error {
	if err := os.MkdirAll(filepath.Join(r.o.WorkDir, "runs"), 0o755); err != nil {
		return err
	}
	return writeRecord(r.recordPath(), Record{
		Result:          r.res,
		Project:         r.o.Project,
		Maturity:        r.o.Maturity,
		Formatters:      r.o.Formatters,
		Sidecars:        r.o.Sidecars,
		IgnoreGenerated: r.o.IgnoreGenerated,
		ChefFamilies:    r.chefFamiliesList(),
		Repo:            r.o.Repo,
		Vault:           r.o.Vault,
		Config:          r.o.ConfigPath,
		Telemetry:       r.o.Telemetry,
		Target:          r.o.Target,
		Tests:           r.o.Tests,
		AutoDecide:      r.o.AutoDecide,
		MaxCycles:       r.o.MaxCycles,
	})
}

func writeRecord(path string, rec Record) error {
	js, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(js, '\n'), 0o644)
}

// Resume continúa una ejecución detenida (spec aprobada, aprobación HITL
// registrada o construcción interrumpida).
//
// Si Options no trae repo, bóveda, telemetría o directorio de trabajo, se toman del record
// (el directorio, de la ruta del record). La herencia del resto de parámetros
// (config, rama destino, pruebas, --auto-decide, --max-cycles) la decide quien
// llama, que sabe qué banderas se dieron explícitamente: ver ApplyRecordDefaults.
func Resume(ctx context.Context, o Options, recordPath string) (Result, error) {
	rec, err := ReadRecord(recordPath)
	if err != nil {
		return Result{}, err
	}
	if o.Repo == "" {
		o.Repo = rec.Repo
	}
	if o.Vault == "" {
		o.Vault = rec.Vault
	}
	if o.WorkDir == "" {
		o.WorkDir = WorkDirFromRecord(recordPath)
	}
	if o.Telemetry == "" && rec.Telemetry != "" {
		o.Telemetry = rec.Telemetry
	}
	if err := o.defaults(); err != nil {
		return Result{}, err
	}
	if rec.Project != "" {
		o.Project = rec.Project
	}
	if o.Maturity == "" && rec.Maturity != "" {
		o.Maturity = rec.Maturity
	}
	if len(o.Formatters) == 0 && len(rec.Formatters) > 0 {
		o.Formatters = rec.Formatters
	}
	if len(o.Sidecars) == 0 && len(rec.Sidecars) > 0 {
		o.Sidecars = rec.Sidecars
	}
	if len(o.IgnoreGenerated) == 0 && len(rec.IgnoreGenerated) > 0 {
		o.IgnoreGenerated = rec.IgnoreGenerated
	}
	if _, err := MigrateLegacyEvents(o.WorkDir, o.Telemetry, o.Project); err != nil {
		return Result{}, err
	}
	RegisterWorkdir(o.Telemetry, o.WorkDir)
	waiting := rec // copia con la etapa original, para cerrar la espera sin cambiar nada más
	r := &run{o: o, res: rec.Result, waiting: &waiting, waitingPath: recordPath}
	defer r.closeTask()
	for _, f := range rec.ChefFamilies {
		r.recordChefFamily(f)
	}
	if rec.Stage == StagePaused || rec.Stage == StageAbandoned {
		rec.Stage, r.res.Stage = rec.ResumeStage, rec.ResumeStage
	}
	res, err := r.resumeFrom(ctx, rec)
	if err != nil {
		return r.finish(err)
	}
	r.markStop(nil)
	return res, nil
}

func (r *run) resumeFrom(ctx context.Context, rec Record) (Result, error) {
	o := r.o
	freshPlan := false // el plan acaba de crearse desde la spec aprobada
	switch rec.Stage {
	case StageShortPR:
		return r.res, fmt.Errorf("la tarea terminó en el carril corto con el PR %s: no hay nada que reanudar", rec.PR)
	case StageIntake:
		r.endWait()
		// La llamada cambia r.res: se lee después, no en la misma expresión.
		err := r.fromIntake(ctx)
		return r.res, err
	case StageDocDraft:
		r.endWait()
		err := r.fromDoc(ctx)
		return r.res, err
	case StageHITL:
		st, err := riskgate.GetStatus(rec.TaskDir)
		if err != nil {
			return r.res, err
		}
		if !st.Cleared {
			return r.res, errors.New("la ruta HITL aún no tiene aprobación humana vigente (gate approve)")
		}
		r.endWait()
		return r.integrate(ctx)
	case StageSpecApproval:
		rep, err := specwriter.GateForRepo(rec.Doc, false, o.Repo)
		if err != nil {
			return r.res, err
		}
		if !rep.OK {
			return r.res, fmt.Errorf("la spec aún no está aprobada o no pasa su gate:\n%s", issueLines(rep.Issues))
		}
		r.endWait()
		plan, err := builder.Plan(rec.Doc, o.Now())
		if err != nil {
			return r.res, err
		}
		r.res.Stage, r.res.Doc = StagePlanDraft, plan
		r.res.Message = "spec aprobada: " + rec.Doc
		if err := r.save(); err != nil {
			return r.res, err
		}
		freshPlan = true
		fallthrough
	case StagePlanDraft:
		r.endWait()
		// Al reanudar (p. ej. tras el bloqueo previo de IRIS en build), un plan
		// que ya pasa su gate no se vuelve a redactar.
		if rep, err := specwriter.Gate(r.res.Doc, false); freshPlan || err != nil || !rep.OK {
			spec := strings.TrimPrefix(r.res.Message, "spec aprobada: ")
			if err := r.writePlan(ctx, r.res.Doc, spec); err != nil {
				return r.res, err
			}
		}
		return r.build(ctx, r.res.Doc)
	}
	if rec.TaskDir != "" {
		r.endWait()
	}
	// Parada en la integración (o lista sin --target): si la aprobación del ciclo
	// sigue valiendo para el código actual (approver.Verify: mismo HEAD, worktree
	// limpio, misma decisión al recalcularla), se retoma desde el filtro de riesgo
	// sin repetir anillo ni revisores. El filtro y la integración comprueban todo
	// de nuevo; si el código cambió, se hace el recorrido completo.
	if rec.TaskDir != "" && (rec.Stage == StageNeedsAction || rec.Stage == StageReady) {
		if d, err := approver.Verify(rec.TaskDir); err == nil && d.Verdict == approver.VerdictApprove {
			r.logf("la aprobación del ciclo %d sigue valiendo para el código actual: se retoma desde el filtro de riesgo, sin repetir los revisores", d.Cycle)
			r.event("5_Cycle_Approver", "resume", "approve-vigente", 0, map[string]any{"cycle": d.Cycle})
			r.res.Cycles = d.Cycle
			return r.gate(ctx)
		}
	}
	if rec.TaskDir != "" {
		if st, err := loadState(rec.TaskDir); err != nil || !st.PlanApproved {
			if err := r.plan(ctx); err != nil {
				return r.res, err
			}
		}
		return r.afterPlan(ctx)
	}
	return r.res, fmt.Errorf("no se puede reanudar desde la etapa %q", rec.Stage)
}

// Stages lista las etapas finales posibles (para la ayuda del CLI).
func Stages() []string {
	s := []string{StageConsulta, StageAclarar, StageSpecApproval, StageAborted, StageIncomplete, StageEscalated, StageHITL, StageReady, StageIntegrated, StageNeedsAction}
	sort.Strings(s)
	return s
}

func fileExists(p string) bool { _, err := os.Stat(p); return err == nil }

var reProjectSlugInvalid = regexp.MustCompile(`[^a-z0-9_-]+`)

// ProjectFromRepo deduce la identidad del proyecto del nombre del repositorio
// («Ecomfy Call Distribution» → «ecomfy-call-distribution»), válida como nombre
// de carpeta en la bóveda. «default» solo si no queda nada utilizable.
func ProjectFromRepo(repo string) string {
	name := strings.ToLower(filepath.Base(filepath.Clean(repo)))
	name = strings.Trim(reProjectSlugInvalid.ReplaceAllString(name, "-"), "-")
	if name == "" || name == "." {
		return "default"
	}
	return name
}

// ApplyRecordDefaults completa o con los parámetros guardados en rec, salvo los
// que explicit marca como dados por la persona (nombres de bandera: repo, vault,
// workdir, config, telemetry, target, test, auto-decide, max-cycles).
func ApplyRecordDefaults(o *Options, rec Record, recordPath string, explicit map[string]bool) {
	if !explicit["repo"] && rec.Repo != "" {
		o.Repo = rec.Repo
	}
	if !explicit["vault"] && rec.Vault != "" {
		o.Vault = rec.Vault
	}
	if !explicit["workdir"] {
		o.WorkDir = WorkDirFromRecord(recordPath)
	}
	if !explicit["config"] && rec.Config != "" {
		o.ConfigPath = rec.Config
	}
	if !explicit["telemetry"] && rec.Telemetry != "" {
		o.Telemetry = rec.Telemetry
	}
	if !explicit["target"] {
		o.Target = rec.Target
	}
	if !explicit["test"] {
		o.Tests = rec.Tests
	}
	if !explicit["auto-decide"] {
		o.AutoDecide = rec.AutoDecide
	}
	if !explicit["max-cycles"] {
		o.MaxCycles = rec.MaxCycles
	}
}
