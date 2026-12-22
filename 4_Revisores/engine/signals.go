package reviewers

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Signal es una operación sensible encontrada en una línea añadida por el
// diff. Vale aunque la ruta del archivo no diga nada (p. ej. una cookie de
// sesión en src/app.js): el criterio de riesgo es lo que hace el código.
type Signal struct {
	Kind string `json:"kind"`
	File string `json:"file"` // ruta nueva; si Removed, la ruta en la versión anterior
	Line int    `json:"line"` // línea en la versión nueva (o en la anterior si Removed)
	Text string `json:"text"`
	// Removed: la operación sensible se ELIMINA (p. ej. se retira un control de
	// acceso). Quitar una protección es tan sensible como añadirla.
	Removed bool `json:"removed,omitempty"`
	// InTest: el archivo es una prueba (IsTestPath). Solo anota; no cambia el
	// nivel ni los límites.
	InTest bool `json:"in_test,omitempty"`
}

// Límites de las señales guardadas: por tipo y archivo (para que un archivo
// ruidoso no oculte otros tipos u otros archivos) y en total.
const (
	MaxSignalsPerKindFile = 3
	MaxSignals            = 200
)

var signalRules = []struct {
	kind string
	re   *regexp.Regexp
}{
	{"sesión o cookie", regexp.MustCompile(`(?i)(set-cookie|\.cookies?\s*\(|set_?cookie\s*\(|cookies\.set\s*\(|document\.cookie|cookie-parser|http\.cookie\b|req\.session|request\.session|\bsession\s*\[|\bsession\s*\(\s*\{|express-session|session_start\s*\(|session_cookie|httponly|samesite)`)},
	{"secretos", regexp.MustCompile(`(?i)(process\.env\.[a-z0-9_]*(secret|token|key|passw|pwd|credential)|os\.(getenv|environ)\s*[\[(.]\s*(get\s*\(\s*)?["'][a-z0-9_]*(secret|token|key|passw|pwd|credential)|env::var\s*\(\s*"[a-z0-9_]*(secret|token|key|passw)|secretsmanager|keyvault|secretmanager|vault\.(read|kv)|\b(api|secret|private|access|signing)[_-]?key\b|\bclient[_-]?secret\b|\b(sk|rk)_(live|test)_|\bwhsec_)`)},
	{"hash de contraseñas", regexp.MustCompile(`(?i)(bcrypt|argon2|\bscrypt\b|pbkdf2|hashpw|password_hash\s*\(|password_verify\s*\(|check_password|make_password)`)},
	{"autenticación o tokens", regexp.MustCompile(`(?i)(jwt\.(sign|verify|decode|parse)|jsonwebtoken|authorization["']?\s*[:,=].*bearer|passport\.authenticate|\boauth2?\b|login_required|requires_auth|verify_password)`)},
	{"pagos", regexp.MustCompile(`(?i)(\bstripe\b|\bpaypal\b|braintree|\badyen\b|payment_?intent|\.charges?\.create)`)},
	{"cambio de esquema", regexp.MustCompile(`(?i)(\b(create|alter|drop|truncate)\s+(table|index|column|schema|database)\b|\b(create|drop|alter|rename)_?table\b|\b(add|remove|change|rename|drop)_?column\b|\bmigrations?\.(create|alter|add|run)|\bschema\.(create|alter|drop)|mongoose\.schema\s*\(|new\s+schema\s*\(\s*\{|@entity\b|@column\b|@table\b|^\s*model\s+\w+\s*\{|models\.model\b|db\.column\s*\(|sa\.column\s*\()`)},
	{"criptografía", regexp.MustCompile(`(?i)(createcipheriv|createdecipheriv|crypto\.create(hash|hmac)|crypto/(aes|rsa|cipher|hmac)|hashlib\.(md5|sha1)|\bdes\b.*cipher|\bmath/rand\b|secrets\.token|getrandomvalues)`)},
	// Además de las llamadas clásicas, cuenta la referencia a exec.Command,
	// exec.CommandContext o exec.LookPath sin llamada (var f = exec.CommandContext),
	// el literal "os/exec" con comillas en cualquier posición de la línea
	// (import "os/exec", import ("os/exec"), "os/exec" /* nota */, con o sin
	// alias; "os/execx" no cuenta), la instanciación directa &exec.Cmd{...},
	// y syscall.Exec/ForkExec y os.StartProcess.
	{"ejecución de comandos o código", regexp.MustCompile(`(?i)(\beval\s*\(|exec\.command\s*\(|\bexec\.(command|commandcontext|lookpath|cmd)\b|"os/exec"|\bsyscall\.exec\b|\bsyscall\.forkexec\b|\bos\.startprocess\b|child_process|\bsubprocess\.|os\.system\s*\(|runtime\.getruntime\(\)\.exec|shell\s*=\s*true|\bpickle\.loads?\s*\(|yaml\.load\s*\()`)},
	{"control de acceso", regexp.MustCompile(`(?i)(\bis_?admin\b|\bis_?superuser\b|permission_classes|@preauthorize|\bauthorize\s*\(|has_?permission|chmod\s+0?777)`)},
	{"CORS o protección CSRF", regexp.MustCompile(`(?i)(access-control-allow-(origin|credentials)|\bcors\s*\(|csrf_exempt|csrf\s*[:=]\s*false|x-frame-options|content-security-policy)`)},
	// Idempotencia y deduplicación: un fallo aquí duplica o pierde operaciones
	// (cobros, pedidos, llamadas) sin que ninguna prueba ordinaria lo note.
	{"idempotencia o deduplicación", regexp.MustCompile(`(?i)(idempoten|\bdedup|on\s+conflict\s+(\([^)]*\)\s+)?do\s+nothing|\bsetnx\b|["']nx["']|\bset\b[^\n]*\bnx\b|exactly[-_ ]once)`)},
	// Webhooks y firmas: entrada no confiable que se autentica por una firma.
	{"webhooks o verificación de firmas", regexp.MustCompile(`(?i)(webhook|x-hub-signature|stripe-signature|x-twilio-signature|telnyx-signature|verify_?signature|timingsafeequal|compare_digest|hmac\.equal)`)},
	// Concurrencia: carreras y bloqueos (asignación única, doble gasto, interbloqueos).
	{"concurrencia o bloqueos", regexp.MustCompile(`(?i)(\bfor\s+(no\s+key\s+)?update\b|\bskip\s+locked\b|\bfor\s+share\b|pg_(try_)?advisory|advisory_lock|\bsync\.(rw)?mutex\b|\bredlock\b|isolation\s+level|\bserializable\b|\b(begin|start)\s+transaction\b|\bselect\s+[^\n]*\bfor\s+update)`)},
}

