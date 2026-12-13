# Equipo 2: `2_Spec_Writer` (Generación de Especificaciones)

A partir de un WorkItem triado por [`1_Intake`](../1_Intake/README.md), genera
el documento de su carril en la bóveda de [`0_Brain`](../0_Brain/README.md):

- **FTD** (*Fast-Track Development*): un documento por cambio.
- **ASDD** (*Agent Spec-Driven Development*): una spec que aprueba una persona
  antes del plan.

Los formatos siguen `ericrisco/rsc-harness`
([`skills/ftd`](https://github.com/ericrisco/rsc-harness/blob/main/skills/ftd/SKILL.md),
[`skills/asdd`](https://github.com/ericrisco/rsc-harness/blob/main/skills/asdd/SKILL.md)),
con los encabezados en inglés.

**Estado:** v1 operativa (generación, gate determinista, aprobación humana y
promoción de FTD a ASDD). El plan y las tareas de ASDD los genera
[`3_Builder`](../3_Builder/README.md) (`build plan` y `build task`).

## Estructura

```text
2_Spec_Writer/
├── README.md
├── skills/spec-write/SKILL.md   (procedimiento del agente)
├── engine/                      (módulo Go blackfactory/specwriter; usa 0_Brain y 1_Intake como librerías)
│   ├── doc.go       (esqueletos FTD / spec a partir del WorkItem)
│   ├── gate.go      (gate determinista y aprobación)
│   └── cmd/spec/    (CLI)
└── spec                         (binario local; spec.exe en Windows; ignorado por .gitignore)
```

Documentos generados (bóveda privada, fuera de Git):

- `0_Brain/vault/projects/<proyecto>/ftd/<slug>.md`
- `0_Brain/vault/projects/<proyecto>/specs/<slug>.md`

## Gate

| Documento | Requisitos |
| :--- | :--- |
| FTD | `## Intent`, `## Scope` y `## Next` con contenido propio; al menos una tarea en `## Checklist`, cada una con «— comprobación»; las tareas `[x]` exigen `## Evidence`; `status: done` exige todas las tareas completadas. Las decisiones independientes heredadas del WorkItem viajan a `## Scope` como `- [ ] Decisión: …` y deben quedar resueltas (`- [x] Decisión: … — resolución`) |
| Spec ASDD | Las 4 respuestas (`What the user can do`, `Expected result` con `Reference: …`, `What it must respect`, `How it proves it`) y `Out of scope`. En `Open decisions`, todas resueltas con «— resolución» y sin borrar las heredadas del WorkItem (`decisions_seeded`). Las que condicionan algo se siembran como `- [ ] decisión (condiciona: …)`; el «— condiciona: …» del WorkItem no cuenta como resolución. Sin `--content-only`, además `status: approved` con `approved_by`, `approved_at` y un `approval_hash` que coincide con el contenido actual |
| Ambos | Frontmatter OKF válido para `brain verify`, sin enlaces relativos rotos y sin violaciones G4 |

La petición original citada (en un bloque fenced) no cuenta como contenido
propio de ninguna sección.

**Decisiones en un FTD.** Solo una persona resuelve las decisiones heredadas
del WorkItem (`- [ ] Decisión: …`). Un agente no puede marcar casillas: `bf`
convierte cualquier `[x]` suyo en `[ ]`. Si el agente escribe en `## Scope`
sus propias líneas «- [ ] Decisión: …», `bf` las guarda como viñetas
«- Decisión tomada: …». Así no se confunden con las heredadas, no bloquean el
gate y no se acumulan entre reintentos.

**Aprobación.** `spec approve` solo funciona en una terminal interactiva y
exige escribir «aprobar». Es una barrera contra aprobaciones accidentales de un
agente, **no un control de seguridad**: un agente podría simularla con una
pseudo-terminal. Lo que el motor sí garantiza es que la aprobación queda
ligada al contenido aprobado (`approval_hash`, SHA-256 del cuerpo):
- cualquier cambio posterior la invalida en `spec gate`;
- una edición manual del frontmatter sin un hash válido no pasa el gate.

La autoría real de la aprobación se audita en la revisión humana del PR.

## Promoción de FTD a ASDD (`spec promote`)

Un FTD puede descubrir durante la construcción que el cambio contradice una
decisión ya registrada en 0_Brain (por ejemplo, añadir una columna que el Brain
restringe a ciertos roles). Entonces no se reinicia: se **promueve**.

```text
2_Spec_Writer/spec promote <ftd.md> --workitem <WI.md> \
  --decision "Quién puede ver el margen — condiciona: el filtro de la consulta y las pruebas por rol" \
  --contradicts "wiki/decisiones.md: solo finanzas ve márgenes"
```

- Conserva el **mismo WorkItem**: le añade la decisión y una nota de triaje, y
  lo vuelve a triar con el motor de `1_Intake` (debe dar ASDD).
- Crea la spec con ese WorkItem y lleva a ella, **citados** (en bloques
  fenced), el Intent del FTD, la decisión contradicha («What it must
  respect») y las tareas hechas con su evidencia («How it proves it»), además
  de la rama con el trabajo previo (`prior_branch`). Lo citado es contexto:
  el autor sigue teniendo que escribir el contenido de cada sección.
- El autor recibe una pregunta concreta: la decisión sembrada en «Open
  decisions», que debe resolverse antes de `spec approve`.
- El FTD queda con `status: promoted` y `promoted_to`; su gate falla, así que
  ya no se construye desde él.
- El plan de la spec se construye con `build task <plan> --from
  <prior_branch>` desde la rama principal: la rama nueva parte del trabajo
  previo y la revisión cubre también ese trabajo. Con `--from`, la rama, el
  worktree y la tarea llevan el sufijo `-asdd` para no chocar con los del FTD
  (cuyo worktree y tarea se pueden retirar; su rama se conserva).

El tamaño nunca justifica una promoción; solo una decisión que condiciona algo.

## Compilación y uso

```bash
cd 2_Spec_Writer/engine
export CGO_ENABLED=0
go vet ./... && go test -count=1 ./...
go build -o ../spec ./cmd/spec          # Windows: go build -o ..\spec.exe .\cmd\spec

cd ../..
2_Spec_Writer/spec new 1_Intake/work_items/WI-AAAAMMDD-001.md --vault 0_Brain/vault --project mi-proyecto
2_Spec_Writer/spec gate 0_Brain/vault/projects/mi-proyecto/specs/<slug>.md --content-only
2_Spec_Writer/spec approve 0_Brain/vault/projects/mi-proyecto/specs/<slug>.md --by "Nombre"   # lo ejecuta una persona
```
