# Endurecimiento de Orquestación de Black Factory (`bf` v1.1)

- **ID:** `DESIGN-ORCHESTRATION-HARDENING-001`
- **Status:** `Approved`
- **Módulos afectados:** `pkg/bfcore`, `GengiSWAP/engine`, `1_Intake/engine`, `3_Builder/engine`, `4_Revisores`, `5_Cycle_Approver/engine`, `6_Filtro_de_Riesgo/engine`, `Orchestrator`
- **Orden de impacto e implementación:** `3 (Timeouts/Subprocesos) → 4 (Auto-formateo) → 2 (Rutas reales) → 5 (Sidecars/Generados) → 1 (Madurez y Delta Review)`

---

## 1. Contexto y Problema

La arquitectura de compuertas deterministas de **Black Factory** funciona según diseño, pero las ejecuciones reales sobre proyectos multi-lenguaje (Go + Godot) expusieron cinco fallos operativos de **orquestación**:

1. **Cuelgues sin recuperación (Ítem 3):** `Orchestrator/engine/agents.go:211` usa `exec.CommandContext` sin grupo de procesos (`Setpgid` / `taskkill /T`) ni `cmd.WaitDelay`. Si un CLI (`agy`, `codex`, `claude`) deja subprocesos vivos heredando `stdout`/`stderr`, `cmd.Run()` en `Orchestrator/engine/agents.go:245` bloquea indefinidamente aunque venza el contexto de 30 minutos (`agents.go:231`). Además, `Orchestrator/engine/pipeline.go:148` solo activa el agente de respaldo ante `ErrQuota`, nunca ante un timeout.
2. **Desobediencia en reglas mecánicas (Ítem 4):** `Orchestrator/engine/pipeline.go:397-402` pasa directamente de `r.chef(...)` a `ring.CheckChunk(...)`. Reglas mecánicas 100 % deterministas como `gofmt -w` consumen múltiples intentos de QA cuando el modelo olvida ejecutarlas.
3. **Rutas inventadas en `covers_paths` (Ítem 2):** `1_Intake` (`Orchestrator/engine/roles.go:180-190`) fija `affected_paths` sin contrastarlos contra el árbol real del repositorio, y `3_Builder/engine/task.go:112-166` los copia directamente a `CanModify` de `GengiSWAP`. Prefijos de directorio inexistentes (p. ej. `client/tests/` cuando el repo usa `client/test/`, o `client/scripts/online/` cuando existe `client/scripts/net/`) condenan al `chef` a fallar sin remedio.
4. **Archivos generados por herramientas (Ítem 5):** `GengiSWAP/engine/ring.go:135-143` (`scopeViolations`) y `6_Filtro_de_Riesgo/engine/riskgate.go:233-246` tratan cualquier archivo fuera de `CanModify` como violación de alcance, sin distinguir entre *sidecars* versionados generados por herramientas (como `*.uid` o `*.import` de Godot junto a un archivo permitido) y artefactos efímeros de caché (`.godot/**`, `.DS_Store`).
5. **Espirales de revisión (Ítem 1):** `5_Cycle_Approver/engine/approver.go:79` bloquea siempre con `P0 || P1` sin noción de madurez de la entrega (`beta` vs `prod`), y en rondas `REWORK` (`cycle >= 2`) `4_Revisores` y `5_Cycle_Approver` permiten que el panel abra decenas de nuevos `P1` sobre código que ya había pasado la ronda 1 sin cambios, escalando tareas funcionalmente sanas.

---

## 2. Arquitectura de la Solución

