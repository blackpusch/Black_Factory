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

Severidades:

- `P0` bloqueante;
- `P1` defecto;
- `P2` pulido;
- `P3` detalle menor.

Si el paquete trae «Hallazgos de la ronda anterior» y uno sigue presente,
vuelve a señalarlo citando su ID al principio del resumen, aunque haya cambiado
de línea:

```text
- [P1] ruta/archivo.ext:55 — F-003: sigue sin validar la entrada vacía — …
```

`archivo` debe ser uno de los archivos cambiados del paquete y la línea debe
ser mayor que 0. Nunca escribas «LGTM» si hay algún hallazgo. No incluyas
secretos, tokens ni rutas personales: el informe pasa el escaneo G4.
