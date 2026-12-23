package devicefacts

import (
	"context"
	"net"
	"net/url"
	"sort"
	"strings"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentskill"
	"github.com/agentre-hub/agentre/internal/pkg/backendcred"
	"github.com/agentre-hub/agentre/internal/pkg/clienv"
)

// DiscoverSkillPacks 用本机注册的技能包发现器列出某运行时已装的包 ID(排好序,内容
// 指纹因此不随发现器的列举顺序波动)。没有发现器的运行时没有包。两个宿主的 Sources
// 都接它。
func DiscoverSkillPacks(ctx context.Context, runtime, cliPath string) ([]string, error) {
	d, ok := agentskill.DiscovererFor(engine_profile_entity.BackendType(runtime))
	if !ok {
		return nil, nil
	}
	packs, err := d.Discover(ctx, agentskill.DiscoverQuery{CLIPath: cliPath})
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(packs))
	for _, p := range packs {
		if p.ID != "" {
			ids = append(ids, p.ID)
		}
	}
	sort.Strings(ids)
	return ids, nil
}

// ResolveCommand 判一条 ACP 命令在本机能否解析成一个可执行文件:带路径的看那个文件,
// 裸命令按运行时同一套增强 PATH 找(clienv,与 ACP 子进程启动同一口径)。
func ResolveCommand(command string) bool {
	_, ok := ResolveExecutable(command)
	return ok
}

// ResolveExecutable 把一条命令或路径解析成本机真能执行的文件;带路径的必须指向存在的可执行文件。
func ResolveExecutable(command string) (string, bool) {
	path, ok := clienv.ResolveBinary(strings.TrimSpace(command))
	if !ok || !clienv.IsExecutableFile(path) {
		return "", false
	}
	return path, true
}

// CredentialSlot 是一份 Hermes / OpenClaw 引擎配置的凭据在本机的槽位名,与两个宿主
// 读写凭据时用的是同一个(backendcred):OpenClaw 按配置的 sync_id,Hermes 按规范化
// 后的 serve 地址。没有槽位(不是服务型引擎、没有 sync_id、地址坏了)时为空。
func CredentialSlot(e Engine) string {
	switch e.Runtime {
	case runtimeOpenClaw:
		return backendcred.OpenClawTokenAccount(e.SyncID)
	case runtimeHermes:
		base, err := engine_profile_entity.NormalizeHermesURL(e.HermesURL)
		if err != nil {
			return ""
		}
		return backendcred.HermesAccount(base)
	}
	return ""
}

// credentialOptional 报一份引擎配置没有凭据能不能跑。Hermes serve 在回环地址上不要求登录,页面里
// 直接带着会话令牌;要登录的 serve 也可能经隧道出现在回环地址上,那时由开跑时的握手报出来。
func credentialOptional(e Engine) bool {
	if e.Runtime != runtimeHermes {
		return false
	}
	base, err := engine_profile_entity.NormalizeHermesURL(e.HermesURL)
	if err != nil {
		return false
	}
	u, err := url.Parse(base)
	if err != nil {
		return false
	}
	ip := net.ParseIP(u.Hostname())
	return u.Hostname() == "localhost" || (ip != nil && ip.IsLoopback())
}
