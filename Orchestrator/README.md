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

## Agentes por rol (`workflows/models.json`)

| Rol | Proveedor por defecto | Qué hace |
| :--- | :--- | :--- |
| `intake` | `claude` | Rellena los campos del agente del WorkItem |
| `spec` | `claude` | Redacta el FTD (o la spec ASDD y su plan) |
| `prep` | `claude` | Completa verificación, comprobación roja y prueba de fallo de los chunks |
| `chef` | `codex` (ChatGPT) | Implementa cada chunk en el worktree |
| `reviewer:quality` / `reviewer:ux` | `agy` (Antigravity/Gemini) | Revisión sin contexto previo |
| `reviewer:security` / `reviewer:ui` | `claude` | Revisión sin contexto previo |

Con `enforce_distinct_reviewer_family`, ningún revisor puede ser de la misma
familia de modelos que el constructor (Anthropic, OpenAI, Google): `bf check`
lo comprueba. Cada CLI se invoca en modo no interactivo:
`claude -p` (`acceptEdits` o solo lectura), `codex exec` (`workspace-write` o
`read-only`), `agy -p` (`accept-edits` o `plan`). Los revisores siempre van en
solo lectura y en paralelo.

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

## Estado y telemetría (`--workdir`, por defecto `<repo>/../<repo>.blackfactory`)

- `wi/`, `gengis/gengis_task/`, `worktrees/`: artefactos de los motores.
- `runs/<WI>.json`: registro de la ejecución (para `bf resume`).
- `events.jsonl`: un evento por etapa y por invocación de agente (rol, agente,
  resultado, duración): la base para medir intervenciones, ciclos y lead time.

## Pruebas

`go test ./...` en `Orchestrator/engine` ejecuta la tubería completa con
agentes simulados: triaje, FTD, chunks con comprobación roja, anillo, un
REWORK real dentro del anillo, segundo panel, APPROVE, vía rápida e
integración en `main`.
