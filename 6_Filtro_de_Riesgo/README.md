# Equipo 6: `6_Filtro_de_Riesgo` (Compuerta Híbrida de Despliegue / HITL)

Compuerta final de la tubería. Recibe una tarea aprobada por
[`5_Cycle_Approver`](../5_Cycle_Approver/README.md) y decide la ruta de
integración:

| Ruta | Cuándo | Integración |
| :--- | :--- | :--- |
| `FAST_TRACK` | Ninguna regla exige revisión humana | Directa (merge de la rama) |
| `HITL` | Al menos una regla determinista, o la evaluación asistida del agente | PR + `gate approve` de una persona |

**Estado:** v1 operativa (reglas deterministas, evaluación asistida, aprobación humana y estado).

## Reglas deterministas (cualquiera exige `HITL`)

- Nivel de riesgo 2 del paquete de `4_Revisores` (autenticación, sesiones,
  cripto, migraciones, dependencias, CI/infraestructura, instrucciones del
  arnés de agentes…).
- Zonas de riesgo de `0_Brain` (`wiki/risk_zones.md`) tocadas por el diff.
- Posibles datos sensibles en el diff (G4).
- Base de datos o esquemas (G3): `.sql`, `.sqlite`, `.db`, `.ddl`, carpetas
  `migrations/`, `schema/`, `seeds/`, `db/`, `database/`, `prisma/`, `alembic/`.
- Archivos fuera de `covers_paths` del documento aprobado, o un documento sin
  alcance acotado (vacío, o un patrón de solo comodines: `*`, `**`, `**/*`…).
- Cambios ASDD (spec + plan): la vía rápida es solo para FTD.
- Diff de más de 100 KB (o no incluido en el paquete).

## Evaluación asistida

El agente puede añadir motivos con `gate check --hitl "motivo"` (repetible).
Solo sirve para **subir** a `HITL`, nunca para bajarlo, y los motivos se
conservan en las comprobaciones siguientes de la tarea.

## Garantías

- `gate check` exige que `approver.Verify` confirme un `APPROVE` vigente de
  `5_Cycle_Approver`. Si el código cambió, no hay decisión que valga.
- No se fía de `review/packet.json`: recalcula el paquete desde git y la
  bóveda (`reviewers.Compute`). Si no coincide (código, zonas de riesgo nuevas
  o archivo editado), falla y hay que repetir la revisión.
- `gate status` recalcula la ruta y falla si `gate.json` no coincide con el
  estado actual (por ejemplo, si se editó a mano).
- La aprobación humana queda ligada al commit, a los cambios sin commitear, al
  ciclo y a los motivos que vio la persona: un cambio de código o un motivo
  nuevo (por ejemplo, otro `--hitl`) la invalida.
- `gate approve` exige una terminal interactiva y escribir «aprobar». Es una
  barrera contra la aprobación accidental de un agente, no un control de
  seguridad: un proceso con una pseudoterminal podría simularla. Los archivos
  de la carpeta de la tarea tampoco están protegidos contra quien tenga
  acceso de escritura: el FTD puede ampliar su `covers_paths` porque no tiene
  `approval_hash`, y borrar `gate/gate.json` descarta los motivos `--hitl`
  anteriores (un `gate.json` ilegible sí bloquea). La aprobación real es la
  del PR.
- El motor no hace merge ni abre PRs: decide y registra. La integración la
  hace la persona o el paso siguiente, y solo con `gate status` en `0`.

## Archivos que escribe (`<dir-tarea>/gate/`)

- `gate.json` y `gate.md`: ruta, motivos y estado del código comprobado.
- `approval.json`: la aprobación humana (solo en `HITL`).

## Compilación y uso

```bash
cd 6_Filtro_de_Riesgo/engine
export CGO_ENABLED=0
go vet ./... && go test -count=1 ./...
go build -o ../gate ./cmd/gate      # Windows: go build -o ..\gate.exe .\cmd\gate

cd ../..
6_Filtro_de_Riesgo/gate check GengiSWAP/gengis_task/<slug> [--hitl "motivo"]
6_Filtro_de_Riesgo/gate approve GengiSWAP/gengis_task/<slug> --by "<persona>"   # una persona, en su terminal
6_Filtro_de_Riesgo/gate status GengiSWAP/gengis_task/<slug>
```

Códigos de salida: `0` vía rápida o `HITL` aprobado, `5` `HITL` pendiente,
`1` error (o comprobación que ya no vale), `2` uso incorrecto.
