package pluginhost

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Deliver 通过插件的隐藏工具 agentre_events 投递一批宿主事件与当前事实上下文，返回已接受的事件 ID 列表。
func (h *Host) Deliver(ctx context.Context, syncID string, batch EventBatch) ([]string, error) {
	ctxRaw := bytes.TrimSpace(batch.Context)
	if len(batch.Events) == 0 && len(ctxRaw) == 0 {
		return nil, nil
	}
	if len(ctxRaw) > 0 && !json.Valid(ctxRaw) {
		return nil, errors.New("pluginhost: invalid JSON event context")
	}

	cg, entry, err := h.acquireConnGroup(ctx, syncID)
	if err != nil {
		return nil, err
	}
	defer h.releaseConnGroup(entry, cg)

	entry.mu.Lock()
	route, hasEventTool := findEventToolRoute(entry.routes)
	entry.mu.Unlock()
	if !hasEventTool {
		return nil, &UnavailableError{
			SyncID: syncID,
			State:  entry.snapshotStatus().State,
			Reason: "plugin does not expose " + EventToolName,
		}
	}

	sc, ok := cg.servers[route.serverName]
	if !ok {
		return nil, &UnavailableError{SyncID: syncID, State: StateFailed, Reason: "server not connected"}
	}

	sentIDs := make([]string, 0, len(batch.Events))
	payloadEvents := make([]json.RawMessage, 0, len(batch.Events))
	for _, ev := range batch.Events {
		sentIDs = append(sentIDs, ev.ID)
		if trimmed := bytes.TrimSpace(ev.Raw); len(trimmed) > 0 && json.Valid(trimmed) {
			payloadEvents = append(payloadEvents, trimmed)
		} else {
			raw, merr := json.Marshal(ev)
			if merr != nil {
				return nil, merr
			}
			payloadEvents = append(payloadEvents, raw)
		}
	}

	args := map[string]any{"events": payloadEvents}
	if len(ctxRaw) > 0 {
		args["context"] = json.RawMessage(ctxRaw)
	}

	callRes, err := h.callServerTool(ctx, entry, cg, sc, route.originalName, args)
	if err != nil {
		return nil, redactCallError(entry, err)
	}
	if callRes != nil && callRes.IsError {
		return nil, &UnavailableError{
			SyncID: syncID,
			State:  entry.snapshotStatus().State,
			Reason: "event tool returned error",
		}
	}
	return extractAcceptedIDs(callRes, sentIDs), nil
}

func findEventToolRoute(routes map[string]toolRoute) (toolRoute, bool) {
	if r, ok := routes[EventToolName]; ok {
		return r, true
	}
	for _, r := range routes {
		if r.originalName == EventToolName {
			return r, true
		}
	}
	return toolRoute{}, false
}

func extractAcceptedIDs(res *mcp.CallToolResult, sentIDs []string) []string {
	if res != nil && res.StructuredContent != nil {
		if raw, err := json.Marshal(res.StructuredContent); err == nil {
			if ids, ok := extractAcceptedIDsJSON(raw); ok {
				return ids
			}
		}
	}
	if res != nil {
		for _, c := range res.Content {
			if tc, ok := c.(*mcp.TextContent); ok {
				if ids, ok := extractAcceptedIDsJSON([]byte(tc.Text)); ok {
					return ids
				}
			}
		}
	}
	return append([]string(nil), sentIDs...)
}

func extractAcceptedIDsJSON(raw []byte) ([]string, bool) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
		return nil, false
	}
	for _, key := range []string{"accepted_ids", "acceptedIds", "accepted"} {
		val, ok := obj[key]
		if !ok {
			continue
		}
		var ids []string
		if err := json.Unmarshal(val, &ids); err == nil {
			return ids, true
		}
	}
	return nil, false
}
