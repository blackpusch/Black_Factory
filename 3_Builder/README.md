# Equipo 3: `3_Builder` (Construcción Determinista / `gengis`)

Convierte el documento aprobado de [`2_Spec_Writer`](../2_Spec_Writer/README.md)
en una tarea del anillo [`GengiSWAP`](../GengiSWAP/gengis_swap_common.md):
- el FTD directamente;
- la spec ASDD a través de su plan.

Se construye en un **git worktree aislado** y, al terminar, la evidencia
literal del motor vuelve al documento.

**Estado:** v1 operativa (plan ASDD, tarea gengis con worktree, comprobación
de preparación y vuelta de evidencia).

## Flujo

```text
FTD (gate OK) ─────────────────────────────┐
spec ASDD aprobada ── build plan ── plan ──┤
                                           ▼
                                      build task ──► worktree + rama
                                           │         GengiSWAP/gengis_task/<slug>/ (index.md, chunks/, build.json)
                                           ▼
                     Preparador completa <COMANDO_VERIFICACION> / <PRUEBA_DE_FALLO>
                                           │
                                      build ready ──► gengis plan → check → decide (por chunk)
                                           │
                                      build evidence ──► [x] + ## Evidence en el documento
```

## Estructura

```text
3_Builder/
├── README.md
├── skills/build-ring/SKILL.md
├── engine/                    (módulo Go blackfactory/builder; usa 0_Brain, 1_Intake, 2_Spec_Writer y GengiSWAP como librerías)
│   ├── plan.go      (build plan: plans/<slug>.md en la bóveda)
│   ├── task.go      (build task y build ready: worktree, index.md, chunks, build.json)
│   ├── evidence.go  (build evidence: .ring/state.json → documento)
│   ├── reverify.go  (build reverify: comandos de verificación sobre el HEAD actual, tras correcciones fuera de gengis)
│   ├── completion.go (Completion: ¿terminó la construcción con evidencia válida? Lo usan 4_Revisores y 5_Cycle_Approver)
│   ├── buildtest/   (tarea real construida, solo para tests de otros equipos)
│   └── cmd/build/   (CLI)
└── build                      (binario local; build.exe en Windows; ignorado por .gitignore)
```

## Garantías

- `build plan` exige una spec **aprobada**, con un `approval_hash` que
  coincida con su contenido, y guarda ese hash en el plan
  (`spec_approval_hash`). `build task` y `build evidence` sobre un plan
  comprueban dos cosas, y se niegan si cualquiera falla:
  - que `spec_path` apunte a la spec del plan (mismo id);
  - que esa spec siga aprobada con el mismo contenido. Si se re-aprobó con
    otro, hay que regenerar el plan.
- `build task` exige que el documento pase su gate y que tenga `covers_paths`,
  que se convierten en el `## Alcance` de la tarea. Siempre trabaja en una
  **rama nueva** (`bf/<slug>`, o `--branch`): si la rama ya existe, se niega,
  así que `gengis` nunca hace commits en `main` ni en tu rama actual. Esa rama
  queda registrada en el campo `branch` del documento. No sobrescribe tareas ni
  worktrees existentes, y si algo falla a mitad deshace el worktree, la rama y
  la carpeta temporal.
- `build ready` falla mientras quede algún marcador `<…>` en los campos del
  Preparador (Verificación y Prueba de que puede fallar). Usa el parser real de
  `gengis` (`ParseTaskFromDir`) y replica su validación de chunks, incluidos
  los IDs vacíos o duplicados.
- `build evidence`:
  - solo marca tareas cuyos chunks están `DONE` (QA PASS y `GO_NEXT` del
    `[AUTOR]`), incluidos los subchunks de un `RESPLIT_CHUNK`, y copia la
    evidencia que capturó el motor;
  - identifica cada tarea por texto, comprobación y posición, así que las
    tareas repetidas no se confunden;
  - exige que el documento siga pasando su gate;
  - rechaza evidencia con datos sensibles (G4);
  - falla, en lugar de callar, si un chunk `DONE` no encuentra su tarea (por
    ejemplo, si se editó a mano);
  - puede repetirse sin duplicar nada.
