package orchestrator

// Auditoría de la configuración de usuario que heredan las CLI de agentes
// (idea de AgentShield de ECC). bf lanza claude, codex y agy con la
// configuración del usuario; lo que esté ahí (hooks, MCP, plugins, memoria
// global, permisos, variables de entorno) se ejecuta o entra en el contexto de
// cada rol. bf neutraliza lo que puede con banderas (ClaudeIsolationFlags,
// --ignore-user-config, AgyIsolationSettings) y avisa del resto.

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// Niveles de un hallazgo de auditoría.
const (
	AuditInfo = "info"   // presente, neutralizado por bf
	AuditWarn = "aviso"  // entra en el contexto o el entorno de los agentes; bf no puede neutralizarlo
	AuditRisk = "riesgo" // puede desviar tráfico, credenciales o permisos de los agentes
)

// AuditFinding es un elemento de configuración heredado por un agente.
type AuditFinding struct {
	Provider string `json:"provider"`
	Level    string `json:"level"`
	Item     string `json:"item"`
	Detail   string `json:"detail"`
}

// AgyIsolationSettings vacía la lista de comandos permitidos del usuario en agy.
const AgyIsolationSettings = `{"permissions":{"allow":[]}}`

// AgyEditSettings permite comandos dentro de --sandbox para el rol de edición (chef) en agy.
const AgyEditSettings = `{"permissions":{"allow":["command(*)"]}}`

// reSensitiveEnv: variables que desvían el tráfico, cambian la credencial o
// inyectan código en las CLI (no «*_TOKENS», que son límites de salida).
var reSensitiveEnv = regexp.MustCompile(`(?i)(_BASE_URL|_API_KEY|_AUTH_TOKEN|_OAUTH_TOKEN|_CUSTOM_HEADERS|^(HTTPS?|ALL|NO)_PROXY|BEDROCK|VERTEX|FOUNDRY|^NODE_OPTIONS|^NODE_EXTRA_CA_CERTS|^NODE_TLS_REJECT_UNAUTHORIZED|^SSL_CERT_(FILE|DIR)|^REQUESTS_CA_BUNDLE|^CODEX_HOME|^OPENAI_ORG|^GOOGLE_APPLICATION_CREDENTIALS)$|(_BASE_URL|_API_KEY|_AUTH_TOKEN|_OAUTH_TOKEN|_CUSTOM_HEADERS|BEDROCK|VERTEX|FOUNDRY)`)

// AuditEnv revisa los nombres (nunca los valores) del entorno que bf pasa a las CLI.
func AuditEnv(environ []string) []AuditFinding {
	var risky []string
	for _, kv := range environ {
		k, _, _ := strings.Cut(kv, "=")
		if reSensitiveEnv.MatchString(k) {
			risky = append(risky, k)
		}
	}
	if len(risky) == 0 {
		return nil
	}
	sort.Strings(risky)
	return []AuditFinding{{Provider: "entorno", Level: AuditRisk, Item: "variables del proceso",
		Detail: strings.Join(risky, ", ") + " llegan a todas las CLI (pueden desviar tráfico, cambiar la credencial o inyectar código)"}}
}

func readJSONMap(path string) (map[string]any, bool) {
	raw, err := os.ReadFile(path)
	if err != nil || len(strings.TrimSpace(string(raw))) == 0 {
		return nil, false
	}
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		return nil, false
	}
	return m, true
}

func mapKeys(v any) []string {
	m, ok := v.(map[string]any)
	if !ok {
		return nil
	}
	var ks []string
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}

func nonEmptyFile(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && !fi.IsDir() && fi.Size() > 0
}

func nonEmptyDir(p string) bool {
	es, err := os.ReadDir(p)
	return err == nil && len(es) > 0
}

