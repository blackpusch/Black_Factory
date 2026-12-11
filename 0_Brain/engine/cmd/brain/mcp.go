package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strconv"
	"strings"

	"blackfactory/brain"
)

const (
	mcpDefaultProtocolVersion = "2024-11-05"
	mcpMaxMessageBytes        = 8 * 1024 * 1024 // 8 MiB por mensaje JSON-RPC
)

var mcpSupportedVersions = map[string]bool{
	"2024-11-05": true,
	"2025-03-26": true,
	"2025-06-18": true,
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type mcpTool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
	Annotations map[string]any `json:"annotations,omitempty"`
}

type mcpTextContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type mcpCallToolResult struct {
	Content []mcpTextContent `json:"content"`
	IsError bool             `json:"isError,omitempty"`
}

type mcpServer struct {
	vaultRoot    string
	dbPath       string
	defaultRepos map[string]string
	svc          BrainService
}

func cmdMCP(args []string, in io.Reader, out, errOut io.Writer, svc BrainService) int {
	fs := flag.NewFlagSet("brain mcp", flag.ContinueOnError)
	fs.SetOutput(errOut)
	var vaultRoot, dbPath string
	var repoFlags stringListFlag
	fs.StringVar(&vaultRoot, "vault", "", "Ruta de la boveda local")
	fs.StringVar(&dbPath, "db", "", "Ruta de brain.db")
	fs.Var(&repoFlags, "repo", "Mapeo proyecto=ruta_repo por defecto para brain_verify")

	reordered := reorderFlags(args, nil, map[string]bool{
		"vault": true, "db": true, "repo": true,
	})
	if err := fs.Parse(reordered); err != nil {
		return 1
	}
	if vaultRoot == "" && fs.NArg() > 0 {
		vaultRoot = fs.Arg(0)
	}
	vaultRoot = resolveVaultPath(vaultRoot)
	repos, err := parseRepoMappings(repoFlags)
	if err != nil {
		fmt.Fprintf(errOut, "error: %v\n", err)
		return 1
	}

	srv := &mcpServer{
		vaultRoot:    vaultRoot,
		dbPath:       dbPath,
		defaultRepos: repos,
		svc:          svc,
	}
	if err := srv.serve(in, out); err != nil {
		fmt.Fprintf(errOut, "error mcp: %v\n", err)
		return 1
	}
	return 0
}

func (s *mcpServer) serve(in io.Reader, out io.Writer) error {
	br := bufio.NewReaderSize(in, 64*1024)
	for {
		payload, framed, err := readMCPFrame(br)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if len(bytes.TrimSpace(payload)) == 0 {
			continue
		}
		resp, send := s.handleMessage(payload)
		if !send {
			continue
		}
		rawResp, err := json.Marshal(resp)
		if err != nil {
			return err
		}
		if framed {
			if _, err := fmt.Fprintf(out, "Content-Length: %d\r\n\r\n", len(rawResp)); err != nil {
				return err
			}
			if _, err := out.Write(rawResp); err != nil {
				return err
			}
		} else {
			if _, err := out.Write(append(rawResp, '\n')); err != nil {
				return err
			}
		}
	}
}

// readMCPFrame soporta tanto JSON-RPC delimitado por saltos de línea (estándar
// MCP stdio) como encabezados Content-Length: N\r\n\r\n.
func readMCPFrame(br *bufio.Reader) (payload []byte, contentLengthFramed bool, err error) {
	for {
		line, readErr := br.ReadBytes('\n')
		if len(line) == 0 && readErr != nil {
			return nil, false, readErr
		}
		trimmed := strings.TrimSpace(string(line))
		if trimmed == "" {
			if readErr != nil {
				return nil, false, readErr
			}
			continue
		}
		if strings.HasPrefix(strings.ToLower(trimmed), "content-length:") {
			valStr := strings.TrimSpace(trimmed[len("content-length:"):])
			n, convErr := strconv.Atoi(valStr)
			if convErr != nil || n < 0 || n > mcpMaxMessageBytes {
				return nil, true, fmt.Errorf("Content-Length invalido: %q", valStr)
			}
			// Consumir cabeceras restantes hasta la línea vacía.
			for {
				hline, hErr := br.ReadBytes('\n')
				if hErr != nil && len(hline) == 0 {
					return nil, true, hErr
				}
				if strings.TrimSpace(string(hline)) == "" {
					break
				}
			}
			buf := make([]byte, n)
			if _, fullErr := io.ReadFull(br, buf); fullErr != nil {
				return nil, true, fullErr
			}
			return buf, true, nil
		}
		if len(line) > mcpMaxMessageBytes {
			return nil, false, errors.New("mensaje JSON-RPC excede tamano maximo")
		}
		return bytes.TrimSpace(line), false, nil
	}
}