```text
+-----------------------------------------------------------------------------+
|                    <repo>/.blackfactory.json (en BaseCommit)                |
|  maturity: "beta"|"prod"  |  formatters  |  sidecars  |  ignore_generated   |
+--------------------------------------+--------------------------------------+
                                       | (leído vía git show <BaseCommit>
                                       |  por pkg/bfcore; congelado en build.json)
                                       v
+----------------+   valida rutas   +------------------+   congela config   +---------------+
|   1_Intake     | ---------------> |  2_Spec_Writer   | -----------------> |   3_Builder   |
| (triage + repo |  contra árbol    | (FTD / Spec con  |                    | (build.json + |
|  path check)   |  real del repo   |  covers_paths)   |                    |  ring.Scope)  |
+----------------+                  +------------------+                    +-------+-------+
                                                                                    |
       +----------------------------------------------------------------------------+
       v
+-----------------------------------------------------------------------------------+
|                        Orchestrator (bf) + GengiSWAP (gengis)                     |
|                                                                                   |
|  1. CLIAgent.Run: Setpgid/taskkill + WaitDelay + timeout_minutes -> ErrTimeout    |
|     └── Fallback automático (igual que ErrQuota) o pausa reanudable StagePaused   |
|  2. Post-Chef Auto-Format: ejecuta formatters sin shell SOLO en archivos tocados  |
|     dentro de CanModify (antes de gengis check)                                   |
|  3. gengis check: limpia/ignora ignore_generated; admite y commitea sidecars cuyo |
|     archivo base esté dentro de CanModify y fuera de Forbidden/ReadOnly           |
+--------------------------------------+--------------------------------------------+
                                       |
                                       v
+-----------------------------------------------------------------------------------+
|                     4_Revisores  --->  5_Cycle_Approver  --->  6_Filtro_de_Riesgo |
|                                                                                   |
|  - packet.md incluye Maturity y, en ronda >= 2, diff incremental prev_head..HEAD  |
|  - cycle decide:                                                                  |
|      * beta: bloquea solo P0; P1 pasa a Notes                                     |
|      * prod: bloquean P0 y P1                                                     |
|      * ronda >= 2: P1 nuevo fuera de ledger previo y fuera del delta (+/-15 lín.) |
|        se degrada deterministamente a Notes ([fuera-de-delta-ronda-N])            |
|  - riskgate: valida alcance con covers_paths + sidecars congelados en build.json  |
+-----------------------------------------------------------------------------------+
```

---

## 3. Especificación Técnica Detallada (Orden de Impacto: 3 → 4 → 2 → 5 → 1)

### 3.0 Configuración Declarativa por Proyecto (`pkg/bfcore/project_config.go`)

Archivo opcional `.blackfactory.json` en la raíz del repositorio destino:

```json
{
  "maturity": "beta",
  "formatters": [
    {
      "extensions": [".go"],
      "command": ["gofmt", "-w"]
    }
  ],
  "sidecars": [".uid", ".import"],
  "ignore_generated": [".godot/**", "*.tmp", ".DS_Store"]
}
```

