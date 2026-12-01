# `Orchestrator` (`bf`): la tubería de Black Factory de punta a punta

**Permisos de los agentes:** solo el `chef` edita, y solo su worktree (sin
directorios adicionales: el chunk y el documento van en el prompt). `intake`,
`spec`, `prep` y los revisores son de **solo lectura**: arrancan en un
directorio temporal vacío (sin configuración ni instrucciones plantadas),
devuelven JSON, y es `bf` quien escribe en el WorkItem, el documento o los
chunks, solo en los campos permitidos (nunca el frontmatter de aprobación).
Claude va siempre sin `Bash` y con `--setting-sources user`.

`bf` encadena los motores deterministas (1_Intake → 2_Spec_Writer → 3_Builder
→ GengiSWAP → 4_Revisores → 5_Cycle_Approver → 6_Filtro_de_Riesgo) e invoca un
**agente distinto por rol**. Los agentes solo escriben texto o editan archivos;
todas las compuertas siguen siendo los motores (gates, comprobación roja,
paquete con ID, ciclos, filtro de riesgo).

## Modelos por segmento (`workflows/models.json`)

| Segmento | Modelo | Respaldo si se agota la cuota |
| :--- | :--- | :--- |
| `intake` (triaje) | Claude Sonnet 5.5 | Gemini 3.8 Flash (agy) |
| `spec` (FTD, spec, plan) | Claude Opus 5.5 | gpt-6.2-astra (codex) |
| `prep` (verificación y comprobación roja) | Claude Opus 5.5 | gpt-6.2-astra (codex) |
| `chef` (código) | gpt-6.2-astra, razonamiento `medium` (codex) | — (ver abajo) |
| `reviewer:security` / `reviewer:ui` | Claude Opus 5.5 | Gemini 3.8 Flash (agy) |
| `reviewer:quality` / `reviewer:ux` | Gemini 3.8 Flash (agy) | Claude Sonnet 5.5 |

- **La familia la da el modelo, no la CLI**: `agy` también sirve modelos Claude;
  `claude-*` es Anthropic, `gpt-*` OpenAI y `gemini-*` Google. Con
  `enforce_distinct_reviewer_family`, ningún revisor (ni su respaldo) puede ser
  de la familia del `chef`: `bf check` lo comprueba y `bf` descarta un respaldo
  que la rompa.
- El `chef` no tiene respaldo: Anthropic y Google ya revisan.
- `effort` (codex, agy) fija el nivel de razonamiento.

## Consumo y cuota

- Cada invocación usa el modo JSON de su CLI y registra en la telemetría de la
  factoría los tokens (entrada, salida, caché, razonamiento) y el coste en USD
  cuando la CLI lo informa (claude). `bf stats [--project p]` lo resume por
  agente y por rol, de todos los proyectos o de uno.
- **Cuota agotada a mitad de un paso:** `bf` reconoce el error («quota»,
  «rate limit», «resets in»…). Si el rol tiene un respaldo válido, sigue con él;
  si no, guarda la ejecución en `paused-quota` (con la etapa desde la que
  continuar y el mensaje del proveedor, p. ej. «Resets in 1h2m») y termina con
  el código 3. `bf resume` continúa desde ese punto. Los motores no avanzan con
  una respuesta incompleta: un paso a medias se repite (el trabajo sin commit
  del chef queda en el worktree y gengis lo verifica en el siguiente `check`).
- Al cerrar el anillo, `bf` ejecuta `build reverify`: si alguna verificación de
  un chunk ya no se cumple sobre el HEAD final, se detiene antes de gastar
  revisores.

## Uso

```bash
cd Orchestrator/engine && CGO_ENABLED=0 go build -o ../bf ./cmd/bf && cd ../..
Orchestrator/bf check
Orchestrator/bf run --request "Añade la media a calc" --repo /ruta/app --vault 0_Brain/vault --project app \
  --target main --test "go test ./..." [--auto-decide]
Orchestrator/bf resume /ruta/app.blackfactory/runs/WI-….json
```

- **Decisiones del Autor en GengiSWAP** (aprobar el plan, GO_NEXT/RETRY/ABORT):
  por defecto las toma una persona en la terminal. Con `--auto-decide` las
  toma una política determinista: QA PASS sin violaciones de alcance → GO_NEXT;
  si no, reintento con feedback; agotados, ABORT.
- **Paradas para una persona** (código de salida 3): spec ASDD pendiente de
  `spec approve`, ruta HITL pendiente de `gate approve`, escalada de
  5_Cycle_Approver, construcción incompleta o petición que hay que aclarar.
  Tras la acción humana, `bf resume <registro>` continúa.
- **REWORK**: entra al anillo como chunk propio (`build rework`), el Chef lo
  corrige, se registra la evidencia y vuelve a revisar el panel completo.