func isNotification(id json.RawMessage) bool {
	t := strings.TrimSpace(string(id))
	return t == ""
}

func (s *mcpServer) handleMessage(payload []byte) (rpcResponse, bool) {
	var req rpcRequest
	if err := json.Unmarshal(payload, &req); err != nil {
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      json.RawMessage("null"),
			Error:   &rpcError{Code: -32700, Message: "JSON invalido: " + err.Error()},
		}, true
	}
	if req.JSONRPC != "2.0" || strings.TrimSpace(req.Method) == "" {
		id := req.ID
		if len(id) == 0 {
			id = json.RawMessage("null")
		}
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      id,
			Error:   &rpcError{Code: -32600, Message: "peticion JSON-RPC 2.0 invalida"},
		}, true
	}
	if isNotification(req.ID) {
		// Las notificaciones JSON-RPC (p. ej. notifications/initialized) no llevan respuesta.
		return rpcResponse{}, false
	}

	switch req.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(req.Params, &p)
		ver := mcpDefaultProtocolVersion
		if mcpSupportedVersions[p.ProtocolVersion] {
			ver = p.ProtocolVersion
		}
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"protocolVersion": ver,
				"capabilities": map[string]any{
					"tools": map[string]any{"listChanged": false},
				},
				"serverInfo": map[string]any{
					"name":    "blackfactory-brain",
					"version": "1.0.0",
				},
			},
		}, true

	case "ping":
		return rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{}}, true

	case "tools/list":
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  map[string]any{"tools": mcpToolsCatalog()},
		}, true

	case "tools/call":
		res, rpcErr := s.callTool(req.Params)
		if rpcErr != nil {
			return rpcResponse{JSONRPC: "2.0", ID: req.ID, Error: rpcErr}, true
		}
		return rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: res}, true

	default:
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &rpcError{Code: -32601, Message: "metodo no soportado: " + req.Method},
		}, true
	}
}