#### Invariantes de seguridad sobre `.blackfactory.json`
1. **Lectura inmutable desde Git (`BaseCommit`):** `3_Builder` y `Orchestrator` cargan `.blackfactory.json` desde el commit base de la tarea (`git -C <repo> show <base_commit>:.blackfactory.json`, o `HEAD` durante `intake` antes de crear la rama), **nunca** desde el árbol de trabajo mutable del `chef`. Una edición del `chef` sobre `.blackfactory.json` en el worktree no altera ni los comandos de formateo, ni los `sidecars`, ni la `maturity` de su propia ejecución.
2. **Clasificación Nivel 2 (arnés):** `4_Revisores/engine/packet.go:168` (`reHarness`) incluirá `(^|/)\.blackfactory\.json$`, de modo que cualquier cambio a este archivo exija revisor `security` y ruta `HITL` en `6_Filtro_de_Riesgo`.
3. **Ejecución sin shell:** `FormatterRule.Command` es un `[]string` (`["gofmt", "-w"]`), validado al parsear: prohibido array vacío, prohibidos intérpretes de shell (`sh`, `bash`, `zsh`, `cmd`, `cmd.exe`, `powershell`, `pwsh`) y prohibidas rutas relativas con `/` o `\` en `Command[0]` (debe resolverse vía `exec.LookPath`).
4. **Precedencia de configuración:** Flags explícitos de CLI en `bf run` (`--maturity`, `--format`, `--sidecar`, `--ignore-generated`) tienen precedencia sobre `.blackfactory.json`; si ninguno define `maturity`, el valor por defecto es `"prod"`.

---

### 3.1 Ítem 3 — Timeouts por Rol, Muerte de Grupo de Procesos y Fallback (`Orchestrator`)

#### A. Aislamiento y terminación del árbol de procesos
Se reemplaza `exec.CommandContext` directo en `Orchestrator/engine/agents.go:211` por un constructor multiplataforma (`proc_unix.go` y `proc_windows.go`):
- **Unix (`!windows`):**
  - `cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}`
  - `cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }`
  - `cmd.WaitDelay = 5 * time.Second` (garantiza que `cmd.Run()` cierre los pipes `stdout`/`stderr` y retorne aunque un proceso nieto quede vivo fuera del grupo).
- **Windows (`windows`):**
  - `cmd.Cancel` invoca `taskkill /T /F /PID <pid>` para matar el árbol completo de subprocesos.
  - `cmd.WaitDelay = 5 * time.Second`.

#### B. `TimeoutMinutes`, `ErrTimeout` y política de respaldo
1. En `Orchestrator/engine/config.go:12` (`RoleConfig`):
   - Nuevo campo `TimeoutMinutes int` (`json:"timeout_minutes,omitempty"`).
   - Plazos por defecto si `TimeoutMinutes == 0` y `req.Timeout == 0`:
     - Roles de solo lectura (`intake`, `spec`, `prep`, `reviewer:*`): **15 minutos**.
     - Rol de edición (`chef`): **25 minutos**.
2. En `Orchestrator/engine/agents.go:62`:
   - Nuevo centinela `var ErrTimeout = errors.New("tiempo límite de agente agotado")`.
   - En `CLIAgent.Run` (`agents.go:228`): si `ctx.Err() == nil && errors.Is(cctx.Err(), context.DeadlineExceeded)`, retorna `fmt.Errorf("%s (%s): %w tras %s", a.Name(), req.Role, ErrTimeout, timeout)` (sin confundir una cancelación `SIGINT` del usuario sobre `ctx` padre con timeout del agente).
3. En `Orchestrator/engine/pipeline.go:145-206`:
   - `invoke` registra `outcome = "timeout"` en `events.jsonl` cuando `errors.Is(err, ErrTimeout)`.
   - `r.agent` activa el `Fallback` del rol tanto si `errors.Is(err, ErrQuota)` como si `errors.Is(err, ErrTimeout)`, respetando `r.fallbackAllowed(role, fb)` (`enforce_distinct_reviewer_family`).
   - Si no existe respaldo válido o el respaldo también falla con `ErrQuota` / `ErrTimeout`, `r.finish` guarda la ejecución en `StagePaused` para poder retomarla con `bf resume` sin perder chunks ya completados.
   - Si un `chef` sufre `ErrTimeout` y pasa a respaldo (o pausa), antes de reintentar se limpian archivos fuera de alcance pero se conserva el estado de git según la política vigente de `gengis`.
4. En `Orchestrator/workflows/models.json`:
   - `"swarm"` queda desactivado (`false` / omitido) por defecto en todos los roles (`reviewer:quality` y `reviewer:ux` corren como agente único en `agy`), manteniendo el campo `Swarm bool` en código únicamente como opt-in explícito.
   - Se declaran `timeout_minutes` explícitos en `models.json` (`15` para lectura/revisores, `25` para `chef`).

---

### 3.2 Ítem 4 — Auto-formateo Mecánico Determinista (`Orchestrator/engine/format.go`)

En `Orchestrator/engine/pipeline.go:397-402` (`ringLoop`), inmediatamente después de que `r.chef(ctx, man, c)` retorne sin error y **antes** de `ring.CheckChunk(...)`:

1. `r.autoFormat(ctx, man, st.Scope, c.Scope)` obtiene los archivos modificados o nuevos en `man.Worktree` (`git status --porcelain=v1 -z --untracked-files=all`, excluyendo borrados).
2. Filtra la lista conservando **únicamente** rutas `rel` que cumplan:
   - `bfcore.SanitizeRelativePaths` válido y `bfcore.CheckNoReparseChain(man.Worktree, absPath)` sin enlaces simbólicos ni reparse points.
   - `taskScope.Allows(rel) && chunkScope.narrows(rel)` (jamás formatea un archivo fuera del alcance permitido del chunk).
   - No coinciden con `IgnoreGenerated`.
3. Por cada regla `FormatterRule` en `man.Formatters`:
   - Selecciona los archivos filtrados cuya extensión (case-insensitive) esté en `rule.Extensions`.
   - Si hay al menos un archivo, resuelve `bin, err := exec.LookPath(rule.Command[0])` y ejecuta `bin` con `append(rule.Command[1:], matchedFiles...)` en `Dir = man.Worktree`, sin shell, con timeout de **60 segundos** y muerte de árbol de procesos.
   - Registra evento en telemetría (`stage: "3_Builder"`, `actor: "formatter:" + rule.Command[0]`, `outcome: "ok" | "error"`, `files: len(matchedFiles)`).
   - Si el formateador devuelve código != 0 (p. ej. error de sintaxis introducido por el `chef`), no aborta `bf`: registra aviso en el log y deja que `ring.CheckChunk` ejecute la verificación y capture el diagnóstico normal para el siguiente intento.

---

### 3.3 Ítem 2 — Validación Determinista de `covers_paths` contra el Repositorio (`pkg/bfcore/repo_paths.go`)

Se añade `bfcore.ValidateRepoCoverPaths(repoRoot string, paths []string) []RepoPathIssue`:

#### Reglas de validación para cada ruta `rawPath`
1. Normalización y validación de seguridad con `SanitizeRelativePaths` (rechaza globs `*?[`, `..`, rutas absolutas o personales G4).
2. Sea `trimmed` la ruta con `/` normalizados, y `isExplicitDir := strings.HasSuffix(strings.ReplaceAll(strings.TrimSpace(rawPath), "\\", "/"), "/")`.
3. Si `os.Lstat(filepath.Join(repoRoot, filepath.FromSlash(trimmed)))` **existe**:
   - Si `isExplicitDir` y en disco es un archivo regular (no directorio) → **inválida** (`«X/» termina en barra pero en el repositorio es un archivo`).
   - En cualquier otro caso → **válida**.
4. Si **no existe** en `repoRoot`:
   - **Caso A — Directorio inexistente (`isExplicitDir == true`, p. ej. `client/tests/` o `client/scripts/online/`):**
     - **Rechazado siempre.** Un prefijo de directorio en `covers_paths` debe corresponder a un directorio real del repositorio. Si la tarea necesita crear una subcarpeta nueva, debe declarar el directorio padre existente (p. ej. `client/scripts/`) o la ruta exacta del archivo nuevo a crear.
   - **Caso B — Ruta sin `/` final y sin extensión en su nombre base (p. ej. `client/tests`), salvo nombres de archivo estándar sin extensión (`Makefile`, `Dockerfile`, `Containerfile`, `Jenkinsfile`, `Procfile`, `Justfile`, `Vagrantfile`, `LICENSE`, `NOTICE`):**
     - **Rechazado** por la misma regla que el Caso A (evita eludir la validación quitando la barra final a un directorio inventado).
   - **Caso C — Archivo nuevo con extensión (p. ej. `server/match/portal.go` o `client/scripts/world/portal.gd`):**
     - Se comprueba su directorio padre (`parent`) y, si este tampoco existe, su abuelo (`filepath.Dir(parent)` — permite crear hasta 1 nivel de subdirectorio nuevo para un archivo concreto):
       - Si `parent` existe y es directorio → **válida**.
       - Si `parent` no existe pero `grandparent` (distinto de `.`) existe y es directorio → **válida**.
       - En otro caso → **inválida**.
5. **Diagnóstico accionable:** Cada `RepoPathIssue` busca el ancestro existente más cercano en `repoRoot` y lista sus entradas reales (hasta 15 subdirectorios/archivos ordenados), p. ej.:
   `«client/tests/» no existe en el repositorio; bajo «client/» existen los directorios: addons/, assets/, scenes/, scripts/, shaders/, test/, tools/`.

#### Puntos de aplicación
1. **`Orchestrator/engine/roles.go` (`triage`):** Tras parsear `intakeAnswer`, ejecuta `bfcore.ValidateRepoCoverPaths(r.o.Repo, a.AffectedPaths)`. Si devuelve issues y quedan reintentos, no llama a `applyIntake`: devuelve el listado de issues y directorios reales en `feedback` para que `intake` corrija las rutas en el siguiente intento.
2. **`Orchestrator/engine/roles.go` (`writeFTD` y `writeSpec`):** Se añade el campo opcional `"covers_paths": [...]` a `ftdAnswer` y `specAnswer`. Si el agente `spec` (que inspecciona el código en detalle) lo informa no vacío, `bf` lo valida con `ValidateRepoCoverPaths(r.o.Repo, ...)` y actualiza `covers_paths` del documento antes de pasar `specwriter.Gate` (y en ASDD, antes de la aprobación humana `spec approve`, quedando protegido por `approval_hash`).
3. **`3_Builder/engine/task.go` (`Task`):** Barrera dura obligatoria antes de crear rama/worktree: ejecuta `bfcore.ValidateRepoCoverPaths(o.Repo, doc.Meta.CoversPaths)` y aborta si hay cualquier ruta inválida (cubre uso directo de la CLI `3_Builder/build task` sin pasar por `bf`).

---

### 3.4 Ítem 5 — Filtro de Archivos Generados (`sidecars` e `ignore_generated`)

#### A. Semántica en `GengiSWAP/engine` (`ring.Scope`, Go 1.24 stdlib puro)
Se amplía `ring.Scope` (`GengiSWAP/engine/ring.go:90`) manteniendo compatibilidad JSON hacia atrás:

```go
type Scope struct {
    CanModify       []string `json:"can_modify"`
    ReadOnly        []string `json:"read_only"`
    Forbidden       []string `json:"forbidden"`
    Sidecars        []string `json:"sidecars,omitempty"`         // sufijos o patrones hermanos: ".uid", "*.uid", ".import"
    IgnoreGenerated []string `json:"ignore_generated,omitempty"` // patrones efímeros: ".godot/**", "*.tmp", ".DS_Store"
}
```

1. **`IgnoreGenerated` (`Scope.IsIgnoredGenerated(p string) bool`):**
   - Soporta patrones de nombre base (`*.tmp`, `.DS_Store`), prefijos de directorio con `/**` (`.godot/**`) y `path.Match` sobre ruta normalizada.
   - En `Engine.Check` (`GengiSWAP/engine/ring.go:701`), `4_Revisores/engine/packet.go:129` (`snapshot`) y `6_Filtro_de_Riesgo/engine/riskgate.go:233`:
     - Cualquier archivo **no trackeado en `BaseRef`** que coincida con `IgnoreGenerated` se excluye de `changed` (y en `gengis check` se limpia del worktree antes del commit para dejar el worktree limpio ante `builder.Completion` y `review status`).
     - Si un archivo ya estaba trackeado en Git en `BaseRef`, **no** se silencia como `IgnoreGenerated` (evita ocultar modificaciones a archivos versionados).
2. **`Sidecars` (`Scope.AllowsWithSidecars(p string) bool`):**
   - Normaliza entradas tipo `"*.uid"` o `".uid"` al sufijo `".uid"`.
   - Para un archivo `p` (p. ej. `client/scripts/hero.gd.uid`):
     - Primero verifica `!under(p, Forbidden) && !under(p, ReadOnly)` y que `p` no sea traversal `..`.
     - Si `under(p, CanModify)` es verdadero, permitido directamente.
     - Si `p` termina en un sufijo declarado en `Sidecars` (p. ej. `.uid`), deriva `base = strings.TrimSuffix(p, suffix)` (p. ej. `client/scripts/hero.gd`). Si `base != ""` y `base` está permitido por el alcance (`task.Allows(base) && chunk.narrows(base)`), entonces `p` **es permitido como sidecar**.
   - Efecto en la tubería:
     - `gengis check` **no** lo marca en `ScopeViolations` y **sí lo incluye en el commit** de la entrega junto con su archivo base.
     - `4_Revisores` **sí lo incluye** en `ChangedFiles` y lo pasa por el escaneo de secretos **G4**.
     - `6_Filtro_de_Riesgo` evalúa `covers_paths` usando los `Sidecars` congelados en `build.json`, por lo que `client/scripts/hero.gd.uid` no dispara `out_of_scope` ni fuerza `HITL`.

#### B. Propagación en `3_Builder` (`build.json`)
`builder.Manifest` (`3_Builder/engine/task.go:21`) añade:
- `Maturity string` (`json:"maturity,omitempty"`)
- `Formatters []bfcore.FormatterRule` (`json:"formatters,omitempty"`)
- `Sidecars []string` (`json:"sidecars,omitempty"`)
- `IgnoreGenerated []string` (`json:"ignore_generated,omitempty"`)

Al ejecutar `builder.Task`, lee `.blackfactory.json` desde `BaseCommit`, mezcla con overrides de `TaskOptions`, los persiste en `build.json` y escribe `Sidecars` e `IgnoreGenerated` en el `index.md` / estado inicial de la tarea `gengis`.

---

### 3.5 Ítem 1 — Freno a Espirales de Revisión (`--maturity beta|prod` + Delta Review en Rondas 2+)

#### A. Perfil de madurez (`beta` vs `prod`)
1. Valores válidos: `"prod"` (por defecto) y `"beta"`.
2. Flujo de datos:
   - `bf run --maturity beta|prod` (o `"maturity"` en `.blackfactory.json`) → se guarda en frontmatter del `WorkItem` (`maturity: beta`), pasa a `build.json` (`Manifest.Maturity`) y se incluye en `PacketInfo.Maturity` (`review/packet.json` y cabecera de `review/packet.md`).
   - En `5_Cycle_Approver/engine/approver.go:101` (`cycle/config.json`), `config` guarda `{ "max_cycles": N, "maturity": "beta"|"prod" }` en la primera decisión de la tarea. Intentar cambiar `maturity` en ciclos posteriores de la misma tarea devuelve error (misma garantía de inmutabilidad que `MaxCycles`).
3. Regla determinista de bloqueo (`BlockingFor(sev, reviewer, maturity string) bool` en `5_Cycle_Approver`):
   - En `"prod"`: bloquean `P0` y `P1`.
   - En `"beta"`: bloquea **únicamente `P0`**. Los hallazgos `P1` se clasifican en `Decision.Notes` (quedan registrados en `cycle-NN.md`, en `cycle/ledger.json` y disponibles para `bf retro`, pero permiten `VerdictApprove`).
4. Calibración explícita en `4_Revisores/reviewers/_formato.md` y `packet.md`:
   - Se documenta la frontera objetiva:
     - `P0`: fallo funcional reproducible sobre el alcance pedido, incumplimiento directo de criterio del FTD/Spec, corrupción/pérdida de datos, pánico/crash o vulnerabilidad de seguridad explotable.
     - `P1`: defecto en caso borde secundario, cobertura de test incompleta en rama no principal o riesgo operativo sin exploit directo.
     - `P2` / `P3`: endurecimiento defensivo adicional, limpieza arquitectónica o pulido.

#### B. Alcance acotado en rondas `REWORK` (`cycle >= 2` — Delta Review)
1. **En `4_Revisores/engine/packet.go`:**
   - Si existe `cycle/history.json` con al menos una entrada previa, `PacketInfo` registra `PrevCycleHead string` y `ReworkRanges map[string][]LineRange` calculado con `git -C <worktree> diff -U0 <prev_head>..HEAD`.
   - `review/packet.md` incluye una sección destacada `## Alcance de esta ronda (Verificación de Rework — Ciclo N)` con:
     - El estado de los hallazgos abiertos/reabiertos del `cycle/ledger.json` previo.
     - El diff incremental `<prev_head>..HEAD` y sus rangos de líneas por archivo, instruyendo a los revisores a auditar solo la resolución del ledger previo y las regresiones introducidas por ese diff incremental.
2. **Compuerta determinista en `5_Cycle_Approver/engine/approver.go` (`evaluate`):**
   - En `d.Cycle >= 2`, tras emparejar hallazgos contra `prevLedger` (`assign`), todo hallazgo candidato a `d.Blocking` se mantiene como bloqueante **solo si cumple al menos una** de estas tres condiciones:
     1. **Pertenece al ledger previo:** su `ID` ya existía en `prevLedger` (hallazgo previo que sigue abierto, reabierto o disputado).
     2. **Es `P0`:** ningún hallazgo crítico `P0` se degrada jamás, aunque esté en líneas no tocadas.
     3. **Cae en el delta del rework:** `item.File` fue añadido o modificado entre `prevCycleHead` y `p.Head`, y `item.Line` cae dentro de `[hunk.Start - 15, hunk.End + 15]` de algún hunk modificado en ese rework.
   - Si no cumple ninguna de las tres (es decir: es un `P1` **nuevo** en ronda 2+ sobre código que ya estaba idéntico en la ronda anterior y que el panel anterior dio por bueno), el motor lo mueve deterministamente de `d.Blocking` a `d.Notes` añadiendo la etiqueta `[fuera-de-delta-ciclo-N]` en su detalle.

---

## 4. Detailed Implementation Plan (Slices Disjuntos para Ejecución)

Para permitir ejecución limpia (secuencial o paralela sin colisión de archivos), el trabajo se divide en una base compartida mínima y **4 slices de archivos estrictamente disjuntos**:

### Fase 0 — Primitivas Compartidas en `pkg/bfcore` (Prerrequisito)
- **Archivos a crear/modificar:**
  - `pkg/bfcore/project_config.go` (nuevo): tipos `ProjectConfig`, `FormatterRule`, `MaturityBeta`/`MaturityProd`, parser/validador `ParseProjectConfig`, `LoadProjectConfigFromGit(repo, ref)` y mezcla con overrides CLI.
  - `pkg/bfcore/project_config_test.go` (nuevo): pruebas unitarias de parseo, rechazo de shells en `FormatterRule.Command`, lectura desde commit Git (`BaseCommit` vs archivo sucio en worktree).
  - `pkg/bfcore/repo_paths.go` (nuevo): `ValidateRepoCoverPaths(repoRoot, paths)` y sugerencia de hermanos reales del directorio ancestro más cercano.
  - `pkg/bfcore/repo_paths_test.go` (nuevo): pruebas con `t.TempDir()` cubriendo `client/tests/` vs `client/test/`, `client/scripts/online/` vs `client/scripts/net/`, archivos nuevos válidos, subcarpetas de 1 nivel y rechazo de directorios sin barra final.

### Slice A — `GengiSWAP` (`Sidecars` e `IgnoreGenerated` en el anillo)
- **Archivos exclusivos:**
  - `GengiSWAP/engine/ring.go`
  - `GengiSWAP/engine/bridge.go` (parseo/serialización opcional de `Sidecars` e `IgnoreGenerated` en `## Alcance` si están presentes)
  - `GengiSWAP/engine/sidecars_test.go` (nuevo)
- **Entregables:**
  - Métodos `Scope.IsIgnoredGenerated`, `Scope.Allows` con soporte de `Sidecars` ligado al archivo base en `CanModify` y respeto estricto de `Forbidden`/`ReadOnly`.
  - Limpieza/exclusión en `Engine.Check` de archivos *untracked* que coincidan con `IgnoreGenerated` antes de calcular `ChangedFiles`, `ScopeViolations` y el commit de entrega.

### Slice B — `1_Intake` y `3_Builder` (Madurez, Rutas Reales y Manifiesto `build.json`)
- **Archivos exclusivos:**
  - `1_Intake/engine/workitem.go`, `1_Intake/engine/store.go`, `1_Intake/engine/intake_test.go`, `1_Intake/schemas/workitem.template.md`
  - `3_Builder/engine/task.go`, `3_Builder/engine/builder_test.go`, `3_Builder/engine/cmd/build/main.go`
- **Entregables:**
  - Campo opcional `maturity` (`beta` | `prod`) en frontmatter del `WorkItem`.
  - Validación dura `bfcore.ValidateRepoCoverPaths` en `builder.Task`.
  - Carga de `.blackfactory.json` desde `BaseCommit` en `builder.Task`, persistencia de `Maturity`, `Formatters`, `Sidecars` e `IgnoreGenerated` en `build.json` y propagación a `ring.State.Scope` / `index.md`.

### Slice C — `4_Revisores`, `5_Cycle_Approver` y `6_Filtro_de_Riesgo` (Madurez, Delta Review y Alcance Final)
- **Archivos exclusivos:**
  - `4_Revisores/engine/packet.go`, `4_Revisores/engine/reviewers_test.go`, `4_Revisores/reviewers/_formato.md`, `4_Revisores/reviewers/quality.md`
  - `5_Cycle_Approver/engine/approver.go`, `5_Cycle_Approver/engine/approver_test.go`
  - `6_Filtro_de_Riesgo/engine/riskgate.go`, `6_Filtro_de_Riesgo/engine/riskgate_test.go`
- **Entregables:**
  - `.blackfactory.json` en `reHarness` (`packet.go`); exclusión de `IgnoreGenerated` untracked en `snapshot`; inclusión de `Maturity` y sección de delta `prev_head..HEAD` (`ReworkRanges`) en `packet.json` y `packet.md`.
  - `BlockingFor(sev, maturity)` + inmutabilidad de `Maturity` en `cycle/config.json` + filtro determinista de delta (`±15` líneas / ledger previo / `P0`) en `5_Cycle_Approver` para `cycle >= 2`.
  - Reconocimiento de `Sidecars` e `IgnoreGenerated` de `build.json` al comprobar `covers_paths` en `6_Filtro_de_Riesgo`.

### Slice D — `Orchestrator` (Timeouts/Árbol de Procesos, Auto-Formateo, Feedback de Rutas y Flags CLI)
- **Archivos exclusivos:**
  - `Orchestrator/engine/proc_unix.go` (nuevo), `Orchestrator/engine/proc_windows.go` (nuevo)
  - `Orchestrator/engine/agents.go`, `Orchestrator/engine/config.go`, `Orchestrator/workflows/models.json`
  - `Orchestrator/engine/format.go` (nuevo), `Orchestrator/engine/pipeline.go`, `Orchestrator/engine/roles.go`
  - `Orchestrator/engine/cmd/bf/main.go`, `Orchestrator/engine/pipeline_test.go`, `Orchestrator/README.md`
- **Entregables:**
  - Terminación de grupo de procesos (`Setpgid`/`taskkill /T`) + `WaitDelay`, `TimeoutMinutes` en `models.json`, `ErrTimeout` con paso a `Fallback` y pausa `StagePaused`, y `"swarm": false` por defecto en `models.json`.
  - Paso `autoFormat` entre `r.chef` y `ring.CheckChunk` acotado a `CanModify`.
  - Validación `ValidateRepoCoverPaths` con reintento guiado en `triage` y refinamiento opcional de `covers_paths` en `writeFTD`/`writeSpec`.
  - Flags `--maturity`, `--format`, `--sidecar` e `--ignore-generated` en `bf run`.

---

### Verification Plan

1. **Verificación unitaria y de regresión por módulo (`CGO_ENABLED=0`):**
   ```bash
   CGO_ENABLED=0 go vet ./pkg/bfcore/... ./GengiSWAP/engine/... ./0_Brain/engine/... ./1_Intake/engine/... \
     ./2_Spec_Writer/engine/... ./3_Builder/engine/... ./4_Revisores/engine/... ./5_Cycle_Approver/engine/... \
     ./6_Filtro_de_Riesgo/engine/... ./Orchestrator/engine/...
   CGO_ENABLED=0 go test -count=1 ./pkg/bfcore/... ./GengiSWAP/engine/... ./0_Brain/engine/... ./1_Intake/engine/... \
     ./2_Spec_Writer/engine/... ./3_Builder/engine/... ./4_Revisores/engine/... ./5_Cycle_Approver/engine/... \
     ./6_Filtro_de_Riesgo/engine/... ./Orchestrator/engine/...
   ```
2. **Casos de regresión obligatorios (E2E en `t.TempDir()`, regla G3):**
   - **Test de cuelgue con subproceso nieto (`Orchestrator`):** un agente simulado (script/binario auxiliar) lanza un proceso hijo que duerme 60 s manteniendo `stdout` abierto; con `Timeout` de 200 ms, `CLIAgent.Run` debe retornar `ErrTimeout` en `< 6 s` (`Timeout + WaitDelay`), activar el `Fallback` configurado y completar la etapa.
   - **Test de auto-formateo acotado (`Orchestrator`):** un `chef` simulado entrega un `.go` mal formateado dentro de `CanModify` y un `.go` mal formateado fuera de `CanModify`; `autoFormat` formatea únicamente el primero (haciendo pasar una verificación `test -z "$(gofmt -l ...)"`) sin tocar el segundo.
   - **Test de inmunidad de `.blackfactory.json` en worktree:** si el `chef` modifica `.blackfactory.json` en el worktree intentando registrar otro comando en `formatters`, `autoFormat` sigue usando exclusivamente el `formatters` congelado desde `BaseCommit`.
   - **Test de rutas inventadas (`pkg/bfcore` + `Orchestrator` + `3_Builder`):** `affected_paths: ["client/tests/", "client/scripts/online/"]` sobre un repo con `client/test/` y `client/scripts/net/` es rechazado en `triage` con mensaje que cita `test/` y `net/`, se corrige en el reintento y pasa `build task`.
   - **Test de sidecars Godot (`GengiSWAP` + `4_Revisores` + `6_Filtro_de_Riesgo`):** con `covers_paths: ["client/scripts/hero.gd"]`, `sidecars: [".uid"]` e `ignore_generated: [".godot/**"]`, crear `client/scripts/hero.gd.uid` y `.godot/uid_cache.bin` limpia `.godot/uid_cache.bin`, commitea `hero.gd` + `hero.gd.uid` sin violación de alcance, los escanea con G4 en `4_Revisores` y aprueba `FAST_TRACK` en `6_Filtro_de_Riesgo`.
   - **Test anti-espiral (`5_Cycle_Approver` + `Orchestrator`):**
     - En `maturity: "beta"`, un informe con `P1` y sin `P0` produce `APPROVE` con el `P1` registrado en `Notes`.
     - En `maturity: "prod"`, en el ciclo 2 tras un `REWORK` que solo modificó las líneas `10..20` de `a.go`, un `P1` nuevo en `b.go:80` (no tocado y ausente del ledger del ciclo 1) se degrada a `Notes` con `[fuera-de-delta-ciclo-2]`, mientras que un `P0` en `b.go:80` o un `P1` en `a.go:18` sí bloquea.
3. **Verificación G4 y privacidad Opción i:**
   - Comprobar ausencia de rutas personales o secretos en todos los documentos modificados y `git status --ignored -s` limpio de binarios o artefactos locales.
