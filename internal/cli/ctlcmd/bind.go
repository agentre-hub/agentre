package ctlcmd

import (
	"fmt"
	"strings"

	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
)

var bindFlags = append([]*flagDef{
	{name: "code", value: "<6-digit>", usage: "one-time 6-digit binding code generated in Agentre (required)"},
	{name: "as", value: "<external_id>", usage: "external account id to bind (required; exit 3 if missing)"},
	{name: "name", value: "<display_name>", usage: "display name shown in Agentre confirmation (defaults to --as)"},
	outputFlag, outputFlagLong,
}, connFlags...)

// runBind 处理 `agrctl bind --code <6 位> --as <external_id> [--name <显示名>] [-o json]`。
// 仅插件专用身份可调用；验证码绝不回显到输出或报错中。
func runBind(args []string, s *sys) error {
	p, err := parseArgs(args, bindFlags)
	if err != nil {
		return err
	}
	if len(p.positional) > 0 {
		return usageErrorf("bind takes no positional arguments, got %q", p.positional[0])
	}
	asJSON, err := wantJSON(p)
	if err != nil {
		return err
	}
	code := last(p, "code")
	if code == "" {
		return usageErrorf("bind: --code <6-digit> is required")
	}
	as := last(p, "as")
	if as == "" {
		return &cliError{
			code:    exitNotBound,
			errCode: "not_bound",
			asJSON:  asJSON,
			msg:     "bind: --as <external_id> is required",
		}
	}
	name := last(p, "name")
	if name == "" {
		name = as
	}
	x, err := selectExecutor(s, last(p, "endpoint"), last(p, "token"))
	if err != nil {
		return err
	}
	cat := newCatalog(x, append([]string{"bind"}, args...))
	resp, err := cat.call(s.baseCtx(), &agentrewire.CtlRequest{
		Op: &agentrewire.CtlRequest_Bind{Bind: &agentrewire.CtlBindRequest{
			Code:       code,
			ExternalId: as,
			Name:       name,
		}},
	})
	if err != nil {
		return codedErr(err, asJSON)
	}
	br := resp.GetBind()
	state := strings.TrimSpace(br.GetState())
	if state == "" {
		state = "claimed"
	}
	extID := br.GetExternalId()
	if extID == "" {
		extID = as
	}
	dispName := br.GetName()
	if dispName == "" {
		dispName = name
	}
	if asJSON {
		return printJSON(s.stdout, map[string]string{
			"state":      state,
			"externalId": extID,
			"name":       dispName,
		})
	}
	_, _ = fmt.Fprintf(s.stdout, "bind %s: %s (%s)\n", state, dispName, extID)
	return nil
}
