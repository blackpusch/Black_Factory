# Black Factory Blueprint — Software Factory sobre GengiSWAP & RSC

Repositorio oficial: `https://github.com/blackpusch/Black_Factory`

## System Overview

**Black Factory** es una factoría de software repetible, auditable y paralelizable que combina la metodología de arnés de **`ericrisco/rsc-harness`** (*Open Knowledge Format*, `constitution.md`, `AGENTS.md`, `SKILL.md` progresivos y carriles `ASDD`/`SDD`, `FTD`, `TDD`) con el motor determinista de **`GengiSWAP` (`gengis`)** (*las reglas las hace cumplir el motor, no la buena voluntad de ningún modelo*).

## Núcleos (CORE)

- [GengiSWAP](GengiSWAP/README.md) (activo) es el primer núcleo, del que nació Black Factory. Ejecuta los chunks de forma determinista.
- [BCSX](BCSX/README.md) (activo) define la ley de calidad de producto y de producción.
- [IRIS CORE](IRIS/README.md) (en construcción) es el ojo de Black Factory para la interfaz y la experiencia de usuario (UI/UX). Su motor óptico determinista, `iris-optics` (I2), ya mide capturas; el enganche a `4_Revisores` llega en I4.
- [BASTION-CORE](BASTION/README.md) (v0) es el núcleo de seguridad: gitleaks, opengrep y trivy, con versión fija, escanean los archivos cambiados de cada tarea en los repositorios que lo activan (`"bastion": true`).
- **Quality** es una idea en definición.

## Subdirectories & System Boundaries

- `0_Brain`: [./0_Brain/README.md](./0_Brain/README.md) — Memoria persistente (*The Brain*): estándar OKF/RSC + motor Go `brain.exe` con índice SQLite FTS5, validación `G4`/enlaces, detección de *drift* Git y gobernanza criptográfica Ed25519.
- `1_Intake`: [./1_Intake/README.md](./1_Intake/README.md) — Recepción y normalización de incidencias/peticiones (`WorkItem`) y triaje de carril (`ASDD` / `FTD`).
- `2_Spec_Writer`: [./2_Spec_Writer/README.md](./2_Spec_Writer/README.md) — Generación de especificaciones técnicas consultando obligatoriamente `0_Brain` antes de construir.
- `3_Builder`: [./3_Builder/README.md](./3_Builder/README.md) — Construcción y remediación bajo TDD en ramas/worktrees aislados, integrando el anillo determinista de `GengiSWAP/` (`gengis`).
- `4_Revisores`: [./4_Revisores/README.md](./4_Revisores/README.md) — Subagentes independientes con contexto limpio (Seguridad, Calidad/Arquitectura vs Brain + G5, UX/Flujo, UI).
- `5_Cycle_Approver`: [./5_Cycle_Approver/README.md](./5_Cycle_Approver/README.md) — Consolidación de reportes de revisores y rebote estructurado hacia `3_Builder` hasta un límite de ciclos.
- `6_Filtro_de_Riesgo`: [./6_Filtro_de_Riesgo/README.md](./6_Filtro_de_Riesgo/README.md) — Compuerta híbrida (reglas deterministas en Go + clasificador) entre vía rápida de bajo riesgo y PR con aprobación humana `[AUTOR]` para cambios críticos (`G3`, BD, auth, core).
- `Docs`: [./Docs/BLACK_FACTORY_BRAIN.md](./Docs/BLACK_FACTORY_BRAIN.md) — Documentación técnica transversal de arquitectura y protocolos ([`PROYECTO_TUNGSTENO.md`](./Docs/PROYECTO_TUNGSTENO.md)).
- `IRIS`: [./IRIS/README.md](./IRIS/README.md) — Ojo de UI/UX: `iris-optics` mide capturas `iris-capture/1` (tinta, APCA, retícula, φ, `visual_dna`, diff y SSIM) sin red ni modelos.
- `GengiSWAP`: [./GengiSWAP/README.md](./GengiSWAP/README.md) — Núcleo de ejecución determinista por chunks (`gengis.exe`), protocolos v2 y plantillas canónicas.

