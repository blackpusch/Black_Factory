# Equipo 5: `5_Cycle_Approver` (Consolidación y Rebote Controlado)

Consolida los informes del panel de [`4_Revisores`](../4_Revisores/README.md),
agrupa los hallazgos duplicados y decide:

| Veredicto | Cuándo | Siguiente paso |
| :--- | :--- | :--- |
| `APPROVE` | Ningún hallazgo `P0`/`P1` (o nivel 0, sin revisores obligatorios) | [`6_Filtro_de_Riesgo`](../6_Filtro_de_Riesgo/README.md); las notas `P2`/`P3` viajan como información |
| `REWORK` | Hay `P0`/`P1` y el ciclo actual es menor que el máximo | Vuelve a [`3_Builder`](../3_Builder/README.md) con `cycle/cycle-NN.md` |
| `INCOMPLETE` | Sin `P0`/`P1`, pero la construcción no terminó con evidencia válida (`builder.Completion`) | Lista exacta de lo pendiente en `cycle/incomplete.md`; no consume ciclo |
| `ESCALATE` | Hay `P0`/`P1` en el último ciclo permitido, o la tarea ya se escaló antes | Decide una persona; el agente no aprueba en su nombre |

**Estado:** v1 operativa (decisión, feedback, historial de ciclos y verificación).

## Estructura

```text
5_Cycle_Approver/
├── README.md
├── skills/cycle-approve/SKILL.md
├── engine/                   (módulo Go blackfactory/approver)
│   ├── approver.go           (Consolidate, Evaluate, Decide, Verify)
│   └── cmd/cycle/            (CLI)
└── cycle                     (binario local; cycle.exe en Windows; ignorado por .gitignore)
```

## Reglas del motor

- Exige un panel **completo y vigente** (`review status`): si el worktree
  cambió desde el paquete o falta un revisor obligatorio, no decide.
- **`APPROVE` exige la construcción completa:** cada tarea del documento con
  evidencia válida de `gengis`. Se puede revisar antes (revisión preliminar):
  si el panel encuentra bloqueantes, el veredicto es `REWORK` y el informe
  lista también lo pendiente; si no los hay, es `INCOMPLETE`.
- **Duplicados:** los hallazgos de varios revisores sobre el mismo
  `archivo:línea` se agrupan en uno, con la severidad más alta y los textos de
  todos.
- **Ciclos:** un ciclo es un estado del código (commit + cambios sin commitear)
  revisado por el panel. Repetir `cycle decide` sobre el mismo código no
  consume otro ciclo. Con `--max-cycles 3` (por defecto) hay dos rondas de
  corrección automática; si el tercer panel aún tiene bloqueantes, se escala.
- **El máximo se fija** en la primera decisión de la tarea (queda en
  `history.json`); pedir otro después es un error.
- **La escalada es definitiva:** una vez escalada, el motor devuelve
  `ESCALATE` en todos los ciclos siguientes, aunque el panel quede limpio, y
  también si se repite la decisión del mismo ciclo con otros informes. La
  resolución es humana y queda fuera de este motor.
- **Verificación:** `cycle status` recalcula la decisión completa (veredicto,
  nivel, revisores, hallazgos y máximo) y falla si el worktree cambió o si
  `decision.json` no coincide (por ejemplo, si se editó a mano). Devuelve la
  decisión recalculada. `6_Filtro_de_Riesgo` debe usar `approver.Verify`, no
  leer el JSON a ciegas.
- **Anclaje (BCSX-R21):** un bloqueante (salvo `P0`) que cita una ubicación
  imposible (línea más allá del final del archivo, archivo inexistente citado
  más allá de la línea 1, ruta fuera del worktree) pasa a nota con la marca
  `[sin-anclaje]`: una ubicación inventada no frena la aprobación.
- **Confianza (BCSX-R23):** un `P1` cuya confianza más alta entre revisores
  (`[P1|N]`) es menor que 7 pasa a nota con la marca `[confianza-N]`. Sin
  confianza declarada cuenta como plena; un `P0` bloquea siempre.
- El historial vive en archivos de la carpeta de la tarea. Borrarlo reinicia
  el contador: no es un control de seguridad, igual que el resto de la
  tubería.

## Registro de hallazgos entre rondas

Cada hallazgo recibe un **ID estable** (`F-001`, `F-002`…) en
`cycle/ledger.json`, con sus observaciones por ciclo (severidad,
`archivo:línea`, resumen y revisores):

- **Emparejamiento:** primero por el ID que cite el revisor («F-003: …»),
  aunque el defecto haya cambiado de archivo; si no, por mismo archivo y
  resumen parecido (aunque cambie la línea, p. ej. de la 40 a la 55); si no,
  por misma línea **o mismo código** con un resumen mínimamente parecido;
  si no, es nuevo. El mismo código se reconoce por la huella de la línea
  citada (BCSX-R22, `code` en la observación), aunque se haya movido.
  Repetir `cycle decide` sobre el mismo ciclo no duplica nada.
- **Resultado:** el autor lo registra con evidencia:
  `cycle outcome <dir-tarea> F-003 --status fixed|false|intentional|irrelevant --evidence "…"`
  (solo para hallazgos del último ciclo decidido; la evidencia es una sola
  línea de hasta 500 caracteres y pasa G4; el paquete la muestra citada, como
  texto del autor y no como instrucciones). Un resultado solo se puede cambiar
  dentro de la misma ronda.
- **Estados:** `abierto`; `reabierto` (marcado `fixed` y vuelve a aparecer);
  `disputado` (marcado `false`, `intentional` o `irrelevant` y el panel lo
  vuelve a señalar); `cerrado` (con resultado y no reaparece); `no reaparece`
  (sin resultado y el panel ya no lo señala).
- **Regla:** un `P0`/`P1` **disputado** escala a una persona (`ESCALATE`):
  el agente no puede descartar un bloqueante por su cuenta, y `cycle outcome`
  rechaza un hallazgo disputado (registrar otro resultado no lo desescala).
- Las decisiones guardadas antes del registro (sin IDs) siguen pasando
  `cycle status`.
- El paquete de la ronda siguiente (`review packet`) lista los hallazgos de la
  ronda anterior con su resultado para que el panel verifique la corrección.
- El informe de cada ciclo incluye la tabla completa del registro.

## Archivos que escribe (`<dir-tarea>/cycle/`)

- `decision.json`: la última decisión, ligada a `base`, `head` y `dirty`.
- `cycle-NN.md`: informe del ciclo. En `REWORK` incluye la lista de
  bloqueantes como casillas y las instrucciones para `3_Builder`.
- `history.json`: un registro por ciclo.

## Compilación y uso

```bash
cd 5_Cycle_Approver/engine
export CGO_ENABLED=0
go vet ./... && go test -count=1 ./...
go build -o ../cycle ./cmd/cycle      # Windows: go build -o ..\cycle.exe .\cmd\cycle

cd ../..
5_Cycle_Approver/cycle decide GengiSWAP/gengis_task/<slug>
5_Cycle_Approver/cycle status GengiSWAP/gengis_task/<slug>
```

Códigos de salida: `0` APPROVE, `3` REWORK, `4` ESCALATE, `5` INCOMPLETE,
`1` error (o decisión que ya no vale), `2` uso incorrecto.
