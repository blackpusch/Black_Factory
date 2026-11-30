package ring

// Detector de comandos destructivos (inspirado en GateGuard de ECC).
//
// Los comandos de verificación y las comprobaciones rojas los redacta un
// agente; antes de ejecutarlos se rechazan los que borran, reescriben historia,
// publican o destruyen datos. El análisis es léxico y conservador: separa la
// línea en comandos (; && || | & salto de línea, subshells, $(...) y `...`),
// quita envoltorios (sudo, env, timeout, nice, xargs...), entra en sh -c / eval
// / powershell -Command y no mira el texto entre comillas que solo es un
// argumento (echo "rm -rf /") ni el cuerpo de los heredocs.

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// ErrDestructiveCommand indica un comando rechazado por el detector.
var ErrDestructiveCommand = errors.New("comando destructivo rechazado")

// AllowDestructiveEnv desactiva el detector (solo para uso humano consciente).
const AllowDestructiveEnv = "GENGIS_ALLOW_DESTRUCTIVE"

// CheckCommand devuelve ErrDestructiveCommand (con el motivo) si el comando es destructivo.
func CheckCommand(command string) error {
	if os.Getenv(AllowDestructiveEnv) == "1" {
		return nil
	}
	if reason, bad := DestructiveReason(command); bad {
		return fmt.Errorf("%w: %s en %q (si es intencionado, %s=1)", ErrDestructiveCommand, reason, command, AllowDestructiveEnv)
	}
	return nil
}

var (
	reCurlPipeShell = regexp.MustCompile(`(?i)\b(curl|wget|iwr|invoke-webrequest|irm|invoke-restmethod)\b[^|\n]*\|\s*(\S*/)?((sudo|doas|env)(\s+-\S+)*\s+)?(\S*/)?((ba|z|da|k)?sh|iex|invoke-expression|python3?|node|perl|ruby)\b`)
	reFetchSubst    = regexp.MustCompile(`(?i)(\$\(|<\(|` + "`" + `)\s*(\S*/)?(curl|wget|iwr|irm)\b`)
	reSQL           = regexp.MustCompile(`(?i)\b(drop\s+(table|database|schema|index|view)\b|truncate(\s+table)?\s+\w+|delete\s+from\b)`)
	reDevWrite      = regexp.MustCompile(`>\s*/dev/(sd|hd|disk|rdisk|nvme|mmcblk)`)
	reInterpDanger  = regexp.MustCompile(`(?i)rmtree|os\.remove|os\.unlink|os\.rmdir|unlinkSync|rmSync|rmdirSync|os\.system|subprocess|child_process|execSync|spawnSync|\bsystem\s*\(|\bexec\s*\(|File\.delete|FileUtils\.rm|\bunlink\s*\(`)
)

var (
	shellProgs  = map[string]bool{"sh": true, "bash": true, "zsh": true, "dash": true, "ksh": true, "fish": true, "eval": true, "source": true, ".": true}
	sqlProgs    = map[string]bool{"psql": true, "mysql": true, "mariadb": true, "sqlite3": true, "sqlcmd": true, "mongo": true, "mongosh": true, "clickhouse-client": true, "duckdb": true}
	interpProgs = map[string]bool{"python": true, "python3": true, "node": true, "perl": true, "ruby": true, "deno": true, "bun": true}
)

// DestructiveReason devuelve un motivo legible si el comando es destructivo.
func DestructiveReason(command string) (string, bool) {
	return analyze(command, 0)
}