- `Completion` (librería, solo lectura) da la construcción por terminada si el
  documento pasa su gate, la tarea `gengis` está `DONE` y cada chunk tiene QA
  superado, evidencia con código 0 y un commit que está en la rama; además,
  cada tarea del documento debe estar `[x]` con su evidencia. Si no, enumera
  exactamente lo que falta. `5_Cycle_Approver` no aprueba sin ella. También
  exige un worktree limpio y, si hay commits posteriores al último de `gengis`
  (correcciones de un `REWORK`), una reverificación de ese HEAD.
- Los chunks de tarea llevan `*Comprobación roja:*` (`<COMANDO_ROJO>`): un
  comando de verificación que debe fallar sin el cambio (lo ejecuta `gengis
  check`), o `ninguna — motivo`. `build ready` la exige.
- `build.json` guarda el `covers_paths` del documento al crear la tarea;
  `6_Filtro_de_Riesgo` detecta si después se amplía o se reduce.
- `build rework <dir-tarea>` lleva la corrección de un `REWORK` **dentro del
  anillo**: añade un chunk con los hallazgos bloqueantes del ciclo (con sus
  IDs `F-NNN`), cuya verificación son todos los comandos de la tarea, reabre
  la tarea en `.ring/state.json` y lo registra en `build.json`. Es la vía
  preferida; `build reverify` queda para correcciones hechas fuera de gengis.
- `build reverify <dir-tarea>` exige un worktree limpio y guarda los resultados
  del HEAD actual (sin la salida) en `reverify.json`. Con `RunChecksWithKnown`
  reutiliza la primera evidencia de cada comando con código 0 y sin timeout
  si procede del último intento de un chunk en `.ring/state.json` con QA
  aprobado y `CommitRef == HEAD`, y ejecuta los demás con el intérprete de `gengis`.
- `RunChecks` y `RunChecksWithKnown` ejecutan cada comando como máximo una
  vez por llamada, en orden de primera aparición. La
  comparación es exacta tras quitar los espacios de los extremos con
  `strings.TrimSpace`. Cada entrada conserva su chunk, su comando y su posición.
  Las repeticiones reciben el mismo código de salida, las líneas de fallo, el
  indicador de truncado y la salida, con `Reused=true` (`"reused": true` en JSON).
  `gate integrate` las marca con « (reutilizado)» en `integration.md`. Si el
  comando falla, se diagnostica una vez y se copian el diagnóstico y su nota
  a todas las repeticiones.
- Los tests incluyen una ejecución de punta a punta con el anillo real de
  `gengis`: `PlanTask`, `CheckChunk` y `DecideChunk` sobre un worktree.

## Compilación y uso

```bash
cd 3_Builder/engine
export CGO_ENABLED=0
go vet ./... && go test -count=1 ./...
go build -o ../build ./cmd/build        # Windows: go build -o ..\build.exe .\cmd\build

cd ../..
3_Builder/build plan 0_Brain/vault/projects/<p>/specs/<slug>.md                    # solo ASDD
3_Builder/build task 0_Brain/vault/projects/<p>/ftd/<slug>.md --repo /ruta/al/repo [--branch bf/otra] [--from <rama>]   # --from: partir del trabajo de un FTD promovido
3_Builder/build ready GengiSWAP/gengis_task/<slug>
GengiSWAP/gengis plan GengiSWAP/gengis_task/<slug> --root "$PWD/GengiSWAP"
3_Builder/build evidence GengiSWAP/gengis_task/<slug>
3_Builder/build reverify GengiSWAP/gengis_task/<slug>     # tras corregir fuera de gengis (REWORK)
```
