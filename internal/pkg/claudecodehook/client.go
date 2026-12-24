// Package claudecodehook implements the agrctl claudecode PostToolUse hook
// handler. Each invocation is one short-lived process spawned by the claude
// CLI; it reads the hook payload from stdin and reports to the agentre
// httpgateway (env-provided URL+token) which directory the tool left the AI in.
package claudecodehook

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// LocationSessionPrefix 加在上报的会话号前面。旧版应用在同一个地址上发排队消息,按裸会话号认
// 收件箱;带上前缀它就什么都不会取走 —— 取走了也没人送达。
const LocationSessionPrefix = "location:"

// hookPayload subsets the JSON claude writes to the hook stdin. Only the
// fields we read are decoded; ignoring everything else keeps us resilient to
// CLI schema growth.
//
// AgentID 仅在 hook 被 subagent (Task tool) 内层工具触发时非空 —— 主 agent
// 自己的工具(含调 Task tool 本身)payload 里没有。
//
// Cwd 是工具跑完之后 CLI 所在的目录(Bash `cd` 之后就是新目录),ToolUseID 是这次
// 调用的 id;gateway 把目录盖到这次调用的工具事件上。老 CLI 不报时为空。
type hookPayload struct {
	SessionID string `json:"session_id"`
	AgentID   string `json:"agent_id"`
	Cwd       string `json:"cwd"`
	ToolUseID string `json:"tool_use_id"`
}

// hasLocation 报告有没有位置可报。
func (p hookPayload) hasLocation() bool { return p.SessionID != "" && p.Cwd != "" && p.ToolUseID != "" }

func parsePayload(r io.Reader) (hookPayload, error) {
	var p hookPayload
	dec := json.NewDecoder(r)
	dec.UseNumber()
	if err := dec.Decode(&p); err != nil {
		return hookPayload{}, fmt.Errorf("claudecodehook: decode payload: %w", err)
	}
	return p, nil
}

// reportLocation calls GET <base>/hook/v1/inbox with bearer auth. The answer
// carries nothing for the hook.
func reportLocation(ctx context.Context, base, token string, p hookPayload) error {
	u, err := url.Parse(strings.TrimRight(base, "/") + "/hook/v1/inbox")
	if err != nil {
		return fmt.Errorf("claudecodehook: parse base url: %w", err)
	}
	q := u.Query()
	q.Set("session_id", LocationSessionPrefix+p.SessionID)
	q.Set("tool_use_id", p.ToolUseID)
	q.Set("cwd", p.Cwd)
	if p.AgentID != "" {
		q.Set("agent_id", p.AgentID)
	}
	u.RawQuery = q.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("claudecodehook: report location: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("claudecodehook: report location: status %d", resp.StatusCode)
	}
	return nil
}
