package claudecodehook

import (
	"context"
	"fmt"
	"io"
	"os"
	"time"
)

// postToolNoop 让 claude 照常继续:PostToolUse 不改结果,也不补上下文。
const postToolNoop = `{"hookSpecificOutput":{"hookEventName":"PostToolUse"}}` + "\n"

// RunPostTool implements the PostToolUse hook event. It reads the claude hook
// payload from stdin and reports the tool's directory over HTTP. Errors are
// logged to stderr but never fail the hook — a hook failure could disrupt the
// agent loop.
//
// CLI 等 hook 退出才写出这次的 tool_result,位置因此一定先到。
func RunPostTool(baseURL, token string, in io.Reader, out io.Writer) {
	defer EmitNoop("post-tool", out)
	payload, err := parsePayload(in)
	if err != nil {
		fmt.Fprintf(os.Stderr, "claudecodehook post-tool: %v\n", err)
		return
	}
	if !payload.hasLocation() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := reportLocation(ctx, baseURL, token, payload); err != nil {
		fmt.Fprintf(os.Stderr, "claudecodehook post-tool: %v\n", err)
	}
}
