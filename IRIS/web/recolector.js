/*
 * recolector.js: lee el documento y devuelve los nodos de iris-capture/1.
 *
 * Es una sola expresión de función: el navegador la evalúa con
 * page.evaluate(fuente, {maxTexto: 200}) y devuelve una lista de nodos
 * {id, parent, role, native, box: [x, y, w, h], order, text?, font_px?}
 * en px CSS relativos a la ventana visible. El paso a píxeles de screen.png
 * lo hace iris_web.py.
 *
 * No depende de Playwright: otro navegador puede usar el mismo recolector.
 * Solo lee: no hace clics, no escribe y no cambia el documento.
 *
 * Reglas (FTD iw1):
 *  - roles: button, textbox, image, graphic, progress, region, text, container;
 *  - no se emite lo oculto, lo transparente, lo que cae fuera de la ventana,
 *    lo recortado del todo por un ancestro, lo tapado del todo ni lo
 *    decorativo (aria-hidden con pointer-events none);
 *  - las cajas se recortan a la parte visible; el texto lleva la caja del
 *    texto y no la del bloque;
 *  - no se entra en botones, campos, svg ni iframes;
 *  - el valor de un campo nunca se copia, tampoco a la etiqueta de un botón
 *    que lo contiene; text se limita a maxTexto;
 *  - id es una ruta estable y única; parent es el ancestro emitido más
 *    cercano; order sigue el orden de pintado con z-index y contextos de
 *    apilamiento.
 */