1. [`0_Brain/`](0_Brain/README.md) — Memoria persistente (*The Brain*): estándar OKF/RSC + motor Go `brain` (`brain.exe` en Windows) con índice SQLite FTS5, validación `G4`/enlaces, detección de *drift* Git y servidor MCP `stdio` (`brain mcp`). Bajo **Opción i**, `0_Brain/vault/` permanece *untracked* en `.gitignore`.
2. [`1_Intake/`](1_Intake/README.md) — Recepción y normalización de incidencias/peticiones (`WorkItem`) y triaje de carril (`ASDD` / `FTD`).
3. [`2_Spec_Writer/`](2_Spec_Writer/README.md) — Generación de especificaciones técnicas consultando `0_Brain` antes de construir.
4. [`3_Builder/`](3_Builder/README.md) — Construcción y remediación bajo TDD en ramas/worktrees aislados, integrando el anillo determinista de **`GengiSWAP/` (`gengis`)**.
5. [`4_Revisores/`](4_Revisores/README.md) — Subagentes independientes con contexto limpio (Seguridad, Calidad/Arquitectura vs Brain + G5, UX/Flujo, UI).
6. [`5_Cycle_Approver/`](5_Cycle_Approver/README.md) — Consolidación de reportes de revisores y rebote estructurado hacia `3_Builder` hasta un límite de ciclos.
7. [`6_Filtro_de_Riesgo/`](6_Filtro_de_Riesgo/README.md) — Compuerta híbrida (reglas deterministas en Go + clasificador) entre vía rápida de bajo riesgo y PR con aprobación humana `[AUTOR]` para cambios críticos (`G3`, BD, auth, core).

---

## Global Invariants

- **Reglas Globales G1–G6 innegociables:**
  - **G1 (Evidencia Literal):** registrar comando ejecutado, código de salida y salida literal en reportes de ejecución.
  - **G2 (Trazabilidad):** respetar encabezados de ubicación y formatos estándar para diagramas y artefactos generados.
  - **G3 (Integridad de Datos):** prohibida la mutación directa de bases de datos productivas; toda prueba se ejecuta en entornos efímeros aislados.
  - **G4 (Cero Fugas de Secretos):** escaneo determinista regex de secretos, tokens, llaves privadas PEM/SSH, rutas de usuarios y correos sensibles.
  - **G5 (Rigor Técnico):** citar `archivo:línea` reales verificables y separar hechos observados de hipótesis.
  - **G6 (Principio de Parada):** detenerse y solicitar confirmación al `[AUTOR]` ante cualquier ambigüedad, enlace roto o violación de alcance.
- **Gobernanza Criptográfica:** Toda alteración de documentos nucleares (`constitution.md`, `wiki/risk_zones.md`) exige firma Ed25519 del `[AUTOR]` y diario transaccional fail-closed (`.brain-journal.json`).
- **Aislamiento de Alcance (*Scope*):** Restricción estricta de rutas modificables (`CanModify`), lectura exclusiva (`ReadOnly`) y bloqueo total (`Forbidden`) con reversión automática en caso de violación.

## Global Side Effects

- **Persistencia e Índices:** Creación y actualización de bases de datos SQLite FTS5 locales (`.index/brain.db`) y control de concurrencia mediante cerrojo de SO (`.brain.lock`).
- **Trazabilidad Inmutable:** Registro append-only de eventos en `GengiSWAP/gengis_global_log.md` y `0_Brain/vault/log.md`.
- **Control de Versiones:** Automatización de `git commit`, `git stash` y `git revert` aislada por tarea o chunk en ramas dedicadas.

---

## Núcleo `GengiSWAP/` (`gengis`) y Separación Operativa

- `GengiSWAP/`: Protocolos v2 (`gengis_swap_common.md`, `gengis_swap_prep_protocol.md`, `gengis_swap_chef_protocol.md`), plantillas `v1` (`templates/`) y motor determinista en Go (`GengiSWAP/engine/`, módulo `gengiswap/ring`, admite Go 1.24).
- **Versión de Go:** el resto de módulos y la CI usan **Go 1.26**. El `go.work` de la raíz agrupa los módulos `*/engine` y `pkg/bfcore` para compilar y probar contra el código local sin depender de los `replace`.
- [`Docs/PROYECTO_TUNGSTENO.md`](Docs/PROYECTO_TUNGSTENO.md): Referencia técnica del motor `gengis`.
- **Artefactos privados / locales (ignorados en `.gitignore`):**
  - `0_Brain/vault/`, `0_Brain/brain` (`brain.exe` en Windows) y archivos `*.db` (`Opción i`).
  - `GengiSWAP/gengis` (`gengis.exe` en Windows) y `GengiSWAP/gengis_global_log.md`.
  - Carpeta externa de datos (`<DIR_TAREA>`, ver [`gengis_swap_common.md`](GengiSWAP/gengis_swap_common.md)) para tareas activas/archivadas (`gengis_task/`) y respaldos: p. ej. `C:\Desarrollo\GengiSWAP_data\` en Windows o `$HOME/Desarrollo/GengiSWAP_data/` en macOS/Linux.

### Verificación y Compilación de `GengiSWAP` en Windows (`gengis.exe`)

```powershell
Set-Location "C:\Black Factory\GengiSWAP\engine"
go vet ./...
go test -count=1 ./...
go build -o ..\gengis.exe .\cmd\gengis
```

*(Nota: en entornos Windows sin pila de red activa, `TestShellRunnerWaitDelay` puede omitirse con `-skip TestShellRunnerWaitDelay`.)*

### Uso rápido de `gengis` desde `Black Factory` en Windows (`gengis.exe`)

```powershell
& "C:\Black Factory\GengiSWAP\gengis.exe" status "C:\Desarrollo\GengiSWAP_data\gengis_task\<ID>" --root "C:\Black Factory\GengiSWAP"
```

### macOS / Linux

Para comprobar los once módulos (incluidos `pkg/bfcore` e `IRIS/optics`) de una vez desde la raíz (gracias a `go.work`):

```bash
CGO_ENABLED=0 go vet ./pkg/bfcore/... ./GengiSWAP/engine/... ./0_Brain/engine/... ./1_Intake/engine/... ./2_Spec_Writer/engine/... \
  ./3_Builder/engine/... ./4_Revisores/engine/... ./5_Cycle_Approver/engine/... ./6_Filtro_de_Riesgo/engine/... ./Orchestrator/engine/... ./IRIS/optics/...