// AuditUserConfig inspecciona la configuración de usuario de los proveedores
// indicados (claude, codex, agy). home vacío = directorio del usuario. Nunca
// devuelve valores, solo nombres de claves.
func AuditUserConfig(home string, providers []string) []AuditFinding {
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	var out []AuditFinding
	add := func(p, lvl, item, detail string) {
		out = append(out, AuditFinding{Provider: p, Level: lvl, Item: item, Detail: detail})
	}
	for _, p := range providers {
		switch p {
		case "claude":
			dir := filepath.Join(home, ".claude")
			if s, ok := readJSONMap(filepath.Join(dir, "settings.json")); ok {
				if ev := mapKeys(s["hooks"]); len(ev) > 0 {
					add(p, AuditInfo, "hooks en settings.json", "eventos "+strings.Join(ev, ", ")+"; desactivados con disableAllHooks")
				}
				var plugins []string
				if m, ok := s["enabledPlugins"].(map[string]any); ok {
					for k, v := range m {
						if b, _ := v.(bool); b {
							plugins = append(plugins, k)
						}
					}
				}
				sort.Strings(plugins)
				if len(plugins) > 0 {
					add(p, AuditInfo, "plugins habilitados", strings.Join(plugins, ", ")+"; sin hooks ni skills (disableAllHooks, --disable-slash-commands) y sin Agent/Task para sus agentes")
				}
				if ks := mapKeys(s["env"]); len(ks) > 0 {
					var risky []string
					for _, k := range ks {
						if reSensitiveEnv.MatchString(k) {
							risky = append(risky, k)
						}
					}
					lvl, extra := AuditWarn, ""
					if len(risky) > 0 {
						lvl, extra = AuditRisk, "; sensibles: "+strings.Join(risky, ", ")
					}
					add(p, lvl, "env en settings.json", "variables "+strings.Join(ks, ", ")+" se aplican a cada rol"+extra)
				}
				if _, ok := s["apiKeyHelper"]; ok {
					add(p, AuditRisk, "apiKeyHelper", "un programa del usuario entrega la credencial en cada llamada")
				}
				if perm, ok := s["permissions"].(map[string]any); ok {
					if allow, ok := perm["allow"].([]any); ok && len(allow) > 0 {
						add(p, AuditInfo, "permissions.allow", fmt.Sprintf("%d regla(s); bf fija --allowedTools/--disallowedTools por rol", len(allow)))
					}
					if dirs, ok := perm["additionalDirectories"].([]any); ok && len(dirs) > 0 {
						add(p, AuditRisk, "permissions.additionalDirectories", fmt.Sprintf("%d directorio(s) extra: el chef con acceptEdits podría escribir fuera del worktree", len(dirs)))
					}
					if mode, _ := perm["defaultMode"].(string); mode == "bypassPermissions" {
						add(p, AuditRisk, "permissions.defaultMode", "bypassPermissions: bf fija --permission-mode solo en el chef")
					}
				}
			}
			if c, ok := readJSONMap(filepath.Join(home, ".claude.json")); ok {
				if ks := mapKeys(c["mcpServers"]); len(ks) > 0 {
					add(p, AuditInfo, "servidores MCP de usuario", strings.Join(ks, ", ")+"; ignorados con --strict-mcp-config")
				}
			}
			if nonEmptyFile(filepath.Join(dir, "CLAUDE.md")) {
				add(p, AuditWarn, "~/.claude/CLAUDE.md", "sus instrucciones entran en el contexto de cada rol de claude")
			}
			if nonEmptyDir(filepath.Join(dir, "rules")) {
				add(p, AuditWarn, "~/.claude/rules/", "reglas de usuario que entran en el contexto de cada rol de claude")
			}
			if nonEmptyDir(filepath.Join(dir, "agents")) {
				add(p, AuditInfo, "~/.claude/agents/", "no invocables: bf deniega Agent/Task")
			}
			if nonEmptyDir(filepath.Join(dir, "skills")) {
				add(p, AuditInfo, "~/.claude/skills/", "desactivadas con --disable-slash-commands")
			}
		case "codex":
			ch := os.Getenv("CODEX_HOME")
			if ch == "" {
				ch = filepath.Join(home, ".codex")
			}
			if items := codexConfigItems(filepath.Join(ch, "config.toml")); len(items) > 0 {
				add(p, AuditInfo, "config.toml", strings.Join(items, ", ")+"; ignorado con --ignore-user-config")
			}
			if nonEmptyFile(filepath.Join(ch, "AGENTS.md")) {
				add(p, AuditWarn, "$CODEX_HOME/AGENTS.md", "sus instrucciones entran en el contexto de cada rol de codex")
			}
			if nonEmptyDir(filepath.Join(ch, "skills")) || nonEmptyDir(filepath.Join(ch, "plugins")) {
				add(p, AuditWarn, "$CODEX_HOME/skills|plugins", "codex puede ofrecerlos al modelo; revisa que no ejecuten nada")
			}
		case "agy":
			g := filepath.Join(home, ".gemini")
			if s, ok := readJSONMap(filepath.Join(g, "antigravity-cli", "settings.json")); ok {
				if perm, ok := s["permissions"].(map[string]any); ok {
					if allow, ok := perm["allow"].([]any); ok && len(allow) > 0 {
						add(p, AuditInfo, "permissions.allow de agy", fmt.Sprintf("%d comando(s) permitidos; vaciados con --settings %s", len(allow), AgyIsolationSettings))
					}
				}
				if ks := mapKeys(s["mcpServers"]); len(ks) > 0 {
					add(p, AuditWarn, "mcpServers de agy", strings.Join(ks, ", ")+"; agy los carga en cada rol")
				}
				if ks := mapKeys(s["hooks"]); len(ks) > 0 {
					add(p, AuditRisk, "hooks de agy", strings.Join(ks, ", ")+"; ejecutan comandos en cada rol de agy y bf no puede desactivarlos")
				}
			}
			if m, ok := readJSONMap(filepath.Join(g, "config", "mcp_config.json")); ok {
				if ks := mapKeys(m["mcpServers"]); len(ks) > 0 {
					add(p, AuditWarn, "servidores MCP de agy", strings.Join(ks, ", ")+"; agy los carga en cada rol")
				}
			}
			if c, ok := readJSONMap(filepath.Join(g, "config", "config.json")); ok {
				if pl, ok := c["plugins"].(map[string]any); ok {
					var on []string
					for k, v := range pl {
						if m, ok := v.(map[string]any); ok {
							if b, _ := m["enabled"].(bool); b {
								on = append(on, k)
							}
						}
					}
					sort.Strings(on)
					if len(on) > 0 {
						add(p, AuditWarn, "plugins de agy", strings.Join(on, ", ")+" habilitados; agy puede usarlos en cada rol")
					}
				}
			}
			for _, f := range []string{"GEMINI.md", "AGENTS.md"} {
				if nonEmptyFile(filepath.Join(g, f)) {
					add(p, AuditWarn, "~/.gemini/"+f, "sus instrucciones entran en el contexto de cada rol de agy")
				}
			}
		}
	}
	return out
}

