# BCSX — Black Core System Xtreme

BCSX es el núcleo de calidad de producto y de producción de Black Factory.
Sus reglas determinan quién revisa un cambio, cuándo hace falta aprobación
humana (HITL) y qué impide integrar o reintentar una tarea.

La implementación se reparte entre `pkg/bfcore`, [Revisores](../4_Revisores/README.md),
el [Filtro de Riesgo](../6_Filtro_de_Riesgo/README.md) y el
[Orquestador](../Orchestrator/README.md). El [registro canónico](reglas.json)
reúne el enunciado y el origen de cada regla, los archivos donde se aplica y
las pruebas que la cubren. Así se puede seguir una decisión desde su origen
hasta el código que la hace cumplir.

## Reglas vigentes

| ID | Nombre | Origen |
| --- | --- | --- |
| BCSX-R01 | Niveles A–D desde la base | AM7 |
| BCSX-R02 | Nivel D no integrable | AM7 |
| BCSX-R03 | Nivel C con HITL fijo y seguridad obligatoria | AM7 |
| BCSX-R04 | Límites de la vía rápida en nivel A | AM7 |
| BCSX-R05 | Motivos blandos en A y B | AM7 |
| BCSX-R06 | Avisos de pruebas como notas en nivel C | AM10 |
| BCSX-R07 | Señales de operaciones sensibles | Revisores v1 y AM6c |
| BCSX-R08 | G4 en el diff y su contexto | AM6c |
| BCSX-R09 | Zonas de riesgo de 0_Brain | Gate v1 |
| BCSX-R10 | G3 en bases de datos y esquemas | Gate v1 |
| BCSX-R11 | Tamaño y alcance del cambio | Gate v1 y AM7 |
| BCSX-R12 | Arnés de agentes en nivel de riesgo 2 | Revisores v1 |
| BCSX-R13 | Reintento idéntico con ABORT | AM8 |
| BCSX-R14 | Aprobación humana presencial | Gate v1, AM8 y AM10 |
| BCSX-R15 | Familias distintas para constructor y revisores | Orchestrator M1 |
| BCSX-R16 | Banco de trampas y señuelos | AM9 |
| BCSX-R17 | Guardia del núcleo | AM11c |
| BCSX-R18 | Firma de la aprobación con la llave de la Mac | Hoja de ruta, punto 2 (manual) |
| BCSX-R19 | Escáneres de BASTION en el diff | Hoja de ruta, punto 4 (manual) |
| BCSX-R20 | Carril corto determinista | Hoja de ruta, punto 5 (manual) |
| BCSX-R21 | Anclaje de hallazgos | distopia-core, paquete A (pr-agent, MIT) |
| BCSX-R22 | Huella de código de los hallazgos | distopia-core, paquete A (pr-agent, MIT) |
| BCSX-R23 | Confianza mínima para bloquear | distopia-core, paquete B (pr-agent, MIT) |
| BCSX-R24 | Bloque «Para la persona» del informe | distopia-core, paquete B (pr-agent, MIT) |
| BCSX-R25 | Revisión por trozos de un diff grande | distopia-core, paquete C (pr-agent, MIT) |
| BCSX-R26 | Comprobación del pedido antes de bf run | M4a de The Game (2026-12-19): dos paradas en intake por el pedido |
| BCSX-R27 | Capturas de IRIS del commit revisado | IW2 de IRIS (2026-12-26): capturas en cada tarea |
| BCSX-R28 | Los revisores de interfaz ven la captura | IW3 de IRIS (2026-12-29): revisores que ven |
| BCSX-R29 | Revisor gratuito solo con permiso y firma humana | AM30 (2026-12-30): revisor gratuito de respaldo |

## Cómo se cambia una regla

1. Localiza su ID en [reglas.json](reglas.json). Conserva el ID y actualiza
   el enunciado, los archivos y las pruebas que correspondan al cambio.
2. Actualiza la implementación, su marca `// BCSX-Rnn: <nombre>` y
   `reglas.json` en el mismo cambio. Coloca la marca junto a la función
   o el bloque correspondiente en cada archivo registrado. Mantén la tabla
   de esta página al día con el registro.
3. Ejecuta `go test -count=1 ./...` en `pkg/bfcore` y en cada módulo afectado.
   La prueba de coherencia comprueba los ID consecutivos, las marcas, los
   archivos y las funciones de prueba. Otra prueba contrasta la tabla con el registro.

**La guardia R17 compara rutas.** Si el cambio toca cualquier archivo de
regla del commit base sin tocar `BCSX/reglas.json`, el gate exige HITL
incluso si solo se editó un comentario. Actualizar el registro evita ese
motivo concreto. Las demás reglas siguen vigentes, incluido el bloqueo de D.

Si el registro falta en la base, la guardia queda inactiva. Si existe y es
ilegible o inválido, la evaluación se detiene. En `gate bench` la referencia
para la guardia es el primer padre de cada commit evaluado.

## Ley futura (no implementada)

- Pruebas automatizadas masivas y pruebas basadas en propiedades.
- Ingeniería de confiabilidad (SRE) y presupuestos de error.
- CI/CD estricto y despliegues progresivos.
- Diseño centrado en el usuario, a cargo de IRIS CORE.
- Cultura InnerSource.
- Ingeniería del caos.
- Idempotencia estricta.