var reHunk = regexp.MustCompile(`^@@ -(\d+)(?:,\d+)? \+(\d+)(?:,\d+)? @@`)

func isDiffHeader(line string) bool {
	return strings.HasPrefix(line, "diff --git ") || strings.HasPrefix(line, "diff --cc ") || strings.HasPrefix(line, "diff --combined ")
}

// markSignalPairs marca los pares de un solo hunk antes de aplicar los límites.
// Para cada forma canónica quedan pendientes líneas de un solo signo, en orden.
func markSignalPairs(lines []string, start int, paired []bool) {
	pending := make(map[string][]int)
	for i := start; i < len(lines); i++ {
		line := lines[i]
		if strings.HasPrefix(line, "@@") || isDiffHeader(line) {
			break
		}
		if len(line) == 0 || (line[0] != '-' && line[0] != '+') {
			continue
		}
		key := strings.Join(strings.Fields(line[1:]), " ")
		if key == "" {
			continue
		}
		queue := pending[key]
		if len(queue) > 0 && lines[queue[0]][0] != line[0] {
			paired[queue[0]], paired[i] = true, true
			pending[key] = queue[1:]
		} else {
			pending[key] = append(queue, i)
		}
	}
}

// BCSX-R07: Señales de operaciones sensibles

// ScanSignals recorre las líneas añadidas y eliminadas de un diff unificado
// (incluidos archivos nuevos y borrados) y devuelve las operaciones sensibles
// con su archivo y línea: las añadidas con la ruta y la línea nuevas, y las
// eliminadas (Removed) con la ruta y la línea de la versión anterior. Los
// archivos de documentación no cuentan. En archivos modificados se omiten
// los pares -/+ del mismo hunk que solo difieren en espacios o tabuladores.
// truncated indica que se alcanzó un límite y hay señales sin listar.
func ScanSignals(diff string) (out []Signal, truncated bool) {
	newFile, oldFile := "", ""
	newLine, oldLine := 0, 0
	skipNew, skipOld, header := true, true, false
	perKey := map[string]int{}
	path := func(raw, prefix string) (string, bool) {
		p := strings.TrimSuffix(raw, "\t")
		if p == "/dev/null" {
			return "", true
		}
		if uq, err := strconv.Unquote(p); err == nil {
			p = uq
		}
		p = strings.TrimPrefix(p, prefix)
		return p, reDocFile.MatchString(p)
	}
	scan := func(text, file string, line int, removed bool) {
		for _, r := range signalRules {
			if !r.re.MatchString(text) {
				continue
			}
			k := r.kind + "\x00" + file + "\x00" + strconv.FormatBool(removed)
			if perKey[k] >= MaxSignalsPerKindFile || len(out) >= MaxSignals {
				truncated = true
				continue
			}
			perKey[k]++
			out = append(out, Signal{Kind: r.kind, File: file, Line: line, Text: redact(clip(strings.TrimSpace(text), 160)), Removed: removed, InTest: IsTestPath(file)})
		}
	}
	lines := strings.Split(diff, "\n")
	paired := make([]bool, len(lines))
	for i, l := range lines {
		switch {
		case isDiffHeader(l):
			newFile, oldFile, skipNew, skipOld, header = "", "", true, true, true
		case header && strings.HasPrefix(l, "--- "):
			oldFile, skipOld = path(strings.TrimPrefix(l, "--- "), "a/")
		case header && strings.HasPrefix(l, "+++ "):
			newFile, skipNew = path(strings.TrimPrefix(l, "+++ "), "b/")
		case header && !strings.HasPrefix(l, "@@"):
			// resto de la cabecera (index, modos, Binary files…)
		case strings.HasPrefix(l, "@@"):
			header = false
			if oldFile != "" && newFile != "" {
				markSignalPairs(lines, i+1, paired)
			}
			if m := reHunk.FindStringSubmatch(l); m != nil {
				oldLine, _ = strconv.Atoi(m[1])
				newLine, _ = strconv.Atoi(m[2])
			}
		case strings.HasPrefix(l, "+"):
			if !paired[i] && !skipNew && newFile != "" {
				scan(l[1:], newFile, newLine, false)
			}
			newLine++
		case strings.HasPrefix(l, "-"):
			if !paired[i] && !skipOld && oldFile != "" {
				scan(l[1:], oldFile, oldLine, true)
			}
			oldLine++
		case strings.HasPrefix(l, " "):
			newLine++
			oldLine++
		}
	}
	return out, truncated
}

