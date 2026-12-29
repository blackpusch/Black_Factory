---
name: spec-write
description: A partir de un WorkItem triado (FTD o ASDD), generar y redactar el documento FTD o la spec ASDD en la bóveda de 0_Brain, pasar su gate determinista y, en ASDD, obtener la aprobación humana.
---

# Skill `spec-write` (Equipo `2_Spec_Writer`)

## Cuándo usarla

Cuando `1_Intake` entrega un WorkItem con `status: triaged` y `lane: FTD` o
`lane: ASDD`. Los carriles CONSULTA y ACLARAR no pasan por aquí.

## Comandos (`spec`; `spec.exe` en Windows)

```text
2_Spec_Writer/spec new <WorkItem.md> --vault 0_Brain/vault [--project <proyecto>] [--author A] [--branch B]
2_Spec_Writer/spec gate <doc.md> [--content-only] [--json]
2_Spec_Writer/spec decide <spec.md>                       ← SOLO lo ejecuta una persona
2_Spec_Writer/spec approve <spec.md> --by "<persona>"     ← SOLO lo ejecuta una persona
```

Códigos de salida: `0` ok, `1` error o gate fallido, `2` uso incorrecto. Sin
`--author` ni `--branch`, se toman `git config user.name` y la rama actual.

## Procedimiento

1. **Read-Before-Act**: aplica la skill `brain-query` sobre las rutas del
   WorkItem (`covers_paths`) y consulta `constitution.md`, `risk_zones.md` y
   las specs o FTD previos del proyecto.
2. **Generar el esqueleto** con `spec new`:
   - FTD → `<vault>/projects/<proyecto>/ftd/<slug>.md`;
   - ASDD → `<vault>/projects/<proyecto>/specs/<slug>.md`.

   La petición original queda citada en un bloque fenced; no cuenta como
   contenido propio de ninguna sección.
3. **Redactar** según el carril.

   **FTD** (*Fast-Track Development*):
   - `## Intent`: qué cambia y por qué merece la pena.
   - `## Scope`: qué entra y qué queda explícitamente fuera. Si el WorkItem
     dejó decisiones independientes, aparecen aquí como `- [ ] Decisión: …`:
     resuélvelas con el usuario (`- [x] Decisión: … — resolución`) antes de
     construir. No añadas casillas de decisión tuyas: `bf` las rechaza.
   - Decisiones que encuentres al redactar. Es **decisión de la persona** si no
     la responden el pedido, el repositorio ni la bóveda y además cambia lo que
     verá el usuario, los datos, la seguridad, el coste u otro sistema: no la
     tomes. Con `bf`, devuélvela en `open_decisions` («<decisión> — condiciona:
     <qué depende>»); el FTD pasa a ASDD y se detiene en la aprobación de la
     spec. Sin `bf`, pregunta al usuario. Lo demás es un **supuesto**: va en
     `assumptions` con su motivo y queda en `## Scope` como `- Supuesto: …`.
   - `## Checklist`: una línea por tarea,
     `- [ ] tarea — comprobación que la demuestra`.
   - `## Evidence`: se rellena durante la construcción. Una tarea solo se marca
     `[x]` con su comprobación observada; lo no ejecutado se escribe como «not
     executed».
   - `## Next`: el siguiente paso único.

   **ASDD** (*Agent Spec-Driven Development*). La spec responde las cuatro
   preguntas:
   - `## What the user can do`;
   - `## Expected result`, con una línea `Reference: …` que apunte a la
     referencia aprobada por el humano (captura, boceto o respuesta de API
     esperada);
   - `## What it must respect`: decisiones previas, specs y comportamiento
     existente;
   - `## How it proves it`: pruebas de aceptación y evidencia que quedará.

   Además, `## Out of scope`, y en `## Open decisions` cada decisión heredada
   del WorkItem debe quedar resuelta (`- [x] decisión — resolución`). Si no
   puedes resolver una, pregunta al usuario; no la inventes.

   Ayuda a decidir sin decidir por la persona:
   - **Recomienda** en cada decisión pendiente, con subviñetas sin casilla:
     `  - Recomendación: …`, `  - Motivo: …` y `  - Alternativa: … (se pierde:
     …)`. Piensa en quién usa el resultado, qué recibe de verdad y qué puede
     fallar. Si depende de otra decisión, dilo en el motivo y sé coherente con
     ella. Si te falta un dato, nómbralo en `  - Falta el dato: …`; no lo
     inventes.
   - Anota las elecciones menores como `- Supuesto: …` en `## What it must
     respect`, con su motivo.
   - **Propón** solo si el pedido deja el alcance abierto: hasta 12 piezas en
     `## What the user can do`, separando lo pedido de lo propuesto y la primera
     entrega de lo recortable. No amplíes un pedido concreto.

   Con `bf`, todo esto va en los campos de la respuesta JSON y `bf` lo escribe.
4. **Pasar el gate**:
   - FTD: `spec gate <doc>` debe dar OK antes de entregar a `3_Builder` (al
     principio, con al menos una tarea en la Checklist).
   - ASDD: si quedan decisiones pendientes, **pide al usuario** que ejecute
     `spec decide <spec>` en su terminal: «sí» acepta la recomendación, otro
     texto es su decisión y Enter la deja pendiente. Con todas resueltas,
     `spec gate <spec> --content-only` debe dar OK. Después, **pide al
     usuario** que ejecute `spec approve <spec> --by "<su nombre>"` en su
     terminal.
5. **Entregar a `3_Builder`** solo si `spec gate <doc>` (sin `--content-only`)
   da OK.

## Promoción durante la construcción

Si `3_Builder` descubre que el FTD contradice una decisión registrada en
0_Brain, detén la construcción y ejecuta `spec promote` (ver README) con la
decisión concreta («— condiciona: …») y la referencia a la decisión previa.
Después completa la spec, pregunta al autor solo esa decisión y sigue el
carril ASDD (`spec approve`, `build plan`, `build task --from <prior_branch>`).

## Reglas

- **Nunca ejecutes `spec decide`**: las decisiones las toma la persona. Una
  recomendación no es una resolución.
- **Nunca ejecutes `spec approve`**, ni lo simules con una pseudo-terminal, ni
  edites los campos de aprobación. La aprobación de un agente no cuenta como la
  de un humano. El motor exige una terminal interactiva y que se escriba
  «aprobar», y liga la aprobación al contenido (`approval_hash`): si cambias la
  spec después de aprobada, el gate falla y hay que volver a pedir la
  aprobación.
- No edites a mano `status`, `approved_by`, `approved_at`, `approval_hash` ni
  `decisions_seeded`. Las tareas y decisiones siguen el formato
  «- [ ] texto — comprobación/resolución».
- **G4:** el gate rechaza secretos, tokens, cadenas de conexión y rutas
  personales.
- Los documentos viven en la bóveda privada de `0_Brain` (fuera de Git) y
  deben seguir pasando `brain verify`.