func mcpToolsCatalog() []mcpTool {
	return []mcpTool{
		{
			Name:        "brain_query",
			Description: "Busca documentos OKF en el indice SQLite FTS5/BM25 de 0_Brain en solo lectura.",
			Annotations: map[string]any{"readOnlyHint": true},
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"query":   map[string]any{"type": "string", "description": "Consulta FTS5 (vacia para filtrar solo por metadatos)"},
					"project": map[string]any{"type": "string", "description": "Filtro opcional por proyecto"},
					"type":    map[string]any{"type": "string", "description": "Filtro opcional por tipo OKF (wiki, adr, ftd, spec, constitution, risk_zones)"},
					"tag":     map[string]any{"type": "string", "description": "Filtro opcional por etiqueta exacta"},
					"limit":   map[string]any{"type": "integer", "description": "Maximo de resultados (por defecto 20)"},
				},
			},
		},
		{
			Name:        "brain_context",
			Description: "Devuelve los documentos transversales (constitution, risk_zones) y la documentacion cuyo covers_paths cubre los archivos consultados.",
			Annotations: map[string]any{"readOnlyHint": true},
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"files"},
				"properties": map[string]any{
					"files":   map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Rutas relativas de archivos a consultar"},
					"project": map[string]any{"type": "string", "description": "Proyecto objetivo"},
				},
			},
		},
		{
			Name:        "brain_verify",
			Description: "Valida el esquema OKF, enlaces internos, reglas de seguridad G4 y drift Git opcional sobre la boveda.",
			Annotations: map[string]any{"readOnlyHint": true},
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"fail_on_drift": map[string]any{"type": "boolean", "description": "Marca error si existe drift respecto a verified_head"},
					"repos":         map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}, "description": "Mapa opcional proyecto -> ruta_repositorio"},
				},
			},
		},
		{
			Name:        "brain_propose",
			Description: "Crea una propuesta gobernada BrainPatch en _proposals/ sin alterar documentos activos de la boveda.",
			Annotations: map[string]any{"readOnlyHint": false},
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"target_path", "content"},
				"properties": map[string]any{
					"target_path":   map[string]any{"type": "string", "description": "Ruta relativa destino en la boveda (p. ej. wiki/modulo.md)"},
					"title":         map[string]any{"type": "string", "description": "Titulo del documento"},
					"project":       map[string]any{"type": "string", "description": "Proyecto (por defecto black-factory)"},
					"doc_id":        map[string]any{"type": "string", "description": "ID OKF opcional"},
					"doc_type":      map[string]any{"type": "string", "description": "Tipo OKF opcional"},
					"status":        map[string]any{"type": "string", "description": "Estado OKF opcional"},
					"operation":     map[string]any{"type": "string", "description": "create o update"},
					"author_role":   map[string]any{"type": "string", "description": "Rol del agente que propone"},
					"reason":        map[string]any{"type": "string", "description": "Justificacion del cambio"},
					"tags":          map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"covers_paths":  map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"verified_head": map[string]any{"type": "string", "description": "Commit Git verificado opcional"},
					"content":       map[string]any{"type": "string", "description": "Contenido Markdown propuesto"},
				},
			},
		},
		{
			Name:        "brain_apply",
			Description: "Aplica un BrainPatch existente validando OKF y G4. Los documentos gobernados (constitution.md, wiki/risk_zones.md y transversales) exigen firma Ed25519 valida del [AUTOR] en autor_sig.",
			Annotations: map[string]any{"readOnlyHint": false},
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"proposal_path"},
				"properties": map[string]any{
					"proposal_path": map[string]any{"type": "string", "description": "Ruta o nombre del archivo patch-*.md en _proposals/"},
					"autor_sig":     map[string]any{"type": "string", "description": "Firma Ed25519 en Base64 emitida por el [AUTOR] (obligatoria para documentos gobernados)"},
				},
			},
		},
	}
}

func toolJSONResult(v any, isErr bool) mcpCallToolResult {
	js, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return mcpCallToolResult{
			Content: []mcpTextContent{{Type: "text", Text: fmt.Sprintf("error serializando respuesta: %v", err)}},
			IsError: true,
		}
	}
	return mcpCallToolResult{
		Content: []mcpTextContent{{Type: "text", Text: string(js)}},
		IsError: isErr,
	}
}

func toolErrorResult(err error) mcpCallToolResult {
	return mcpCallToolResult{
		Content: []mcpTextContent{{Type: "text", Text: err.Error()}},
		IsError: true,
	}
}

