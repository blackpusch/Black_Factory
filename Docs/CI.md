# CI de Black Factory

El workflow [`ci.yml`](../.github/workflows/ci.yml) cubre los once módulos Go:
`pkg/bfcore`, `GengiSWAP/engine`, `0_Brain/engine` … `6_Filtro_de_Riesgo/engine`, `Orchestrator/engine` e `IRIS/optics`.

## Cuándo corre

| Disparador | Para qué |
| :--- | :--- |
| `push` y `pull_request` | Validar cada cambio |
| `schedule` diario (`17 9 * * *` UTC) | **Bucle de mantenimiento**: detecta vulnerabilidades publicadas después del último push y deja el fuzzing más tiempo |
| `workflow_dispatch` | Lanzarlo a mano |

`concurrency` cancela la corrida anterior de la misma rama, salvo la programada.

## Jobs

| Job | Qué hace | Falla si… |
| :--- | :--- | :--- |
| `test` (ubuntu, windows) | `go vet` + `go test -count=1 ./...` en los once módulos, con `CGO_ENABLED=0`. macOS se valida en local | algún módulo falla. Recorre todos para mostrar todos los fallos de una vez |
| `vulncheck` | `govulncheck` (v1.1.4) por módulo | hay una vulnerabilidad alcanzable en el código o en una dependencia |
| `race` | `go test -race -count=1 ./...` (necesita CGO) | hay una carrera de datos o un test falla |
| `lint` | `staticcheck` v0.8.2 por módulo | staticcheck informa algo |
| `fuzz-targets` | Descubre las funciones `Fuzz*` de los `fuzz_test.go` y arma la matriz | — |
| `fuzz` (una por objetivo) | `go test -fuzz` durante **5 min en push/PR** o **15 min en la corrida diaria**. El corpus se guarda en caché entre corridas | el fuzzer encuentra un fallo. La entrada que lo provoca se sube como artefacto `fuzz-crasher-<objetivo>` |
| `reporte` | Solo en la corrida diaria y si algo falló: abre un issue «CI diario en rojo» con la etiqueta `mantenimiento`, o comenta en el que ya esté abierto | — |

## Objetivos de fuzzing

| Módulo | Objetivo | Propiedad que comprueba |
| :--- | :--- | :--- |
| `pkg/bfcore` | `FuzzRedactAllG4`, `FuzzRedactTier2Text` | La redacción G4 no deja rutas personales ni secretos y es idempotente |
| `pkg/bfcore` | `FuzzScanTier1` | El escáner de secretos no entra en pánico |
| `pkg/bfcore` | `FuzzEvaluateFTDBounds` | Los límites FTD son coherentes |
| `2_Spec_Writer/engine` | `FuzzParseSections`, `FuzzListTasksMatchesGate` | El parser de secciones y el gate ven las mismas tareas (comentarios HTML, fences, encabezados repetidos) |

Cuando el fuzzer encuentra un fallo:
1. Descarga el artefacto.
2. Copia la entrada en `testdata/fuzz/<Objetivo>/` del módulo. Así se queda como regresión permanente, porque `go test` la reejecuta siempre.
3. Corrige el código.

## Reproducir en local

```sh
for m in pkg/bfcore GengiSWAP/engine 0_Brain/engine 1_Intake/engine 2_Spec_Writer/engine \
         3_Builder/engine 4_Revisores/engine 5_Cycle_Approver/engine 6_Filtro_de_Riesgo/engine Orchestrator/engine IRIS/optics; do
  (cd "$m" && go vet ./... && go test -race -count=1 ./... && staticcheck ./...) || echo "FALLA $m"
done
(cd pkg/bfcore && go test -run '^$' -fuzz '^FuzzRedactAllG4$' -fuzztime 1m .)
```

Los tests de `Orchestrator/engine` nunca tocan la telemetría real de la factoría: usan `--telemetry` en un directorio temporal.
