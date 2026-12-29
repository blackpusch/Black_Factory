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
│   ├── decide.go    (respuestas de la persona a las decisiones pendientes)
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
convierte cualquier `[x]` suyo en `[ ]`. Tampoco da por tomada una decisión de
la persona. La respuesta del redactor separa dos listas opcionales:

- `open_decisions`: decisiones que no responden el pedido, el repositorio ni
  la bóveda y que cambian lo que verá el usuario, los datos, la seguridad, el
  coste u otro sistema. Forma: «<decisión> — condiciona: <qué depende>». Con
  una basta para que `bf` no construya: promueve el FTD a ASDD (ver
  [Decisiones que aparecen al redactar](#decisiones-que-aparecen-al-redactar)).
- `assumptions`: las demás elecciones, con su motivo. Se ven en `## Scope`
  como «- Supuesto: …» y no detienen la construcción.

Si el redactor escribe en `## Scope` una casilla «- [ ] Decisión: …», marcada
o no, o una entrada de `open_decisions` sin «condiciona», `bf` rechaza la
respuesta y le pide corregirla. Al agotar los reintentos, la corrida falla sin
construir.

### Recomendaciones, supuestos y propuesta en una spec

Cuando `bf` redacta la spec, el redactor recomienda y la persona decide:

- **Recomendaciones.** Bajo cada decisión pendiente hay subviñetas sin casilla:
  `Recomendación`, `Motivo` (con «Depende de la decisión N.» si depende de
  otra) y `Alternativa`, con lo que se pierde al elegirla. Si no se puede
  recomendar con seguridad, `Falta el dato` nombra lo que falta. Una
  recomendación nunca cuenta como resolución.
- **Supuestos.** Las elecciones menores quedan en `## What it must respect`
  como «- Supuesto: …».
- **Propuesta.** Solo si el pedido deja el alcance abierto, `## What the user
  can do` incluye «Propuesta del redactor (lo que no aceptes queda fuera):» con
  un máximo de 12 piezas. Cada una dice si es algo `pedido` o `propuesto` y si
  va en la `primera entrega` o es `recortable`; lo pedido nunca es recortable.
  La decisión «Qué piezas de la propuesta entran» se añade a las pendientes.

### Resolver las decisiones (`spec decide`)

```bash
2_Spec_Writer/spec decide "$spec"
```

Muestra cada decisión pendiente con sus subviñetas y lee una línea:

| Respuesta | Efecto |
| :--- | :--- |
| `sí` | Resuelve con la recomendación y añade «(recomendada)». No se admite si hay `Falta el dato` o no hay recomendación |
| Otro texto | Es la resolución, en una línea y sin casillas, encabezados ni « — ». Se rechaza si contiene datos que G4 no permite |
| Enter | La deja pendiente |

La línea queda en su sitio como `- [x] decisión — resolución`. No cambian el
frontmatter ni las subviñetas. Las respuestas se guardan juntas al terminar, y
al final dice cuántas quedan; puedes repetirlo para las que falten. Exige una
terminal interactiva, igual que `spec approve`, y se niega si la spec ya está
aprobada. **Decidir no aprueba:** después hay que ejecutar `spec approve`.

### Aprobación de una spec ASDD

Ejecuta `spec approve` en una terminal interactiva. Pasa el mismo repositorio
a `approve` y a `gate` para que ambos lean `approver_keys` del
`.blackfactory.json` de `HEAD`. El Orchestrator incluye `--repo` en la parada
ASDD y comprueba la firma al reanudar, antes de crear el plan.

```bash
2_Spec_Writer/spec approve "$spec" --repo "$repo" --by "Ana"
2_Spec_Writer/spec gate "$spec" --repo "$repo"
```

Si hay llaves registradas, confirma con Touch ID. El aviso muestra el id de
la spec y los 12 primeros caracteres de `approval_hash` (SHA-256 del cuerpo
normalizado). `bf-llave` firma esos dos campos completos en el mensaje
`bf-spec-approval-v1`. La CLI verifica la firma ECDSA P-256 antes de guardar
`approval_sig` y `approval_key_id` en el frontmatter. Si cancelas, la spec
queda intacta. El gate completo rechaza una firma ausente, inválida o que
ya no corresponde al contenido. `--content-only` permite revisar el borrador
antes de aprobarlo.

Usa la [preparación de la llave de la Mac](../6_Filtro_de_Riesgo/README.md#firma-con-la-llave-de-la-mac-touch-id).
Compila la versión de `6_Filtro_de_Riesgo/bf-llave` que admite specs.
`spec approve` localiza ese ejecutable a partir del binario de `spec` y usa
`~/.blackfactory/llave/aprobador.llave`. Con `--llave <ejecutable>` puedes
indicar otra ruta al firmante. `spec gate` acepta esa opción por compatibilidad
y verifica solo con las claves públicas de `HEAD`, sin ejecutar el firmante.

Sin `--repo` o sin llaves registradas, `spec approve` exige escribir «aprobar»
y el gate comprueba el hash sin exigir firma. La confirmación escrita evita
aprobaciones accidentales, pero una pseudoterminal puede simularla. En ese
caso la autoría se audita en la revisión humana del PR.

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

### Decisiones que aparecen al redactar

Cuando el redactor de un FTD devuelve `open_decisions`, `bf` lo promueve con
`PromotePending` (`engine/promote.go`), que comparte el código de
`spec promote`. No hay que ejecutar ningún comando. Diferencias:

- Admite varias decisiones y no repite las que el WorkItem ya tenga.
- La nota del WorkItem y la spec dicen que las decisiones aparecieron al
  redactar el FTD, no que contradigan una decisión previa.
- Es reanudable: repetirla tras un corte la termina, con una sola spec y sin
  decisiones duplicadas.

Después `bf` redacta la spec y se detiene en `spec-approval`. La persona
resuelve cada línea de «Open decisions» con `spec decide` y aprueba con
`spec approve`.

## Compilación y uso

```bash
cd 2_Spec_Writer/engine
export CGO_ENABLED=0
go vet ./... && go test -count=1 ./...
go build -o ../spec ./cmd/spec          # Windows: go build -o ..\spec.exe .\cmd\spec

cd ../..
2_Spec_Writer/spec new 1_Intake/work_items/WI-AAAAMMDD-001.md --vault 0_Brain/vault --project mi-proyecto
2_Spec_Writer/spec gate 0_Brain/vault/projects/mi-proyecto/specs/<slug>.md --content-only
2_Spec_Writer/spec decide 0_Brain/vault/projects/mi-proyecto/specs/<slug>.md
2_Spec_Writer/spec approve 0_Brain/vault/projects/mi-proyecto/specs/<slug>.md --repo /ruta/al/proyecto --by "Nombre"
2_Spec_Writer/spec gate 0_Brain/vault/projects/mi-proyecto/specs/<slug>.md --repo /ruta/al/proyecto
```
