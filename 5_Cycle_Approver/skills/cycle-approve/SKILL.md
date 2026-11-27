---
name: cycle-approve
description: Consolidar el panel de 4_Revisores con el motor `cycle` y decidir entre aprobar hacia 6_Filtro_de_Riesgo, devolver feedback a 3_Builder o escalar a una persona al agotar los ciclos.
---

# Skill `cycle-approve` (Equipo `5_Cycle_Approver`)

## Cuándo usarla

Cuando `review status <dir-tarea>` dice «panel completo: true».

## Comandos (`cycle`; `cycle.exe` en Windows)

```text
5_Cycle_Approver/cycle decide <dir-tarea> [--max-cycles N]
5_Cycle_Approver/cycle status <dir-tarea>
```

Códigos de salida: `0` APPROVE, `3` REWORK, `4` ESCALATE, `5` INCOMPLETE,
`1` error, `2` uso incorrecto.

## Procedimiento

1. Ejecuta `cycle decide`. El máximo de ciclos (`--max-cycles`, por defecto 3)
   se fija en la primera decisión de la tarea y no se puede cambiar después.
2. Según el veredicto:
   - **APPROVE:** entrega la tarea a `6_Filtro_de_Riesgo`.
   - **REWORK:** entrega `<dir-tarea>/cycle/cycle-NN.md` a `3_Builder`. El
     constructor ejecuta `build rework` (chunk de corrección dentro del
     anillo de gengis), corrige, cierra el chunk con `gengis check` y
     `gengis decide`, ejecuta `build evidence` y se vuelve a `review packet`, al panel completo y a
     `cycle decide`.
     Tras corregir, registra el resultado de cada hallazgo bloqueante con
     `cycle outcome <dir-tarea> <F-NNN> --status fixed --evidence "<commit y
     test>"`. Si no es un defecto, usa `false`, `intentional` o `irrelevant`
     con la justificación: si el panel lo vuelve a señalar, decide una persona.
   - **INCOMPLETE:** la construcción no terminó. Completa lo que lista
     `cycle/incomplete.md` (chunks con `gengis`, `build evidence`), regenera
     el paquete, repite el panel si el nivel lo exige y vuelve a decidir.
   - **ESCALATE:** detente e informa a la persona responsable con el informe
     del ciclo. No sigas corrigiendo por tu cuenta: una tarea escalada sigue
     escalada aunque un panel posterior salga limpio.

## Reglas

- No edites `decision.json`, `history.json` ni los informes de los revisores:
  `cycle status` detecta una decisión que no coincide con la recalculada.
- No rebajes la severidad de un hallazgo ni lo descartes: solo un nuevo panel
  sobre código corregido cambia la decisión.
- Un `APPROVE` del agente no es una aprobación humana: el paso a producción lo
  decide `6_Filtro_de_Riesgo`.
