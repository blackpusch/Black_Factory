# Equipo 1: `1_Intake` (Recepción y Triaje)

Recibe peticiones, las normaliza en un `WorkItem` (Markdown con frontmatter OKF)
y les asigna carril de forma determinista. Después pasan a
[`2_Spec_Writer`](../2_Spec_Writer/README.md).

**Estado:** v1 operativa. Las fuentes son CLI y archivo; GitHub Issues, Sentry
y formularios quedan para versiones posteriores.

## Estructura

```text
1_Intake/
├── README.md
├── schemas/workitem.template.md   (plantilla del WorkItem; coincide con intake.Template)
├── skills/intake-triage/SKILL.md  (procedimiento del agente)
├── engine/                        (módulo Go blackfactory/intake, usa pkg/bfcore para OKF, G4 y zonas de riesgo sin SQLite)
│   ├── workitem.go  (parseo y validación: esquema, valores permitidos, coherencia y G4)
│   ├── triage.go    (regla de carril)
│   ├── risk.go      (zonas de riesgo desde wiki/risk_zones.md de la bóveda)
│   ├── store.go     (creación de WorkItems y escritura atómica del frontmatter)
│   └── cmd/intake/  (CLI)
├── intake                         (binario local; intake.exe en Windows; ignorado por .gitignore)
└── work_items/                    (WorkItems reales; ignorado por .gitignore)
```

## Regla de carril

El agente rellena los campos estructurados (skill
[`intake-triage`](skills/intake-triage/SKILL.md)). El motor decide el carril
y registra el motivo en `lane_reason`:

| Condición | Carril | Qué sigue |
| :--- | :--- | :--- |
| `authorizes_change: no` | `CONSULTA` | Se responde; no pasa a construcción |
| `authorizes_change: unclear` | `ACLARAR` | Se pregunta al usuario (`clarification_question`) |
| Una decisión abierta con `— condiciona: …`, o `decisions_interdependent: true` | `ASDD` | Especificación aprobada por el usuario antes del plan |
| Cualquier otro caso, **también `scope_size: large`** | `FTD` | Documento con alcance, tareas y evidencia; si es grande, dividido en tareas pequeñas |

ASDD necesita una **razón concreta**: qué decisión queda por tomar y qué
implementación o criterio de aceptación depende de ella. Se escribe en
«Decisiones abiertas» como `- <decisión> — condiciona: <qué depende de
ella>`, y el motivo del carril la cita. Una decisión sin «condiciona» es
independiente y no abre una especificación. Con `decisions_interdependent:
true`, cada decisión (al menos 2) debe decir qué condiciona.

El tamaño (`scope_size`) sirve para estimar y dividir el trabajo, no para
elegir carril: un cambio repetitivo en cuarenta pantallas sigue en FTD, y es
[`6_Filtro_de_Riesgo`](../6_Filtro_de_Riesgo/README.md) quien exige revisión
humana si el diff final lo justifica.

Fuente: regla de decisión de `ericrisco/rsc-harness`
([`skills/suggest/SKILL.md`](https://github.com/ericrisco/rsc-harness/blob/main/skills/suggest/SKILL.md)).
Si `affected_paths` coincide con alguna zona de `wiki/risk_zones.md`, el
WorkItem la registra en `risk_zones` para `6_Filtro_de_Riesgo`. Las zonas de
riesgo no cambian el carril.

## Compilación y uso

```bash
cd 1_Intake/engine
export CGO_ENABLED=0
go vet ./... && go test -count=1 ./...
go build -o ../intake ./cmd/intake        # Windows: go build -o ..\intake.exe .\cmd\intake

cd ../..
1_Intake/intake new --title "Total en CSV de pedidos" --request "Añade una columna al CSV de pedidos con el total"
1_Intake/intake validate 1_Intake/work_items/WI-AAAAMMDD-001.md
1_Intake/intake triage 1_Intake/work_items/WI-AAAAMMDD-001.md --vault 0_Brain/vault
```

Códigos de salida de `triage`: `0` FTD o ASDD, `1` inválido o error, `2` uso
incorrecto, `3` CONSULTA, `4` ACLARAR.