func analyze(command string, depth int) (string, bool) {
	if depth > 8 {
		return "anidamiento excesivo de shells", true
	}
	body, docs := stripHeredocs(command)
	masked := maskQuotes(body)
	if reCurlPipeShell.MatchString(masked) {
		return "descarga ejecutada por un intérprete", true
	}
	if reFetchSubst.MatchString(body) {
		return "descarga sustituida en un comando", true
	}
	if reDevWrite.MatchString(masked) {
		return "escritura directa a un disco", true
	}
	segs, subs := splitShell(body)
	for _, s := range subs {
		if r, bad := analyze(s, depth+1); bad {
			return r, true
		}
	}
	for _, words := range segs {
		if w, _ := unwrap(words); len(w) > 0 && sqlProgs[prog(w[0])] && reSQL.MatchString(body) {
			return "SQL destructivo enviado a un cliente de base de datos", true
		}
		if r, bad := checkWords(words, depth); bad {
			return r, true
		}
	}
	// El cuerpo de un heredoc es texto, salvo si lo lee una shell, un
	// intérprete o un cliente SQL.
	for _, d := range docs {
		dsegs, _ := splitShell(d.opener)
		for _, words := range dsegs {
			w, _ := unwrap(words)
			if len(w) == 0 {
				continue
			}
			switch p := prog(w[0]); {
			case shellProgs[p]:
				if r, bad := analyze(d.body, depth+1); bad {
					return "heredoc a " + p + ": " + r, true
				}
			case sqlProgs[p]:
				if reSQL.MatchString(d.body) {
					return "SQL destructivo en un heredoc", true
				}
			case interpProgs[p]:
				if reInterpDanger.MatchString(d.body) {
					return "heredoc a " + p + " que borra o ejecuta procesos", true
				}
			}
		}
	}
	return "", false
}

type heredoc struct{ opener, body string }

// stripHeredocs separa el cuerpo de los heredocs (<<EOF ... EOF) de la línea de
// comandos. Si un delimitador no se cierra, devuelve el texto entero (se
// analiza todo: mejor un falso positivo que esconder líneas).
func stripHeredocs(s string) (string, []heredoc) {
	lines := strings.Split(s, "\n")
	var out []string
	var docs []heredoc
	var pending []string
	var body []string
	opener := ""
	for _, ln := range lines {
		if len(pending) > 0 {
			if strings.TrimSpace(ln) == pending[0] {
				pending = pending[1:]
				docs = append(docs, heredoc{opener: opener, body: strings.Join(body, "\n")})
				body = nil
			} else {
				body = append(body, ln)
			}
			continue
		}
		out = append(out, ln)
		pending = heredocDelims(ln)
		opener = ln
	}
	if len(pending) > 0 {
		return s, nil
	}
	return strings.Join(out, "\n"), docs
}

// maskQuotes sustituye por espacios el contenido entre comillas y las
// expansiones aritméticas $((...)): lo que queda es la estructura de comandos.
func maskQuotes(s string) string {
	rs := []rune(s)
	for i := 0; i < len(rs); i++ {
		switch {
		case rs[i] == '\\' && i+1 < len(rs):
			i++
		case rs[i] == '\'' || rs[i] == '"':
			q := rs[i]
			j := i + 1
			for j < len(rs) && rs[j] != q {
				if q == '"' && rs[j] == '\\' && j+1 < len(rs) {
					rs[j] = ' '
					j++
				}
				if rs[j] != '\n' {
					rs[j] = ' '
				}
				j++
			}
			i = j
		case rs[i] == '$' && i+2 < len(rs) && rs[i+1] == '(' && rs[i+2] == '(':
			end := matchParen(rs, i+1)
			for k := i; k <= end && k < len(rs); k++ {
				if rs[k] != '\n' {
					rs[k] = ' '
				}
			}
			i = end
		}
	}
	return string(rs)
}

var reHeredoc = regexp.MustCompile(`<<-?\s*(?:'([^']+)'|"([^"]+)"|\\?([A-Za-z_][A-Za-z0-9_]*))`)

// heredocDelims devuelve los delimitadores de los heredocs que abre la línea,
// ignorando «<<» dentro de comillas o de $((...)).
func heredocDelims(line string) []string {
	masked := maskQuotes(line)
	var d []string
	for _, loc := range reHeredoc.FindAllStringSubmatchIndex(line, -1) {
		if loc[0] > 0 && line[loc[0]-1] == '<' || strings.HasPrefix(line[loc[0]:], "<<<") {
			continue
		}
		if masked[loc[0]:loc[0]+2] != "<<" {
			continue // dentro de comillas o aritmética
		}
		for g := 1; g <= 3; g++ {
			if loc[2*g] >= 0 {
				d = append(d, line[loc[2*g]:loc[2*g+1]])
				break
			}
		}
	}
	return d
}

