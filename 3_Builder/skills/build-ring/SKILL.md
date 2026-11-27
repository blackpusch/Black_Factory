---
name: build-ring
description: Convertir un FTD o una spec ASDD aprobada en una tarea del anillo GengiSWAP (plan, worktree y chunks), construir con gengis y devolver la evidencia literal del motor al documento.
---

# Skill `build-ring` (Equipo `3_Builder`)

## Cuándo usarla

Cuando `2_Spec_Writer` entrega un documento que pasa `spec gate` (sin
`--content-only`):
- un FTD;
- una spec ASDD **aprobada por una persona**.

## Comandos (`build`; `build.exe` en Windows)

```text
3_Builder/build plan <spec.md>                                  (solo ASDD)
3_Builder/build task <ftd.md|plan.md> --repo <repo destino> [--branch B] [--tasks-root D] [--worktree-root W]
3_Builder/build ready <dir-tarea>
3_Builder/build evidence <dir-tarea>
```

Códigos de salida: `0` ok, `1` error o no listo, `2` uso incorrecto.

## Procedimiento

1. **Solo ASDD: plan.** `build plan <spec>` crea
   `<vault>/projects/<proyecto>/plans/<slug>.md`. Rellena:
   - `## Approach`: cómo se construye;
   - `## Tasks`: una línea por tarea, en orden, con el formato
     `- [ ] tarea — comprobación`.

   El plan debe pasar `spec gate <plan>`. El plan queda ligado a la aprobación
   vigente de la spec. Si la spec cambia, `build task` se niega. Si se
   re-aprueba con otro contenido, regenera el plan con `build plan`.
2. **Tarea GengiSWAP.** `build task <ftd|plan> --repo <repo>` hace lo
   siguiente:
   - crea un **git worktree** en una **rama nueva** (`bf/<slug>`, o
     `--branch`); si la rama ya existe, se niega. El repo principal no se toca y
     la rama queda en el campo `branch` del documento;
   - crea `<tasks-root>/<slug>/` con `index.md` (alcance = `covers_paths`,
     destino = el worktree, trazabilidad hacia el documento), un chunk por
     tarea pendiente más un chunk final de integración, y `build.json`.
3. **Rol Preparador** (`GengiSWAP/gengis_swap_prep_protocol.md`). Completa en
   cada chunk:
   - `<COMANDO_VERIFICACION>`: un comando válido para el intérprete del
     sistema, según el contrato de `gengis_swap_common.md`;
   - `<PRUEBA_DE_FALLO>`: qué cambio haría que el comando salga con código
     distinto de 0.

   Después ejecuta `build ready <dir-tarea>` hasta que diga «lista».
4. **Anillo.** `gengis plan <dir-tarea> --root <RAIZ_GENGISWAP>`: la persona
   aprueba el plan. Por cada chunk, el Chef implementa en el worktree (TDD) y
   después se ejecutan `gengis check` y `gengis decide` (`GO_NEXT`,
   `RETRY_CHUNK`, …), según los protocolos de GengiSWAP.
5. **Evidencia.** `build evidence <dir-tarea>` marca `[x]` las tareas cuyos
   chunks están `DONE` y añade a `## Evidence` el comando, el código de salida,
   el intento y el commit que registró el motor. Puede repetirse sin duplicar
   nada. Falla si el documento ya no pasa su gate, si la evidencia contiene
   datos sensibles (G4) o si un chunk `DONE` no encuentra su tarea. No edites
   las tareas del documento mientras la construcción está en curso.
6. Comprueba que el documento sigue pasando `spec gate` y entrega a
   `4_Revisores`.

## Si el código contradice una decisión previa

Si al leer el código o 0_Brain descubres que el FTD contradice una decisión ya
registrada (permisos, contratos, datos restringidos…), **detente**: no lo
resuelvas por tu cuenta ni amplíes el alcance. Promueve el FTD con `spec
promote` (skill `spec-write`): conserva el WorkItem y el trabajo hecho, y el
autor recibe una pregunta concreta. Tras aprobar la spec y generar el plan,
construye con `build task <plan> --repo R --from <prior_branch>` desde la
rama principal (la tarea nueva lleva el sufijo `-asdd`).

## Reglas

- No marques tareas `[x]` a mano ni escribas evidencia que no venga del motor
  (G1).
- No crees la tarea si el documento no pasa su gate. `build` lo comprueba.
- El código se escribe solo en el worktree y dentro de `## Alcance`. `gengis`
  hace un commit por entrega y revierte lo que quede fuera.
