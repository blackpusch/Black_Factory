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
  - [P1|8] ruta/archivo.ext:42 — qué está mal — escenario concreto de fallo (entrada o estado → resultado incorrecto)
    detalle opcional, sangrado
  ```

**Confianza (obligatoria):** junto a la severidad, del 1 al 10, cuánto
confías en que el defecto es real, lo introduce este diff y importará en la
práctica: `- [P1|8] ruta/archivo.ext:42 — …`.

- 9-10: comprobado en el código visible, con un escenario concreto.
- 7-8: muy probable; solo depende de supuestos razonables sobre código fuera
  del diff.
- 5-6: plausible pero sin comprobar.
- 1-4: sospecha.

Un `P1` con confianza menor que 7 no bloquea: pasa a nota. Un `P0` bloquea
siempre. No infles la confianza: si no lo has comprobado, dilo con el número.

**Bloque «Para la persona» (opcional, al final):** tras el `[✅ LGTM]` o tras
los hallazgos, para la persona que aprueba en el HITL. No cambia el veredicto:
lo que deba bloquear va como hallazgo.

```text
## Para la persona
- prioridad: ruta/a.go, ruta/b.go
- esfuerzo: 3
- fallo: qué podría fallar — archivo:función — entrada o estado que lo provoca — test o señal que lo detectaría («nada» si no hay)
- ftd: cumple|no cumple|persona — punto del documento aprobado
```

- `prioridad`: hasta 5 archivos cambiados que una persona debería mirar
  primero.
- `esfuerzo`: de 1 (corto y fácil) a 5 (largo y difícil) para revisarlo.
- `fallo`: hasta 3 formas concretas en que el cambio podría fallar tras
  integrarse, basadas en el código visible, no riesgos genéricos. Son
  **exactamente cuatro partes separadas por « — »**, en este orden y sin
  juntar dos en una (el «dónde» va en su propia parte, no dentro del «qué») y
  sin rayas (—) dentro de las tres primeras:

  ```text
  - fallo: devuelve un id vacío y el jugador no entra online — online_session.gd:_read_device_id — device_id.txt con BOM — nada
  ```
- `ftd`: un punto del documento por línea; `persona` si no se puede juzgar
  leyendo el código (p. ej., una comprobación visual).

Una entrada del bloque que no cumple este formato, supera un límite o cita en
`prioridad` un archivo que no está entre los cambiados se descarta (la persona
solo ve cuántas); el resto del informe se acepta igual.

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
- [P1|9] ruta/archivo.ext:55 — F-003: sigue sin validar la entrada vacía — …
```

`archivo` debe ser uno de los archivos cambiados del paquete y la línea debe
ser mayor que 0. Nunca escribas «LGTM» si hay algún hallazgo. No incluyas
secretos, tokens ni rutas personales: el informe pasa el escaneo G4.