- **Integración**: solo por la vía rápida. Sin `--target`, la ejecución
  termina en `ready`; con `--target` hace falta al menos un `--test` (si no,
  termina en `needs-action`, código 3).

## Identidad del proyecto (`--project`)

- Decide qué FTD, lecciones y zonas de riesgo de la bóveda corresponden a la
  tarea. Sin `--project`, es el nombre del repositorio normalizado (p. ej.
  `ecomfy-call-distribution`), no un `default` común que mezclaría repositorios.
- Viaja al WorkItem (`project`), al documento (`projects/<proyecto>/…`) y al
  paquete de revisión, que lo deduce de la ruta del documento, así que se
  conserva al reanudar.
- Una zona de riesgo aplica si su columna Proyecto nombra al proyecto o es `*`
  (ver `0_Brain/schemas/risk_zones.template.md`).

## Estado (`--workdir`, por defecto `<repo>/../<repo>.blackfactory`)

- `wi/`, `gengis/gengis_task/`, `worktrees/`: artefactos de los motores.
- `runs/<WI>.json`: registro de la ejecución (para `bf resume`).
- `retro.json`: contabilidad de `bf retro` (qué observaciones de este repositorio
  ya se procesaron). Las lecciones no viven aquí: están en la bóveda (ver abajo),
  así que borrar el workdir no las pierde.

## Telemetría (`--telemetry`, por defecto `Orchestrator/telemetria/events.jsonl`)

- Un único `events.jsonl` para toda la factoría, ignorado por git: un evento
  por etapa y por invocación de agente (proyecto, rol, agente, resultado,
  duración, tokens), la base para medir intervenciones, ciclos y lead time.
- Vive fuera de los workdirs, que se borran al terminar con un repositorio. No
  es conocimiento, así que tampoco va a la bóveda.
- El `events.jsonl` de un workdir de versiones anteriores se migra solo en la
  siguiente `bf run`, `resume` o `retro` (queda como `events.jsonl.migrado`).

## Integración

- `gate integrate` integra **un solo commit** por tarea (squash), con el título
  del documento y el commit revisado de origen; `--keep-history` conserva los
  commits del anillo.
- Al integrar, cierra el documento de la tarea: añade la evidencia de la
  integración y, en un FTD, lo pasa a `done` con `verified_head` al commit
  integrado.
- Ejecuta primero las pruebas del proyecto (preparan el entorno del worktree de
  la fusión). Lo que falla se repite en copias **limpias** del cambio y de la
  base (nunca en el mismo worktree, cuyo estado heredaría) y se diagnostica:
  **regresión** (falla con el cambio y pasa en la base), **preexistente** (falla
  también en la base) o **intermitente/indeterminada** (no se reproduce en
  limpio). Nada de eso se integra, pero el informe no culpa al cambio de lo que
  no es suyo. Cada comprobación fallida conserva sus líneas de fallo.
- `bf resume` desde una parada en la integración no repite los revisores si la
  aprobación del ciclo sigue valiendo para el código actual.

## Lecciones aprendidas (`bf retro`)

```bash
Orchestrator/bf retro [--vault 0_Brain/vault] <workdir>          # destila las tareas terminadas
Orchestrator/bf retro [--vault 0_Brain/vault] --pin L-003        # o --discard / --activate
```

- `bf retro` recoge observaciones deterministas de las tareas terminadas del
  workdir (QA que falló, con la prueba que falló; entregas fuera de alcance;
  hallazgos corregidos o descartados; y lo que una persona corrigió de lo
  revisado al integrarlo) y un agente barato las agrupa en lecciones
  («cuando X → haz Y»).
  La confianza la calcula bf a partir de la evidencia, no el modelo.
- Las lecciones son conocimiento de la factoría: viven en la bóveda de `0_Brain`,
  en `wiki/bf-lecciones.md` (tabla legible y bloque de datos), y solo se escriben
  con `brain propose` + `apply` (G4, validación OKF y `log.md`). Las rutas de
  perfil de usuario de las observaciones se redactan antes de guardarlas.
- Se comparten entre proyectos: una lección es de «proyecto» hasta que la
  confirma un segundo proyecto y pasa a «global». En cada tarea se inyectan en
  los prompts del chef, del preparador y de los revisores las globales y las del
  propio proyecto con confianza ≥ 0,5 (máximo 6 por rol).
- Las referencias a observaciones llevan el proyecto (`<proyecto>/<tarea>/…`),
  porque dos repositorios pueden tener tareas con el mismo nombre.
- Un `lecciones.json` de versiones anteriores se migra solo a la bóveda en la
  siguiente `bf retro` (queda como `lecciones.json.migrado`).

## Pruebas

`go test ./...` en `Orchestrator/engine` ejecuta la tubería completa con
agentes simulados: triaje, FTD, chunks con comprobación roja, anillo, un
REWORK real dentro del anillo, segundo panel, APPROVE, vía rápida e
integración en `main`.