```

Los motores son multiplataforma (`runner_unix.go` ejecuta los comandos de verificación con `sh -c`). En Unix los binarios se compilan sin extensión (`GengiSWAP/gengis`, `0_Brain/brain`, ambos ignorados en `.gitignore`):

```bash
cd "$HOME/projects/Black_Factory/GengiSWAP/engine"
go vet ./... && go test -count=1 ./...
go build -o ../gengis ./cmd/gengis

cd "$HOME/projects/Black_Factory/0_Brain/engine"
export CGO_ENABLED=0
go vet ./... && go test -count=1 ./...
go build -o ../brain ./cmd/brain

# Uso
"$HOME/projects/Black_Factory/GengiSWAP/gengis" status "$HOME/Desarrollo/GengiSWAP_data/gengis_task/<ID>" --root "$HOME/projects/Black_Factory/GengiSWAP"
"$HOME/projects/Black_Factory/0_Brain/brain" init-vault --vault "$HOME/projects/Black_Factory/0_Brain/vault" --schemas "$HOME/projects/Black_Factory/0_Brain/schemas"
```

> `gengis` ejecuta cada `Comando de Verificación` con el intérprete del sistema donde corre: `sh -c` en macOS/Linux y `cmd.exe /S /C` en Windows. El comando de cada chunk debe ser válido para ese intérprete (p. ej. `grep -q LISTO app.txt` en macOS/Linux, `findstr LISTO app.txt` en Windows). Ver [`gengis_swap_common.md`](GengiSWAP/gengis_swap_common.md#motor-gengis).

## Orquestador

[`Orchestrator/`](Orchestrator/README.md) — `bf`: ejecuta la tubería completa con un agente por rol (Claude, ChatGPT/Codex, Antigravity/Gemini), con revisores de otra familia de modelos que el constructor.

## Medición de la factoría

`bf` deja telemetría en `Orchestrator/telemetria/events.jsonl` (ignorada por git) y, con ella, una línea base de la propia factoría:

- **`task_closed`**: un evento por tarea cerrada (integrada, abortada, escalada o abandonada) con horas, intentos de QA, ciclos de revisión, ruta del gate y coste. Se consulta con `bf stats --tasks`.
- **Trailer `Work-Item`**: cada commit integrado lleva `Work-Item: WI-…` y enlaza el código con su tarea.
- **Corridas abandonadas**: `bf check` y `bf stats` marcan como `abandoned` las corridas sin actividad durante `stale_after_days` (3 por defecto). `bf resume` las recupera.
- **Defectos post-integración**: `bf stats --post-integrate [--by-file]` cuenta los `fix:`/`hotfix:`/`revert:` que tocan las líneas de una tarea (±3) en los 14 días siguientes.
- **[Pendientes](Orchestrator/README.md)** — Al integrar una tarea aprobada, `bf` guarda las notas P2/P3 en la bóveda. `bf pendientes` lista las abiertas y `bf check` muestra el total.
- **Retro automática**: tras integrar, `bf` extrae lecciones a `0_Brain/vault/wiki/bf-lecciones.md` (`--no-retro` la omite).

Detalle en [`Orchestrator/README.md`](Orchestrator/README.md).

## Calidad del propio Black Factory

El CI corre en cada push y además una vez al día: tests en Linux y Windows, `-race`, `staticcheck`, `govulncheck` y fuzzing con corpus persistente. Si la corrida diaria falla, abre un issue `mantenimiento`. Detalle en [`Docs/CI.md`](Docs/CI.md).