// splitShell parte la línea en comandos (listas de palabras sin comillas) y
// devuelve aparte el contenido de $(...) y `...`, que se analiza como comandos.
func splitShell(s string) (segs [][]string, subs []string) {
	var words []string
	var cur strings.Builder
	inWord := false
	flushWord := func() {
		if inWord {
			words = append(words, cur.String())
			cur.Reset()
			inWord = false
		}
	}
	flushSeg := func() {
		flushWord()
		if len(words) > 0 {
			segs = append(segs, words)
			words = nil
		}
	}
	rs := []rune(s)
	for i := 0; i < len(rs); i++ {
		c := rs[i]
		switch {
		case c == '\\' && i+1 < len(rs):
			i++
			cur.WriteRune(rs[i])
			inWord = true
		case c == '\'':
			j := i + 1
			for j < len(rs) && rs[j] != '\'' {
				j++
			}
			cur.WriteString(string(rs[i+1 : min(j, len(rs))]))
			inWord = true
			i = j
		case c == '"':
			j := i + 1
			for j < len(rs) && rs[j] != '"' {
				if rs[j] == '\\' {
					j++
				} else if rs[j] == '$' && j+1 < len(rs) && rs[j+1] == '(' {
					end := matchParen(rs, j+1)
					subs = append(subs, string(rs[j+2:end]))
					j = end
				} else if rs[j] == '`' {
					end := j + 1
					for end < len(rs) && rs[end] != '`' {
						end++
					}
					subs = append(subs, string(rs[j+1:min(end, len(rs))]))
					j = end
				}
				j++
			}
			cur.WriteString(string(rs[i+1 : min(j, len(rs))]))
			inWord = true
			i = j
		case c == '$' && i+1 < len(rs) && rs[i+1] == '(':
			end := matchParen(rs, i+1)
			subs = append(subs, string(rs[i+2:end]))
			cur.WriteString("SUBST")
			inWord = true
			i = end
		case c == '`':
			end := i + 1
			for end < len(rs) && rs[end] != '`' {
				end++
			}
			subs = append(subs, string(rs[i+1:min(end, len(rs))]))
			cur.WriteString("SUBST")
			inWord = true
			i = end
		case (c == '{' || c == '}') && !inWord:
			flushSeg()
		case c == ';' || c == '&' || c == '|' || c == '\n' || c == '(' || c == ')':
			flushSeg()
		case c == ' ' || c == '\t' || c == '\r':
			flushWord()
		default:
			cur.WriteRune(c)
			inWord = true
		}
	}
	flushSeg()
	return segs, subs
}

// matchParen devuelve el índice del ')' que cierra el '(' en open (o len-1).
func matchParen(rs []rune, open int) int {
	depth := 0
	for k := open; k < len(rs); k++ {
		switch rs[k] {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return k
			}
		}
	}
	return len(rs) - 1
}

var reAssign = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)

// wrapperValued: envoltorios que solo ejecutan otro comando, con las opciones
// cortas que llevan un valor como palabra aparte.
var wrapperValued = map[string]string{
	"sudo": "ugChprtUD", "doas": "uC", "env": "uCS", "nice": "n", "nohup": "", "command": "",
	"exec": "a", "time": "fo", "stdbuf": "ioe", "ionice": "cnp", "xargs": "IiLnPsEda", "busybox": "", "!": "",
	"caffeinate": "tw", "chronic": "", "unbuffer": "",
}

