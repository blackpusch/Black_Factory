# Black Factory — Design Sitemap (EGM)

Índice maestro de documentos de diseño técnico producidos y auditados bajo el **Elephant-Goldfish Model (EGM)** en `Black Factory`.

## Especificaciones de Equipos (`Docs/designs/`)

| Equipo | Documento | Estado | Resumen |
| :--- | :--- | :--- | :--- |
| `0_Brain` | [../BLACK_FACTORY_BRAIN.md](../BLACK_FACTORY_BRAIN.md) | Implementado (`main` `8316011`, endurecimiento en `fix/0-brain-hardening`) | Memoria persistente OKF/RSC, índice SQLite FTS5, validación G4, drift Git y gobernanza Ed25519 |
| `1_Intake` | [../../1_Intake/README.md](../../1_Intake/README.md) | Implementado (motor `intake` v1) | WorkItem OKF y triaje determinista de carril `ASDD`/`FTD` |
| `2_Spec_Writer` | [../../2_Spec_Writer/README.md](../../2_Spec_Writer/README.md) | Implementado (motor `spec` v1) | FTD / spec ASDD en la bóveda, gate, aprobación y `spec promote` |
| `3_Builder` | [../../3_Builder/README.md](../../3_Builder/README.md) | Implementado (motor `build` v1) | Plan ASDD, tarea gengis en worktree aislado, evidencia, REWORK y `build reverify` sobre el anillo de [`GengiSWAP`](../PROYECTO_TUNGSTENO.md) |
| `4_Revisores` | [../../4_Revisores/README.md](../../4_Revisores/README.md) | Implementado (motor `review` v1) | Paquete de revisión con ID, nivel de riesgo, señales por contenido y panel en contexto limpio (Seguridad, Calidad/G5, UX, UI) |
| `5_Cycle_Approver` | [../../5_Cycle_Approver/README.md](../../5_Cycle_Approver/README.md) | Implementado (motor `cycle` v1) | Consolidación de hallazgos con ID estable entre rondas, rebote a `3_Builder` y escalada |
| `6_Filtro_de_Riesgo` | [../../6_Filtro_de_Riesgo/README.md](../../6_Filtro_de_Riesgo/README.md) | Implementado (motor `gate` v1) | Reglas deterministas, vía rápida o HITL (`[AUTOR]`) sobre `wiki/risk_zones.md` y `gate integrate` |
| `Orchestrator` | [../../Orchestrator/README.md](../../Orchestrator/README.md) | Implementado (`bf`) | Tubería de punta a punta con un agente por rol (claude, codex, agy), revisores de otra familia de modelos que el chef, pausa reanudable por cuota con respaldos y `bf stats` |
| `Transversal (bf v1.1)` | [./ORCHESTRATION_HARDENING.md](./ORCHESTRATION_HARDENING.md) | `Approved` | Endurecimiento de orquestación (`3 → 4 → 2 → 5 → 1`): timeouts con muerte de árbol de procesos y fallback, auto-formateo pre-check, validación de rutas reales contra el repo, `sidecars`/`ignore_generated` y perfil `maturity` (`beta`/`prod`) + Delta Review en rondas 2+ |

## Flujo EGM → GengiSWAP

Todo diseño en estado `Approved` se compila en una tarea formal de `GengiSWAP` mediante la skill de workspace [egm-to-gengis](../../.agents/skills/egm-to-gengis/SKILL.md).