func (s *mcpServer) callTool(rawParams json.RawMessage) (mcpCallToolResult, *rpcError) {
	var call struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(rawParams, &call); err != nil || strings.TrimSpace(call.Name) == "" {
		return mcpCallToolResult{}, &rpcError{Code: -32602, Message: "parametros tools/call invalidos"}
	}
	argsRaw := call.Arguments
	if len(bytes.TrimSpace(argsRaw)) == 0 || string(bytes.TrimSpace(argsRaw)) == "null" {
		argsRaw = json.RawMessage("{}")
	}

	db := resolveDBPath(s.vaultRoot, s.dbPath)

	switch call.Name {
	case "brain_query":
		var a struct {
			Query   string `json:"query"`
			Project string `json:"project"`
			Type    string `json:"type"`
			Tag     string `json:"tag"`
			Limit   int    `json:"limit"`
		}
		if err := json.Unmarshal(argsRaw, &a); err != nil {
			return mcpCallToolResult{}, &rpcError{Code: -32602, Message: "argumentos brain_query invalidos: " + err.Error()}
		}
		res, err := s.svc.Search(db, brain.QueryOptions{
			Query:   a.Query,
			Project: a.Project,
			Type:    a.Type,
			Tag:     a.Tag,
			Limit:   a.Limit,
		})
		if err != nil {
			return toolErrorResult(err), nil
		}
		return toolJSONResult(res, false), nil

	case "brain_context":
		var a struct {
			Files   []string `json:"files"`
			Project string   `json:"project"`
		}
		if err := json.Unmarshal(argsRaw, &a); err != nil {
			return mcpCallToolResult{}, &rpcError{Code: -32602, Message: "argumentos brain_context invalidos: " + err.Error()}
		}
		res, err := s.svc.ContextForFiles(db, a.Project, a.Files)
		if err != nil {
			return toolErrorResult(err), nil
		}
		return toolJSONResult(res, false), nil

	case "brain_verify":
		var a struct {
			FailOnDrift bool              `json:"fail_on_drift"`
			Repos       map[string]string `json:"repos"`
		}
		if err := json.Unmarshal(argsRaw, &a); err != nil {
			return mcpCallToolResult{}, &rpcError{Code: -32602, Message: "argumentos brain_verify invalidos: " + err.Error()}
		}
		lock, lockErr := brain.AcquireVaultLock(s.vaultRoot)
		if lockErr != nil {
			return toolErrorResult(lockErr), nil
		}
		defer lock.Unlock()
		if recErr := brain.RecoverJournal(s.vaultRoot); recErr != nil {
			return toolErrorResult(recErr), nil
		}
		report, err := s.svc.ValidateVault(s.vaultRoot)
		if err != nil {
			return toolErrorResult(err), nil
		}
		repos := s.defaultRepos
		if len(a.Repos) > 0 {
			repos = a.Repos
		}
		drift := []brain.DriftItem{}
		if len(repos) > 0 {
			drift, err = s.svc.CheckDrift(s.vaultRoot, repos)
			if err != nil {
				return toolErrorResult(err), nil
			}
		}
		ok := report.OK && (!a.FailOnDrift || len(drift) == 0)
		return toolJSONResult(VerifyOutput{
			Validation: report,
			Drift:      drift,
			OK:         ok,
		}, !ok), nil

	case "brain_propose":
		var a brain.ProposeRequest
		if err := json.Unmarshal(argsRaw, &a); err != nil {
			return mcpCallToolResult{}, &rpcError{Code: -32602, Message: "argumentos brain_propose invalidos: " + err.Error()}
		}
		res, err := s.svc.ProposeUpdate(s.vaultRoot, a)
		if err != nil {
			return toolErrorResult(err), nil
		}
		return toolJSONResult(res, false), nil

	case "brain_apply":
		// Seguridad HITL: ApproveAutor nunca se expone por MCP; los documentos
		// gobernados exigen firma criptográfica Ed25519 real en autor_sig.
		var a struct {
			ProposalPath string `json:"proposal_path"`
			AutorSig     string `json:"autor_sig"`
		}
		if err := json.Unmarshal(argsRaw, &a); err != nil {
			return mcpCallToolResult{}, &rpcError{Code: -32602, Message: "argumentos brain_apply invalidos: " + err.Error()}
		}
		res, err := s.svc.ApplyUpdate(s.vaultRoot, brain.ApplyOptions{
			ProposalPath: a.ProposalPath,
			AutorSig:     a.AutorSig,
			ApproveAutor: false,
		})
		if err != nil {
			return toolErrorResult(err), nil
		}
		return toolJSONResult(res, false), nil

	default:
		return mcpCallToolResult{}, &rpcError{Code: -32602, Message: "herramienta desconocida: " + call.Name}
	}
}
