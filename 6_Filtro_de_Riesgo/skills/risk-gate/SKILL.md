---
name: risk-gate
description: Pasar una tarea aprobada por 5_Cycle_Approver por la compuerta final con el motor `gate`, decidir entre vía rápida y revisión humana (HITL) y comprobar si la rama puede integrarse.
---

# Skill `risk-gate` (Equipo `6_Filtro_de_Riesgo`)

## Cuándo usarla

Cuando `cycle status <dir-tarea>` devuelve `APPROVE` (código 0).

## Comandos (`gate`; `gate.exe` en Windows)

```text
6_Filtro_de_Riesgo/gate check <dir-tarea> [--hitl "motivo"]...
6_Filtro_de_Riesgo/gate status <dir-tarea>
```

`gate approve` es solo para personas, en su propia terminal.

Códigos de salida: `0` vía rápida o `HITL` aprobado, `5` `HITL` pendiente,
`1` error, `2` uso incorrecto.

## Procedimiento

1. **Evaluación asistida.** Lee `review/packet.md` y el documento aprobado.
   Si ves un riesgo que las reglas no cubren (datos de clientes, dinero,
   cambios de comportamiento visibles, operaciones irreversibles…), añade
   `--hitl "motivo concreto"`. Ante la duda, añádelo: solo puede subir a HITL.
2. Ejecuta `gate check`.
3. Según la ruta:
   - **FAST_TRACK (0):** integra con `gate integrate <dir-tarea> --target
     <rama> --test "<pruebas del proyecto>" --apply`. Si devuelve `6`, sigue
     las acciones de `gate/integration.md` (conflicto, re-revisión o pruebas
     rotas); no fuerces la fusión a mano.
   - **HITL (5):** abre un PR de la rama con `gate/gate.md` como descripción
     y avisa a la persona responsable. Detente hasta que `gate status`
     devuelva `0`; después integra como en la vía rápida (o mediante el PR).

## Reglas

- Nunca ejecutes `gate approve` ni simules una terminal para hacerlo: tu
  aprobación no cuenta como la de una persona.
- No edites `gate.json`, `approval.json` ni el documento aprobado para
  cambiar la ruta.
- Si el código cambia después de la comprobación, vuelve a `review packet` y
  repite la tubería desde `4_Revisores`.