(opciones) => {
  "use strict";
  const MAX_TEXTO = (opciones && opciones.maxTexto) || 200;
  const W = window.innerWidth;
  const H = window.innerHeight;
  const VENTANA = { x0: 0, y0: 0, x1: W, y1: H };

  const IGNORADAS = new Set(["script", "style", "template", "noscript", "head", "meta",
    "link", "title", "base", "option", "optgroup", "datalist", "source", "track",
    "param", "map", "area", "slot"]);
  const REGIONES = new Set(["header", "nav", "main", "aside", "footer", "section",
    "form", "dialog", "article"]);
  const ROLES_REGION = new Set(["banner", "navigation", "main", "complementary",
    "contentinfo", "region", "form", "dialog", "alertdialog", "article", "search"]);
  const TIPOS_TEXTO = new Set(["", "text", "email", "password", "search", "tel", "url",
    "number", "date", "datetime-local", "month", "time", "week"]);
  const TIPOS_BOTON = new Set(["button", "submit", "reset", "image", "file", "color"]);
  // Roles ARIA de campo: lo que se escribe o elige en ellos es un valor.
  const ROLES_CAMPO = new Set(["textbox", "combobox", "listbox", "searchbox", "spinbutton"]);
  const rolAria = (el) => (el.getAttribute("role") || "").trim().toLowerCase();
  const REEMPLAZADOS = new Set(["img", "video", "canvas", "iframe", "embed", "object",
    "input", "button", "textarea", "select", "progress", "meter", "svg"]);

  const estilos = new Map();
  const estilo = (el) => {
    let cs = estilos.get(el);
    if (!cs) {
      cs = getComputedStyle(el);
      estilos.set(el, cs);
    }
    return cs;
  };

  // -- utilidades ---------------------------------------------------------

  const alfa = (color) => {
    if (!color || color === "transparent") return 0;
    const m = color.match(/rgba?\(([^)]*)\)/);
    if (!m) return 1;
    const partes = m[1].split(/[\s,\/]+/).filter(Boolean);
    if (partes.length < 4) return 1;
    const a = partes[3];
    return a.endsWith("%") ? parseFloat(a) / 100 : parseFloat(a);
  };

  const cortar = (a, b) => ({
    x0: Math.max(a.x0, b.x0), y0: Math.max(a.y0, b.y0),
    x1: Math.min(a.x1, b.x1), y1: Math.min(a.y1, b.y1),
  });
  const vacia = (c) => !(c.x1 - c.x0 > 0 && c.y1 - c.y0 > 0);
  const deRect = (r) => ({ x0: r.left, y0: r.top, x1: r.right, y1: r.bottom });
  const unir = (a, b) => a ? {
    x0: Math.min(a.x0, b.x0), y0: Math.min(a.y0, b.y0),
    x1: Math.max(a.x1, b.x1), y1: Math.max(a.y1, b.y1),
  } : b;
  const aCaja = (c) => [c.x0, c.y0, c.x1 - c.x0, c.y1 - c.y0];

  const colapsar = (s) => (s || "").replace(/\s+/g, " ").trim();
  const limitar = (s) => {
    const t = colapsar(s);
    return Array.from(t).slice(0, MAX_TEXTO).join("");
  };

  const nombre = (el) => el.localName || el.nodeName.toLowerCase();

  const nativo = (el) => {
    const n = nombre(el);
    if (n === "input") return "input:" + (el.getAttribute("type") || "text").toLowerCase();
    return n;
  };

  const tipoInput = (el) => (el.getAttribute("type") || "").toLowerCase();

  const pintaFondo = (cs) => alfa(cs.backgroundColor) > 0 ||
    (cs.backgroundImage && cs.backgroundImage !== "none");
  const pintaBorde = (cs) => ["Top", "Right", "Bottom", "Left"].some((l) =>
    parseFloat(cs["border" + l + "Width"]) > 0 &&
    !["none", "hidden"].includes(cs["border" + l + "Style"]) &&
    alfa(cs["border" + l + "Color"]) > 0);
  const pintaSombra = (cs) => cs.boxShadow && cs.boxShadow !== "none";
  const pinta = (cs) => pintaFondo(cs) || pintaBorde(cs) || pintaSombra(cs);

  const esSVG = (el) => typeof SVGElement !== "undefined" && el instanceof SVGElement;

  // Opacidad efectiva (producto de la del elemento y sus ancestros).
  const opacidades = new Map();
  const opacidad = (el) => {
    if (!el || el.nodeType !== 1) return 1;
    if (opacidades.has(el)) return opacidades.get(el);
    const v = parseFloat(estilo(el).opacity) * opacidad(el.parentElement);
    opacidades.set(el, v);
    return v;
  };

  // ¿Este elemento tapa por completo lo que tiene debajo?
  const opaco = (el) => {
    const cs = estilo(el);
    if (cs.visibility !== "visible" || opacidad(el) < 1) return false;
    if (REEMPLAZADOS.has(nombre(el)) || esSVG(el)) return true;
    if (alfa(cs.backgroundColor) >= 1) return true;
    return cs.backgroundImage && cs.backgroundImage !== "none";
  };

  // Tapado del todo: en ningún punto de muestra queda a la vista.
  const tapado = (el, c) => {
    const n = 3;
    for (let i = 0; i < n; i++) {
      for (let j = 0; j < n; j++) {
        const x = c.x0 + (c.x1 - c.x0) * (i + 0.5) / n;
        const y = c.y0 + (c.y1 - c.y0) * (j + 0.5) / n;
        if (x < 0 || y < 0 || x >= W || y >= H) continue;
        const pila = document.elementsFromPoint(x, y);
        let visible = true;
        for (const e of pila) {
          if (e === el || el.contains(e) || e.contains(el)) break;
          if (opaco(e)) { visible = false; break; }
        }
        if (visible) return false;
      }
    }
    return true;
  };

  // -- apilamiento --------------------------------------------------------

  const posicionado = (cs) => cs.position !== "static";
  const zIndice = (cs) => {
    const z = parseInt(cs.zIndex, 10);
    return Number.isFinite(z) ? z : null;
  };
  const enFlexOGrid = (el) => {
    const p = el.parentElement;
    if (!p) return false;
    const d = estilo(p).display;
    return /flex|grid/.test(d);
  };
  const creaContexto = (el, cs) => {
    const z = zIndice(cs);
    if ((posicionado(cs) || enFlexOGrid(el)) && z !== null) return true;
    if (cs.position === "fixed" || cs.position === "sticky") return true;
    if (parseFloat(cs.opacity) < 1) return true;
    if (cs.transform !== "none" || cs.filter !== "none" || cs.perspective !== "none") return true;
    if (cs.clipPath && cs.clipPath !== "none") return true;
    if ((cs.maskImage || cs.webkitMaskImage || "none") !== "none") return true;
    if (cs.isolation === "isolate" || cs.mixBlendMode !== "normal") return true;
    if (/transform|opacity|filter|z-index/.test(cs.willChange || "")) return true;
    if (/paint|strict|content/.test(cs.contain || "")) return true;
    return false;
  };

  const compararClaves = (a, b) => {
    const n = Math.min(a.length, b.length);
    for (let i = 0; i < n; i++) {
      if (a[i] !== b[i]) return a[i] - b[i];
    }
    return a.length - b.length;
  };

  // -- recorte ------------------------------------------------------------

  const recorteInterior = (el, cs, base) => {
    if (el === document.body) {
      // El overflow de body pasa a la ventana si html lo deja visible.
      const raizCs = estilo(document.documentElement);
      if (raizCs.overflowX === "visible" && raizCs.overflowY === "visible") return base;
    }
    const cx = cs.overflowX !== "visible";
    const cy = cs.overflowY !== "visible";
    if (!cx && !cy) return base;
    const r = el.getBoundingClientRect();
    const x0 = r.left + el.clientLeft;
    const y0 = r.top + el.clientTop;
    const caja = {
      x0: cx ? x0 : -Infinity,
      y0: cy ? y0 : -Infinity,
      x1: cx ? x0 + el.clientWidth : Infinity,
      y1: cy ? y0 + el.clientHeight : Infinity,
    };
    return cortar(base, caja);
  };

  // -- roles --------------------------------------------------------------

  // Devuelve {role, hoja} si el elemento tiene un rol propio, o null.
  // Los campos (input que no es botón nativo, textarea, select y editables)
  // se clasifican antes de mirar role="button": manda lo que permite
  // escribir o elegir, no la etiqueta ARIA.
  const rolPropio = (el, cs) => {
    const n = nombre(el);
    const aria = (el.getAttribute("role") || "").toLowerCase();
    if (esSVG(el)) return { role: "graphic", hoja: true };
    if (n === "input") {
      const t = tipoInput(el);
      if (TIPOS_BOTON.has(t)) return { role: "button", hoja: true };
      if (t === "checkbox" || t === "radio") return { role: "graphic", hoja: true };
      if (t === "range") return { role: "progress", hoja: true };
      if (TIPOS_TEXTO.has(t)) return { role: "textbox", hoja: true };
      return { role: "textbox", hoja: true };
    }
    if (n === "textarea" || n === "select") return { role: "textbox", hoja: true };
    if (el.isContentEditable && !(el.parentElement && el.parentElement.isContentEditable)) {
      return { role: "textbox", hoja: true };
    }
    if (n === "button" || aria === "button") return { role: "button", hoja: true };
    if (ROLES_CAMPO.has(aria)) return { role: "textbox", hoja: true };
    if (n === "img" || n === "video" || aria === "img") return { role: "image", hoja: true };
    if (["canvas", "iframe", "embed", "object"].includes(n)) return { role: "graphic", hoja: true };
    if (n === "progress" || n === "meter" || aria === "progressbar" || aria === "meter") {
      return { role: "progress", hoja: true };
    }
    if (n === "a" && el.hasAttribute("href") && (pintaFondo(cs) || pintaBorde(cs))) {
      return { role: "button", hoja: true };
    }
    if (REGIONES.has(n) || ROLES_REGION.has(aria)) return { role: "region", hoja: false };
    if (!colapsar(el.textContent) && el.children.length === 0 && iconoPseudo(el)) {
      return { role: "graphic", hoja: true };
    }
    return null;
  };

  // Icono hecho con ::before o ::after en un elemento sin texto.
  const iconoPseudo = (el) => {
    for (const p of ["::before", "::after"]) {
      const ps = getComputedStyle(el, p);
      const c = ps.content;
      if (!c || c === "none" || c === "normal" || ps.display === "none") continue;
      if (ps.visibility !== "visible" || parseFloat(ps.opacity) === 0) continue;
      const conTexto = c !== '""' && c !== "''";
      if (conTexto || pinta(ps)) return true;
    }
    return false;
  };

  // ¿Es un campo (algo que permite escribir o elegir)? Ante la duda, sí:
  // también cuenta un contenteditable aunque el navegador no lo haga editable,
  // y un elemento con un rol ARIA de campo (textbox, combobox, listbox,
  // searchbox, spinbutton) en cualquiera de los valores de su atributo role.
  const conRolDeCampo = (e) => rolAria(e).split(/\s+/).some((r) => ROLES_CAMPO.has(r));
  const esCampo = (e) => {
    const n = nombre(e);
    if (n === "input") return !TIPOS_BOTON.has(tipoInput(e));
    if (n === "textarea" || n === "select" || e.isContentEditable) return true;
    if (conRolDeCampo(e)) return true;
    const ce = e.getAttribute("contenteditable");
    return ce !== null && ce.toLowerCase() !== "false";
  };

  const tieneCampo = (el) => {
    for (const e of el.querySelectorAll("*")) {
      if (esCampo(e)) return true;
    }
    return false;
  };

  // Texto visible del botón que está fuera de los campos descendientes, a
  // cualquier profundidad. No se entra en ningún campo.
  const textoFueraDeCampos = (el) => {
    const partes = [];
    const rango = document.createRange();
    const recorrer = (nodo) => {
      for (const h of nodo.childNodes) {
        if (h.nodeType === 3) {
          if (!/\S/.test(h.nodeValue)) continue;
          const p = h.parentElement;
          if (!p || estilo(p).visibility !== "visible") continue;
          rango.selectNodeContents(h);
          let conCaja = false;
          for (const r of rango.getClientRects()) {
            if (r.width > 0 && r.height > 0) { conCaja = true; break; }
          }
          if (conCaja) partes.push(h.nodeValue);
        } else if (h.nodeType === 1) {
          if (esCampo(h) || IGNORADAS.has(nombre(h))) continue;
          recorrer(h);
        }
      }
    };
    recorrer(el);
    return colapsar(partes.join(" "));
  };

  // Ante la duda, no se copia texto: un campo nunca aporta su valor.
  const textoDeBoton = (el) => {
    const n = nombre(el);
    if (n === "input") {
      const t = tipoInput(el);
      if (t === "image") return el.getAttribute("alt") || "";
      if (t === "file" || t === "color") return el.getAttribute("aria-label") || "";
      if (t === "button" || t === "submit" || t === "reset") {
        return el.value || "";  // etiqueta del botón, no un valor escrito
      }
      return "";
    }
    if (n === "textarea" || n === "select" || el.isContentEditable || conRolDeCampo(el)) return "";
    // Con un campo dentro, solo el texto de fuera o, si no hay, el aria-label.
    if (tieneCampo(el)) return textoFueraDeCampos(el) || el.getAttribute("aria-label") || "";
    // Sin campos dentro, el mismo texto de siempre.
    return el.innerText || el.textContent || el.getAttribute("aria-label") || "";
  };

  // -- recorrido ----------------------------------------------------------

  let indice = 0;

  // Devuelve los elementos que cuelgan del ancestro emitido más cercano.
  // Cada uno es {nodo, clave, hijos}.
  const visitar = (el, ruta, ctx) => {
    const n = nombre(el);
    if (IGNORADAS.has(n)) return [];
    const cs = estilo(el);
    if (cs.display === "none") return [];
    if (parseFloat(cs.opacity) === 0) return [];
    if (el.getAttribute("aria-hidden") === "true" && cs.pointerEvents === "none") return [];

    const pre = indice++;
    const visible = cs.visibility === "visible";
    const sinCaja = cs.display === "contents";

    // Recorte que se aplica a este elemento.
    let recorte = ctx.recorte;
    if (cs.position === "fixed") recorte = ctx.recorteFijo;
    else if (cs.position === "absolute") recorte = ctx.recorteAbs;

    // Clave de pintado.
    let clave;
    const hijo = Object.assign({}, ctx);
    if (creaContexto(el, cs)) {
      const z = (posicionado(cs) || enFlexOGrid(el)) ? (zIndice(cs) || 0) : 0;
      const nivel = z < 0 ? -1 : (z === 0 ? 1 : 2);
      clave = ctx.clave.concat([nivel, z, pre]);
      hijo.clave = clave;
      hijo.heredado = null;
    } else if (posicionado(cs)) {
      clave = ctx.clave.concat([1, 0, pre]);
      hijo.heredado = [1, 0];
    } else {
      const h = ctx.heredado || [0, 0];
      clave = ctx.clave.concat([h[0], h[1], pre]);
    }

    const interior = sinCaja ? recorte : recorteInterior(el, cs, recorte);
    hijo.recorte = interior;
    if (posicionado(cs) || creaContexto(el, cs)) hijo.recorteAbs = interior;
    if (cs.transform !== "none" || cs.filter !== "none" || cs.perspective !== "none") {
      hijo.recorteFijo = interior;
    }

    const propio = sinCaja ? null : rolPropio(el, cs);
    let caja = null;
    if (!sinCaja && visible) {
      const c = cortar(deRect(el.getBoundingClientRect()), recorte);
      if (!vacia(c) && !tapado(el, c)) caja = c;
    }

    const base = {
      id: ruta, parent: null, native: nativo(el), box: caja ? aCaja(caja) : null,
      order: 0, font_px: parseFloat(cs.fontSize) || undefined,
    };

    if (propio && propio.hoja) {
      if (!caja) return [];
      const nodo = Object.assign(base, { role: propio.role });
      if (propio.role === "button") {
        const t = limitar(textoDeBoton(el));
        if (t) nodo.text = t;
      }
      if (!["button", "textbox"].includes(propio.role)) delete nodo.font_px;
      return [{ nodo, clave, hijos: [] }];
    }

    // Hijos.
    let items = [];
    const textos = [];
    for (const h of el.childNodes) {
      if (h.nodeType === 3) {
        if (/\S/.test(h.nodeValue)) textos.push(h);
      } else if (h.nodeType === 1) {
        const nombreHijo = nombre(h);
        const indiceHijo = mismoNombre(el, h);
        items = items.concat(visitar(h, ruta + "/" + nombreHijo + "[" + indiceHijo + "]", hijo));
      }
    }

    // Texto directo, con la caja del texto y no la del bloque.
    let itemTexto = null;
    if (textos.length && visible && alfa(cs.color) > 0 && parseFloat(cs.fontSize) > 0) {
      let cajaT = null;
      const rango = document.createRange();
      for (const t of textos) {
        rango.selectNodeContents(t);
        for (const r of rango.getClientRects()) {
          if (r.width > 0 && r.height > 0) cajaT = unir(cajaT, deRect(r));
        }
      }
      if (cajaT) {
        const c = cortar(cajaT, interior);
        if (!vacia(c) && !tapado(el, c)) {
          const texto = limitar(textos.map((t) => t.nodeValue).join(" "));
          if (texto) {
            itemTexto = {
              nodo: {
                id: ruta + "/#text", parent: null, role: "text", native: n,
                box: aCaja(c), order: 0, text: texto, font_px: parseFloat(cs.fontSize),
              },
              clave: clave.concat([0.5]),
              hijos: [],
            };
          }
        }
      }
    }

    let role = propio ? propio.role : null;
    if (!role && caja && pinta(cs)) role = "container";
    const total = items.length + (itemTexto ? 1 : 0);
    if (!role && caja && total >= 2) role = "container";
    if (role && caja) {
      const nodo = Object.assign(base, { role });
      delete nodo.font_px;
      const hijos = itemTexto ? [itemTexto].concat(items) : items;
      return [{ nodo, clave, hijos }];
    }
    return itemTexto ? [itemTexto].concat(items) : items;
  };

  const mismoNombre = (padre, hijo) => {
    let i = 0;
    const n = nombre(hijo);
    for (const h of padre.children) {
      if (h === hijo) return i;
      if (nombre(h) === n) i++;
    }
    return i;
  };

  if (!document.body) return [];
  const raiz = {
    clave: [],
    heredado: null,
    recorte: VENTANA,
    recorteAbs: VENTANA,
    recorteFijo: VENTANA,
  };
  const arbol = visitar(document.body, "body", raiz);

  // Aplanado: parent es el ancestro emitido más cercano.
  const planos = [];
  const aplanar = (items, padre) => {
    for (const it of items) {
      it.nodo.parent = padre;
      planos.push(it);
      aplanar(it.hijos, it.nodo.id);
    }
  };
  aplanar(arbol, null);

  planos.sort((a, b) => compararClaves(a.clave, b.clave));
  return planos.map((it, i) => {
    const n = it.nodo;
    const salida = { id: n.id, parent: n.parent, role: n.role, native: n.native,
      box: n.box, order: i };
    if (n.text) salida.text = n.text;
    if (n.font_px) salida.font_px = n.font_px;
    return salida;
  });
}
