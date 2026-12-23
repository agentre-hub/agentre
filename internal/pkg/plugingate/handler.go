package plugingate

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/capability"
)

var readSkillToolSchema = mcpToolSchema{
	Name:        SkillsToolName,
	Description: "读取已授权插件附带的技能说明或该技能目录内的附带文本文件（只读）",
	InputSchema: json.RawMessage(`{"type":"object","properties":{"plugin":{"type":"string","description":"插件标识 key 或同步 ID"},"skill":{"type":"string","description":"技能名称"},"path":{"type":"string","description":"技能目录内的相对路径，缺省读取 SKILL.md"}},"required":["plugin","skill"],"additionalProperties":false}`),
	Annotations: &mcpAnnotations{ReadOnlyHint: true},
}

func (g *Gate) serveHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		// 与 agenttool 一致：不推送 server→client SSE，返回 405（MCP 客户端容忍）。
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if r.Method == http.MethodDelete {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}

	target, isSkills, ok := parseMCPPluginTarget(r.URL.Path)
	if !ok {
		http.NotFound(w, r)
		return
	}

	st, authed := g.lookupSessionByToken(bearerToken(r))
	if !authed {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	var rpc struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params struct {
			ProtocolVersion string          `json:"protocolVersion"`
			Name            string          `json:"name"`
			Arguments       json.RawMessage `json:"arguments"`
		} `json:"params"`
	}
	if err := json.NewDecoder(r.Body).Decode(&rpc); err != nil {
		writeRPCError(w, nil, -32700, "parse error")
		return
	}

	if isSkills {
		g.serveSkillsRPC(w, r, st, rpc.ID, rpc.Method, rpc.Params.ProtocolVersion, rpc.Params.Name, rpc.Params.Arguments)
		return
	}
	g.servePluginRPC(w, r, st, target, rpc.ID, rpc.Method, rpc.Params.ProtocolVersion, rpc.Params.Name, rpc.Params.Arguments)
}

func (g *Gate) servePluginRPC(
	w http.ResponseWriter,
	r *http.Request,
	st *sessionState,
	syncID string,
	rpcID json.RawMessage,
	method, protocolVersion, tool string,
	rawArgs json.RawMessage,
) {
	st.mu.RLock()
	snap := st.plugins[syncID]
	st.mu.RUnlock()

	switch method {
	case "initialize":
		pv := protocolVersion
		if pv == "" {
			pv = "2025-06-18"
		}
		serverName := "plugin-" + syncID
		if snap != nil && snap.key != "" {
			serverName = "plugin-" + snap.key
		}
		writeRPCResult(w, rpcID, map[string]any{
			"protocolVersion": pv,
			"serverInfo":      map[string]any{"name": serverName, "version": "1"},
			"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
		})
	case "notifications/initialized":
		w.WriteHeader(http.StatusAccepted)
	case "ping":
		writeRPCResult(w, rpcID, map[string]any{})
	case "tools/list":
		if snap == nil {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		writeRPCResult(w, rpcID, map[string]any{"tools": snap.mcpTools})
	case "tools/call":
		res := g.callFromAgent(r.Context(), st, syncID, tool, rawArgs)
		writeRPCResult(w, rpcID, res)
	default:
		if strings.HasPrefix(method, "notifications/") {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		writeRPCError(w, rpcID, -32601, "method not found")
	}
}

func (g *Gate) serveSkillsRPC(
	w http.ResponseWriter,
	r *http.Request,
	st *sessionState,
	rpcID json.RawMessage,
	method, protocolVersion, tool string,
	rawArgs json.RawMessage,
) {
	switch method {
	case "initialize":
		pv := protocolVersion
		if pv == "" {
			pv = "2025-06-18"
		}
		st.mu.RLock()
		instructions := st.skillsInstructions
		st.mu.RUnlock()
		resp := map[string]any{
			"protocolVersion": pv,
			"serverInfo":      map[string]any{"name": SkillsServerName, "version": "1"},
			"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
		}
		if instructions != "" {
			resp["instructions"] = instructions
		}
		writeRPCResult(w, rpcID, resp)
	case "notifications/initialized":
		w.WriteHeader(http.StatusAccepted)
	case "ping":
		writeRPCResult(w, rpcID, map[string]any{})
	case "tools/list":
		st.mu.RLock()
		hasSkills := st.hasSkills
		route := st.skillsRoute
		instructions := st.skillsInstructions
		st.mu.RUnlock()
		if !hasSkills || route == capability.PluginSkillsRouteNone {
			writeRPCResult(w, rpcID, map[string]any{"tools": []mcpToolSchema{}})
			return
		}
		schema := readSkillToolSchema
		if route == capability.PluginSkillsRouteMCP && instructions != "" {
			schema.Description = instructions
		}
		writeRPCResult(w, rpcID, map[string]any{"tools": []mcpToolSchema{schema}})
	case "tools/call":
		if tool != SkillsToolName {
			writeRPCError(w, rpcID, -32601, "unknown tool")
			return
		}
		res, rpcErr := g.callReadSkill(r.Context(), st, rawArgs)
		if rpcErr != nil {
			writeRPCError(w, rpcID, rpcErr.code, rpcErr.msg)
			return
		}
		writeRPCResult(w, rpcID, res)
	default:
		if strings.HasPrefix(method, "notifications/") {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		writeRPCError(w, rpcID, -32601, "method not found")
	}
}

type jsonRPCError struct {
	code int
	msg  string
}

func parseMCPPluginTarget(path string) (target string, isSkills bool, ok bool) {
	if !strings.HasPrefix(path, MCPPathPrefix) {
		return "", false, false
	}
	rest := strings.TrimSuffix(strings.TrimPrefix(path, MCPPathPrefix), "/")
	if rest == "" || strings.Contains(rest, "/") {
		return "", false, false
	}
	if rest == "_skills" {
		return "", true, true
	}
	return rest, false, true
}

func bearerToken(r *http.Request) string {
	return strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
}

func writeRPCResult(w http.ResponseWriter, id json.RawMessage, result any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
}

func writeRPCError(w http.ResponseWriter, id json.RawMessage, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": code, "message": msg}})
}