// unwrap quita asignaciones y envoltorios. Si el envoltorio parte una cadena
// en comandos (env -S "..."), devuelve esa cadena en split para analizarla.
func unwrap(w []string) (rest []string, split string) {
	for len(w) > 0 {
		p := prog(w[0])
		if reAssign.MatchString(w[0]) {
			w = w[1:]
			continue
		}
		if p == "timeout" || p == "gtimeout" {
			w = w[1:]
			for len(w) > 0 && strings.HasPrefix(w[0], "-") {
				opt := w[0]
				w = w[1:]
				if (opt == "-s" || opt == "-k" || opt == "--signal" || opt == "--kill-after") && len(w) > 0 {
					w = w[1:]
				}
			}
			if len(w) > 0 {
				w = w[1:] // duración
			}
			continue
		}
		valued, ok := wrapperValued[p]
		if !ok {
			return w, ""
		}
		w = w[1:]
		for len(w) > 0 && (strings.HasPrefix(w[0], "-") || (p == "env" && reAssign.MatchString(w[0]))) {
			opt := w[0]
			w = w[1:]
			if opt == "--" {
				break
			}
			if len(opt) == 2 && opt[0] == '-' && strings.ContainsRune(valued, rune(opt[1])) && len(w) > 0 {
				if p == "env" && opt == "-S" {
					return nil, strings.Join(w, " ")
				}
				w = w[1:]
			}
		}
	}
	return w, ""
}

