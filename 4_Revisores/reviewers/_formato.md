# Formato común de los informes (lo valida `review submit`)

Contrato binario:

- **Sin hallazgos:** el informe es exactamente una línea:

  ```text
  [✅ LGTM]
  ```

- **Con hallazgos:** solo hallazgos, uno por línea, ordenados de más a menos
  grave, sin introducción ni resumen. Bajo cada uno puede haber líneas de
  detalle sangradas con dos espacios:

  ```text
  - [P1] ruta/archivo.ext:42 — qué está mal — escenario concreto de fallo (entrada o estado → resultado incorrecto)
    detalle opcional, sangrado
  ```

Severidades (frontera objetiva):

- `P0` bloqueante: fallo funcional reproducible sobre el alcance pedido, incumplimiento directo de criterio del FTD/Spec, corrupción o pérdida de datos, pánico/crash o vulnerabilidad de seguridad explotable.
- `P1` defecto: defecto en caso borde secundario, cobertura de test incompleta en rama no principal o riesgo operativo sin exploit directo. (En madurez `beta` no bloquea la aprobación; se registra como nota.)
- `P2` pulido: endurecimiento defensivo adicional o limpieza arquitectónica sin defecto funcional.
- `P3` detalle menor: mejora menor de claridad o ergonomía.

Si el paquete incluye «Alcance de esta ronda (Verificación de Rework — Ciclo N)» (`Ciclo >= 2`), audita **únicamente** la resolución de los hallazgos del ledger previo y las regresiones introducidas por el diff incremental `<prevHead>..HEAD`. No abras nuevos `P1` sobre código no tocado que ya pasó la ronda anterior.

Si el paquete trae «Hallazgos de la ronda anterior» y uno sigue presente,
vuelve a señalarlo citando su ID al principio del resumen, aunque haya cambiado
de línea:

```text
- [P1] ruta/archivo.ext:55 — F-003: sigue sin validar la entrada vacía — …
```

`archivo` debe ser uno de los archivos cambiados del paquete y la línea debe
ser mayor que 0. Nunca escribas «LGTM» si hay algún hallazgo. No incluyas
secretos, tokens ni rutas personales: el informe pasa el escaneo G4.
