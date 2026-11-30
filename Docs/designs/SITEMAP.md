# Black Factory — Design Sitemap (EGM)

Índice maestro de documentos de diseño técnico producidos y auditados bajo el **Elephant-Goldfish Model (EGM)** en `Black Factory`.

## Especificaciones de Equipos (`Docs/designs/`)

| Equipo | Documento | Estado | Resumen |
| :--- | :--- | :--- | :--- |
| `0_Brain` | [../BLACK_FACTORY_BRAIN.md](../BLACK_FACTORY_BRAIN.md) | Implementado (`main` `8316011`, endurecimiento en `fix/0-brain-hardening`) | Memoria persistente OKF/RSC, índice SQLite FTS5, validación G4, drift Git y gobernanza Ed25519 |
| `1_Intake` | [../../1_Intake/README.md](../../1_Intake/README.md) | Implementado (motor `intake` v1) | WorkItem OKF y triaje determinista de carril `ASDD`/`FTD` |
| `2_Spec_Writer` | [../../2_Spec_Writer/README.md](../../2_Spec_Writer/README.md) | Implementado (motor `spec` v1) | FTD / spec ASDD en la bóveda, gate, aprobación y `spec promote` |
| `3_Builder` | [../PROYECTO_TUNGSTENO.md](../PROYECTO_TUNGSTENO.md) | Motor base operativo (`GengiSWAP/`) | Construcción TDD aislada sobre el anillo determinista `gengis.exe` |
| `4_Revisores` | *(pendiente)* | Planificado | Auditoría multi-lente en contexto limpio (Seguridad, Calidad/G5, UX, UI) |
| `5_Cycle_Approver` | *(pendiente)* | Planificado | Consolidación de hallazgos y rebote controlado hacia `3_Builder` |
| `6_Filtro_de_Riesgo` | *(pendiente)* | Planificado | Compuerta híbrida HITL (`[AUTOR]`) sobre diffs reales y `wiki/risk_zones.md` |

## Flujo EGM → GengiSWAP

Todo diseño en estado `Approved` se compila en una tarea formal de `GengiSWAP` mediante la skill de workspace [egm-to-gengis](../../.agents/skills/egm-to-gengis/SKILL.md).