func prog(word string) string {
	p := strings.ToLower(filepath.Base(strings.ReplaceAll(word, `\`, "/")))
	return strings.TrimSuffix(strings.TrimSuffix(p, ".exe"), ".cmd")
}

func hasFlag(args []string, short string, long ...string) bool {
	for _, a := range args {
		if a == "--" {
			return false
		}
		for _, l := range long {
			if a == l || strings.HasPrefix(a, l+"=") {
				return true
			}
		}
		if short != "" && len(a) > 1 && a[0] == '-' && a[1] != '-' && strings.ContainsAny(a[1:], short) {
			return true
		}
	}
	return false
}

func lowerAll(w []string) []string {
	out := make([]string, len(w))
	for i, s := range w {
		out[i] = strings.ToLower(s)
	}
	return out
}

func checkWords(words []string, depth int) (string, bool) {
	w, split := unwrap(words)
	if split != "" {
		return analyze(split, depth+1)
	}
	if len(w) == 0 {
		return "", false
	}
	p, args := prog(w[0]), w[1:]
	la := lowerAll(args)
	switch p {
	case "sh", "bash", "zsh", "dash", "ksh", "fish":
		for i, a := range args {
			if (a == "-c" || (strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--") && strings.Contains(a, "c"))) && i+1 < len(args) {
				return analyze(args[i+1], depth+1)
			}
		}
	case "eval":
		return analyze(strings.Join(args, " "), depth+1)
	case "powershell", "pwsh":
		for i, a := range la {
			if (a == "-command" || a == "-c") && i+1 < len(args) {
				return analyze(strings.Join(args[i+1:], " "), depth+1)
			}
			if a == "-encodedcommand" || a == "-enc" || a == "-e" {
				return "PowerShell con comando codificado", true
			}
		}
	case "cmd":
		for i, a := range la {
			if (a == "/c" || a == "/k") && i+1 < len(args) {
				return analyze(strings.Join(args[i+1:], " "), depth+1)
			}
		}
	case "python", "python3", "node", "perl", "ruby", "deno", "bun":
		for i, a := range args {
			if (a == "-c" || a == "-e" || a == "--eval" || a == "-p") && i+1 < len(args) && reInterpDanger.MatchString(args[i+1]) {
				return p + " " + a + " que borra o ejecuta procesos", true
			}
		}
	case "rm":
		if hasFlag(args, "rRf", "--recursive", "--force") {
			return "rm recursivo o forzado", true
		}
	case "rmdir", "rd":
		if hasFlag(la, "", "/s") {
			return "borrado recursivo de directorio", true
		}
	case "del", "erase":
		if hasFlag(la, "", "/s", "/q", "/f") {
			return "borrado masivo (del /s /q /f)", true
		}
	case "remove-item", "ri", "rmdir.ps1":
		if hasFlag(la, "", "-recurse", "-force", "-r") {
			return "Remove-Item recursivo o forzado", true
		}
	case "shred", "wipefs", "fdisk", "sfdisk", "parted", "format", "diskpart":
		return p + " destruye datos de disco", true
	case "dd":
		for _, a := range args {
			if strings.HasPrefix(a, "of=") {
				return "dd con of=", true
			}
		}
	case "diskutil":
		for _, a := range la {
			if strings.HasPrefix(a, "erase") || a == "partitiondisk" || a == "zerodisk" || a == "randomdisk" {
				return "diskutil borra un disco", true
			}
		}
	case "chmod", "chown", "chgrp":
		if hasFlag(args, "R", "--recursive") {
			for _, a := range args {
				if a == "/" || a == "~" || a == "/*" || strings.HasPrefix(a, "$home") || strings.HasPrefix(a, "$HOME") {
					return p + " recursivo sobre la raíz o el home", true
				}
			}
		}
	case "find":
		for i, a := range la {
			if a == "-delete" {
				return "find -delete", true
			}
			if (a == "-exec" || a == "-execdir" || a == "-ok") && i+1 < len(args) {
				if r, bad := checkWords(args[i+1:], depth); bad {
					return "find -exec: " + r, true
				}
				if prog(args[i+1]) == "rm" {
					return "find -exec rm", true
				}
			}
		}
	case "git":
		return checkGit(args)
	case "psql", "mysql", "mariadb", "sqlite3", "sqlcmd", "mongo", "mongosh", "clickhouse-client", "duckdb":
		if reSQL.MatchString(strings.Join(args, " ")) {
			return "SQL destructivo (DROP/TRUNCATE/DELETE FROM)", true
		}
		for _, a := range la {
			if strings.Contains(a, "dropdatabase") || strings.Contains(a, ".drop(") {
				return "borrado de base de datos", true
			}
		}
	case "kill":
		return checkKill(args)
	case "dropdb", "mkfs", "killall", "pkill", "shutdown", "reboot", "halt", "poweroff", "launchctl", "systemctl":
		if p == "killall" || p == "pkill" {
			return p + " termina procesos ajenos a la verificación", true
		}
		if p == "systemctl" || p == "launchctl" {
			for _, a := range la {
				if a == "stop" || a == "disable" || a == "unload" || a == "bootout" || a == "remove" || a == "mask" {
					return p + " " + a, true
				}
			}
			return "", false
		}
		return p + " es destructivo", true
	case "truncate":
		return "truncate vacía archivos", true
	case "npm", "pnpm", "yarn", "cargo", "twine", "gh", "docker", "kubectl", "terraform", "helm":
		return checkPublish(p, la)
	}
	if strings.HasPrefix(p, "mkfs") {
		return "mkfs formatea un disco", true
	}
	return "", false
}

func checkGit(args []string) (string, bool) {
	// Salta opciones globales (-C dir, -c k=v, --git-dir=...).
	i := 0
	for i < len(args) && strings.HasPrefix(args[i], "-") {
		if (args[i] == "-C" || args[i] == "-c" || args[i] == "--git-dir" || args[i] == "--work-tree" || args[i] == "--namespace" || args[i] == "--exec-path") && i+1 < len(args) {
			i++
		}
		i++
	}
	if i >= len(args) {
		return "", false
	}
	sub, rest := strings.ToLower(args[i]), args[i+1:]
	switch sub {
	case "push":
		return "git push publica fuera del worktree", true
	case "reset":
		if hasFlag(rest, "", "--hard", "--merge", "--keep", "--soft") {
			return "git reset --hard/--soft", true
		}
		for _, a := range rest {
			if strings.ContainsAny(a, "~^@") {
				return "git reset mueve la rama", true
			}
		}
	case "rebase":
		return "git rebase reescribe historia", true
	case "commit":
		if hasFlag(rest, "", "--amend") {
			return "git commit --amend reescribe historia", true
		}
	case "rm":
		if hasFlag(rest, "rf", "--force") {
			return "git rm recursivo o forzado", true
		}
	case "switch":
		if hasFlag(rest, "f", "--force", "--discard-changes") {
			return "git switch descarta cambios", true
		}
	case "clean":
		if hasFlag(rest, "n", "--dry-run") {
			return "", false
		}
		if hasFlag(rest, "fdxX", "--force") {
			return "git clean", true
		}
	case "checkout":
		if hasFlag(rest, "f", "--force") {
			return "git checkout --force", true
		}
		for _, a := range rest {
			if a == "--" || a == "." {
				return "git checkout descarta cambios", true
			}
		}
	case "restore":
		if hasFlag(rest, "S", "--staged") && !hasFlag(rest, "W", "--worktree") {
			return "", false
		}
		return "git restore descarta cambios", true
	case "branch":
		if hasFlag(rest, "dDmMf", "--delete", "--force", "--move") {
			return "git branch borra o mueve ramas", true
		}
	case "tag":
		if hasFlag(rest, "df", "--delete", "--force") {
			return "git tag borra o reescribe etiquetas", true
		}
	case "stash":
		if len(rest) > 0 && (rest[0] == "drop" || rest[0] == "clear") {
			return "git stash " + rest[0], true
		}
	case "filter-branch", "filter-repo", "replace":
		return "git " + sub + " reescribe historia", true
	case "update-ref":
		if hasFlag(rest, "d", "--stdin") {
			return "git update-ref borra referencias", true
		}
	case "reflog":
		if len(rest) > 0 && (rest[0] == "expire" || rest[0] == "delete") {
			return "git reflog " + rest[0], true
		}
	case "gc":
		for _, a := range rest {
			if strings.HasPrefix(a, "--prune") {
				return "git gc --prune", true
			}
		}
	case "worktree":
		if len(rest) > 0 && (rest[0] == "remove" || rest[0] == "prune") {
			return "git worktree " + rest[0], true
		}
	case "remote":
		if len(rest) > 0 && (rest[0] == "remove" || rest[0] == "rm" || rest[0] == "set-url" || rest[0] == "add") {
			return "git remote " + rest[0], true
		}
	case "config":
		for _, a := range rest {
			if a == "--global" || a == "--system" {
				return "git config global", true
			}
		}
	}
	return "", false
}

func checkPublish(p string, la []string) (string, bool) {
	has := func(xs ...string) bool {
		for _, a := range la {
			for _, x := range xs {
				if a == x {
					return true
				}
			}
		}
		return false
	}
	switch p {
	case "npm", "pnpm", "yarn":
		if has("publish", "unpublish", "deprecate") {
			return p + " publica un paquete", true
		}
	case "cargo":
		if has("publish", "yank") {
			return "cargo publish", true
		}
	case "twine":
		if has("upload") {
			return "twine upload", true
		}
	case "gh":
		if has("release", "pr", "issue", "repo", "api", "secret", "workflow") {
			return "gh actúa sobre GitHub", true
		}
	case "docker":
		if has("push", "rm", "rmi", "prune", "kill") {
			return "docker modifica estado externo (push/rm/prune/kill)", true
		}
	case "kubectl", "helm":
		if has("delete", "apply", "uninstall", "replace", "patch", "drain", "scale") {
			return p + " modifica un clúster", true
		}
	case "terraform":
		if has("apply", "destroy", "import") {
			return "terraform modifica infraestructura", true
		}
	}
	return "", false
}

var reNegPID = regexp.MustCompile(`^-\d+$`)

// checkKill solo admite matar procesos que la propia verificación lanzó
// ($!, %N o una variable que lo guarda), nunca grupos (-1, -PGID) ni al padre.
func checkKill(args []string) (string, bool) {
	opts := true
	for i, a := range args {
		switch {
		case opts && a == "--":
			opts = false
		case opts && i == 0 && strings.HasPrefix(a, "-"): // señal: -9, -KILL
		case opts && (a == "-s" || a == "-n") && i+1 < len(args):
		case opts && i > 0 && (args[i-1] == "-s" || args[i-1] == "-n"): // valor de la señal
		case reNegPID.MatchString(a):
			return "kill a un grupo de procesos (" + a + ")", true
		case opts && strings.HasPrefix(a, "-"):
		case a == "$$" || a == "$PPID" || a == "${PPID}":
			return "kill del propio proceso o su padre", true
		case a == "$!" || strings.HasPrefix(a, "%") || strings.HasPrefix(a, "$"):
			opts = false
		default:
			return "kill sobre procesos ajenos a la verificación (solo $!, %N o $VAR)", true
		}
	}
	return "", false
}