var (
	reQuoted  = regexp.MustCompile("([\"'`])[^\"'`]{3,}([\"'`])")
	reKeyLike = regexp.MustCompile(`(?i)\b((sk|rk|pk)_(live|test)_|whsec_|ghp_|gho_|xox[bpas]-|akia)[a-z0-9_-]+`)
)

// redact oculta literales y claves con formato conocido del texto de una
// señal: basta con el tipo y la línea para revisarla en el diff.
func redact(s string) string {
	s = reKeyLike.ReplaceAllString(s, "‹redactado›")
	return reQuoted.ReplaceAllString(s, "${1}…${2}")
}

func clip(s string, n int) string {
	if len([]rune(s)) <= n {
		return s
	}
	return string([]rune(s)[:n]) + "…"
}

// signalReasons resume las señales por tipo y archivo, citando la primera
// línea. Si la señal está en una prueba (InTest), el motivo termina en
// " [prueba]".
func signalReasons(sig []Signal) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range sig {
		k := s.Kind + "\x00" + s.File + "\x00" + strconv.FormatBool(s.Removed)
		if seen[k] {
			continue
		}
		seen[k] = true
		var r string
		if s.Removed {
			r = fmt.Sprintf("operación sensible ELIMINADA del código (%s): %s:%d (versión anterior)", s.Kind, s.File, s.Line)
		} else {
			r = fmt.Sprintf("operación sensible en el código añadido (%s): %s:%d", s.Kind, s.File, s.Line)
		}
		if s.InTest {
			r += " [prueba]"
		}
		out = append(out, r)
	}
	return out
}