var reTOMLTable = regexp.MustCompile(`^\[\s*([A-Za-z0-9_.\-"]+)\s*\]`)

// codexConfigItems resume las secciones relevantes de config.toml (sin valores).
func codexConfigItems(path string) []string {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	seen := map[string]bool{}
	var items []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		var item string
		if m := reTOMLTable.FindStringSubmatch(line); m != nil {
			name := strings.Trim(m[1], `"`)
			switch {
			case strings.HasPrefix(name, "mcp_servers."):
				item = "MCP " + strings.TrimPrefix(name, "mcp_servers.")
			case strings.HasPrefix(name, "model_providers"), strings.HasPrefix(name, "hooks"), strings.HasPrefix(name, "profiles"), strings.HasPrefix(name, "shell_environment_policy"):
				item = name
			}
		} else if k, _, ok := strings.Cut(line, "="); ok {
			switch k = strings.TrimSpace(k); k {
			case "notify", "model_provider", "approval_policy", "sandbox_mode", "base_url":
				item = k
			}
		}
		if item != "" && !seen[item] {
			seen[item] = true
			items = append(items, item)
		}
	}
	return items
}

// Providers devuelve los proveedores distintos de un conjunto de agentes.
func Providers(agents ...map[string]Agent) []string {
	return ProvidersWithChains(nil, agents...)
}

// ProvidersWithChains devuelve los proveedores distintos de mapas y cadenas de respaldo.
func ProvidersWithChains(chains map[string][]Agent, agents ...map[string]Agent) []string {
	set := map[string]bool{}
	var addAgent func(a Agent)
	addAgent = func(a Agent) {
		switch c := a.(type) {
		case CLIAgent:
			set[c.Provider] = true
		case ChainAgent:
			for _, x := range c.Agents {
				addAgent(x)
			}
		}
	}
	for _, m := range agents {
		for _, a := range m {
			addAgent(a)
		}
	}
	for _, list := range chains {
		for _, a := range list {
			if c, ok := a.(CLIAgent); ok {
				set[c.Provider] = true
			}
		}
	}
	var out []string
	for p := range set {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

// PrintAudit escribe la auditoría y devuelve cuántos avisos y riesgos hay.
func PrintAudit(w io.Writer, fs []AuditFinding) (warn, risk int) {
	if len(fs) == 0 {
		fmt.Fprintln(w, "Configuración de usuario: nada heredado por los agentes.")
		return 0, 0
	}
	fmt.Fprintln(w, "Configuración de usuario heredada por los agentes:")
	for _, f := range fs {
		fmt.Fprintf(w, "  [%s] %s · %s: %s\n", f.Level, f.Provider, f.Item, f.Detail)
		switch f.Level {
		case AuditWarn:
			warn++
		case AuditRisk:
			risk++
		}
	}
	return warn, risk
}
