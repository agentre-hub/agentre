package ctlcmd

import (
	"bufio"
	"fmt"
	"strconv"
	"strings"

	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
)

// writeCtx 是一次 create / update 在客户端组装请求时的状态。
type writeCtx struct {
	s    *sys
	cat  *catalog
	spec *kindSpec
	req  *agentrewire.CtlWriteRequest
	// doc 是 req.Resource，已按资源类型建好对应分支。
	doc *agentrewire.CtlResource
	// target 是 update 的目标（当前数据）；create 时为 nil。
	target *agentrewire.CtlResource
	// fieldOwner 记录每个字段由哪个 flag 写入，用来拒绝两个 flag 写同一字段。
	fieldOwner map[string]string
	// envInit 报告自动化的环境变量列表是否已从 target 取过初值（三个 env flag 共用）。
	envInit bool
	// requested 是命令行上出现了的字段（不看 flag 的处理顺序）：给「另一个 flag 没给时才补默认
	// 值」这类逻辑判先后，例如 --script-file 在没有 --interpreter 时补上 bash。
	requested map[string]bool
}

// claim 记下一个字段由 owner（flag 名或一组 flag 的共用名）写入：两个不同的来源写同一字段
// 是用法错误，同一来源（--env / --secret-env / --unset-env 都写 env）可以叠加。
func (w *writeCtx) claim(field, owner string) error {
	if existing, ok := w.fieldOwner[field]; ok {
		if existing != owner {
			return usageErrorf("--%s and --%s cannot be combined", existing, owner)
		}
		return nil
	}
	w.fieldOwner[field] = owner
	w.req.Fields = append(w.req.Fields, field)
	return nil
}

func (w *writeCtx) fieldSet(field string) bool {
	_, ok := w.fieldOwner[field]
	return ok
}

// ref 按名字 / 路径 / id 解析 flag 里对其它资源的引用；空串表示清空（id 0）。
func (w *writeCtx) ref(spec *kindSpec, v string) (int64, error) {
	if strings.TrimSpace(v) == "" {
		return 0, nil
	}
	return w.memberRef(spec, v)
}

// memberRef 解析可重复 flag 里的一个引用：每次出现都要指向一条资源，空值是用法错误。
func (w *writeCtx) memberRef(spec *kindSpec, v string) (int64, error) {
	if strings.TrimSpace(v) == "" {
		return 0, usageErrorf("empty %s reference", spec.name)
	}
	it, err := w.cat.locate(spec, v)
	if err != nil {
		return 0, err
	}
	return docOf(it).id, nil
}

// secret 取密钥 flag 的值：带 = 的直接用；裸写则在终端无回显读取，没有终端就要人来。
func (w *writeCtx) secret(o occurrence) (string, error) {
	if !o.bare {
		return o.value, nil
	}
	if !w.s.stdinIsTTY {
		return "", needsTTY(o.def.name)
	}
	v, err := w.s.readSecret(secretPrompt(o.def.name))
	if err != nil {
		return "", fmt.Errorf("read --%s: %w", o.def.name, err)
	}
	v = strings.TrimSpace(v)
	if v == "" {
		return "", usageErrorf("--%s: no value entered", o.def.name)
	}
	return v, nil
}

func emptyValue(flagName string) error {
	if flagName == "api-key" {
		return usageErrorf("--api-key: an API key cannot be empty (omit the flag to keep the current key)")
	}
	return usageErrorf("--%s cannot be empty", flagName)
}

func secretPrompt(flagName string) string {
	switch flagName {
	case "api-key":
		return "API key (input hidden): "
	default:
		return "Token (input hidden): "
	}
}

func newDoc(kind agentrewire.CtlKind) *agentrewire.CtlResource {
	switch kind {
	case agentrewire.CtlKind_CTL_KIND_AGENT:
		return agentDoc(&agentrewire.CtlAgent{})
	case agentrewire.CtlKind_CTL_KIND_DEPARTMENT:
		return &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Department{Department: &agentrewire.CtlDepartment{}}}
	case agentrewire.CtlKind_CTL_KIND_PROJECT:
		return &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Project{Project: &agentrewire.CtlProject{}}}
	case agentrewire.CtlKind_CTL_KIND_PROVIDER:
		return &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Provider{Provider: &agentrewire.CtlProvider{}}}
	case agentrewire.CtlKind_CTL_KIND_MODEL:
		return &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Model{Model: &agentrewire.CtlModel{}}}
	case agentrewire.CtlKind_CTL_KIND_MEMORY:
		return &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Memory{Memory: &agentrewire.CtlMemory{}}}
	case agentrewire.CtlKind_CTL_KIND_APP:
		return &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_App{App: &agentrewire.CtlApp{}}}
	case agentrewire.CtlKind_CTL_KIND_AUTOMATION:
		return &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Automation{Automation: &agentrewire.CtlAutomation{}}}
	default:
		return &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Engine{Engine: &agentrewire.CtlEngine{}}}
	}
}

func agentDoc(a *agentrewire.CtlAgent) *agentrewire.CtlResource {
	return &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Agent{Agent: a}}
}

// createProviderEnableError：新建供应商不能启用（还没有模型），给出可复制的下一步命令。
func createProviderEnableError(name string) error {
	target := "<name>"
	if name != "" {
		target = shellQuote(name)
	}
	return usageErrorf("--enable cannot be used when creating a provider: a new provider has no model yet. "+
		"Create a model first, then run: agrctl update provider %s --enable", target)
}

// runWrite 处理 create / update / delete。args 含动词本身，用于还原命令行。
func runWrite(verb string, args []string, s *sys) error {
	rest := args[1:]
	if len(rest) == 0 || strings.HasPrefix(rest[0], "-") {
		return usageErrorf("%s needs a resource: %s", verb, kindNames())
	}
	if isReviewResource(rest[0]) {
		switch verb {
		case "create":
			return runCreateReview(args, rest[1:], s)
		case "update":
			return runUpdateReview(args, rest[1:], s)
		default:
			return usageErrorf("reviews cannot be deleted; use 'agrctl update review <ref> --close'")
		}
	}
	spec := lookupKind(rest[0])
	if spec == nil {
		return usageErrorf("unknown resource %q (one of: %s)", rest[0], kindNames())
	}
	op := map[string]agentrewire.CtlOp{
		"create": agentrewire.CtlOp_CTL_OP_CREATE,
		"update": agentrewire.CtlOp_CTL_OP_UPDATE,
		"delete": agentrewire.CtlOp_CTL_OP_DELETE,
	}[verb]
	defs := spec.deleteFlags
	switch op {
	case agentrewire.CtlOp_CTL_OP_CREATE:
		defs = append(append([]*flagDef{}, spec.createFlags...), spec.createRejects...)
	case agentrewire.CtlOp_CTL_OP_UPDATE:
		defs = spec.updateFlags
	}
	p, err := parseArgs(rest[1:], defs)
	if err != nil {
		return err
	}
	wantPos := 1
	if op == agentrewire.CtlOp_CTL_OP_CREATE {
		wantPos = 0
	}
	if len(p.positional) != wantPos {
		if wantPos == 0 {
			// 不回显这个参数：它可能是跟在裸密钥 flag 后面的密钥本身。
			return usageErrorf("unexpected positional argument (create takes flags only; secret flags need --flag=<value>)")
		}
		return usageErrorf("%s %s needs exactly one <id|name> (got %d arguments)", verb, spec.name, len(p.positional))
	}
	if op == agentrewire.CtlOp_CTL_OP_CREATE {
		for _, o := range p.flags {
			for _, rejected := range spec.createRejects {
				if o.def == rejected {
					return createProviderEnableError(last(p, "name"))
				}
			}
		}
		for _, r := range spec.required {
			if !p.has(r) {
				return usageErrorf("create %s: --%s is required", spec.name, r)
			}
		}
	}
	if op == agentrewire.CtlOp_CTL_OP_UPDATE && len(p.flags) == 0 {
		return usageErrorf("update %s: nothing to update (see agrctl help %s)", spec.name, spec.name)
	}

	// 与数据无关的取值检查先于连接与定位：显式空值是用法错误；没有终端时裸写的密钥 flag
	// 一定读不到值，给出 NEEDS TTY。密钥 flag 显式给了纯空白（非零长度、trim 后为空）
	// 一律当用法错误拒绝——它多半是误粘贴，不是「留空清除」的故意写法；真正的清除仍然
	// 是零长度的 --flag=（token 的清除语义见 emptyValue 之外的路径，这里不动它）。
	for _, o := range p.flags {
		if o.def.notEmpty && !o.bare && strings.TrimSpace(o.value) == "" {
			return emptyValue(o.def.name)
		}
		if o.def.secret && !o.bare && o.value != "" && strings.TrimSpace(o.value) == "" {
			return usageErrorf("--%s: value is blank (use --%s= to clear, or give a real value)", o.def.name, o.def.name)
		}
		if !s.stdinIsTTY && o.def.secret && o.bare {
			return needsTTY(o.def.name)
		}
	}

	cat, err := connect(s, args)
	if err != nil {
		return err
	}
	if err := cat.supports(spec); err != nil {
		return err
	}
	if err := cat.x.refuseExternal(s, verb+" "+spec.name); err != nil {
		return err
	}
	w := &writeCtx{
		s: s, cat: cat, spec: spec, doc: newDoc(spec.kind), fieldOwner: map[string]string{},
		requested: map[string]bool{},
		req:       &agentrewire.CtlWriteRequest{Op: op, Kind: spec.kind, Caller: cat.caller(s), Command: commandLine(args)},
	}
	for _, o := range p.flags {
		if o.def.field != "" {
			w.requested[o.def.field] = true
		}
	}
	if w.req.Caller == agentrewire.CtlCaller_CTL_CALLER_EXTERNAL {
		w.req.CallerInfo = reportCaller()
	}
	label := ""
	if op != agentrewire.CtlOp_CTL_OP_CREATE {
		w.target, err = cat.from(p.positionalAt[0]).locate(spec, p.positional[0])
		if err != nil {
			return err
		}
		if spec == kindApp {
			app := w.target.GetApp()
			w.doc.GetApp().Id = app.GetId()
			label = app.GetName()
			if label == "" {
				label = app.GetId()
			}
		} else {
			w.req.Id = docOf(w.target).id
			label = cat.label(spec.kind, w.req.Id)
			// 自动化 update 的合并目标取完整定义：列表不带脚本、提示词与环境变量的值，
			// 拿列表那份当目标会把它们当成「没写」（并丢掉没提到的环境变量键）。
			if spec == kindAutomation && op == agentrewire.CtlOp_CTL_OP_UPDATE {
				full, err := cat.get(spec.kind, w.req.Id)
				if err != nil {
					return err
				}
				w.target = full
			}
		}
	}
	if op == agentrewire.CtlOp_CTL_OP_DELETE {
		w.req.Cascade, w.req.Force = p.on("cascade"), p.on("force")
		if spec == kindApp {
			w.req.Resource = w.doc
		}
		if err := confirmDelete(s, w.req.Caller, spec, label); err != nil {
			return err
		}
	} else {
		if err := w.applyFlags(defs, p); err != nil {
			return err
		}
		if op == agentrewire.CtlOp_CTL_OP_CREATE {
			if spec.createCheck != nil {
				if err := spec.createCheck(w); err != nil {
					return err
				}
			}
			if spec.createDefaults != nil {
				if err := spec.createDefaults(w); err != nil {
					return err
				}
			}
		}
		w.req.Resource = w.doc
	}

	resp, err := cat.write(w.req, s.stderr)
	if err != nil {
		// 与 send / query 同一条换算：400 / 422 是这次请求本身不对（用法错误，退出码 2），
		// 例如自动化的设备名对不上——消息里列着可选的设备。
		return conversationErr(err)
	}
	if spec == kindMemory {
		cat.printMemoryWrite(s.stdout, op, resp)
		return nil
	}
	if spec == kindApp && op == agentrewire.CtlOp_CTL_OP_CREATE {
		created := resp.GetResource().GetApp()
		name := created.GetName()
		if name == "" {
			name = resp.GetName()
		}
		id := created.GetId()
		if id != "" {
			_, _ = fmt.Fprintf(s.stdout, "app %s created (id %s)\n", name, id)
		} else {
			_, _ = fmt.Fprintf(s.stdout, "app %s created\n", name)
		}
		return nil
	}
	switch op {
	case agentrewire.CtlOp_CTL_OP_CREATE:
		_, _ = fmt.Fprintf(s.stdout, "%s %s created (id %d)\n", spec.name, w.createdLabel(), resp.GetId())
	case agentrewire.CtlOp_CTL_OP_UPDATE:
		if w.fieldSet("name") || w.fieldSet("modelId") {
			label = w.renamedLabel()
		}
		_, _ = fmt.Fprintf(s.stdout, "%s %s updated\n", spec.name, label)
	default:
		_, _ = fmt.Fprintf(s.stdout, "%s %s deleted\n", spec.name, label)
	}
	return nil
}

// applyFlags 按定义顺序（而非命令行顺序）应用 flag：被依赖的字段先落定，例如
// engine 的 --type 先于 --config、--provider 先于 --model。
func (w *writeCtx) applyFlags(defs []*flagDef, p parsedArgs) error {
	for _, def := range defs {
		for _, o := range p.flags {
			if o.def != def {
				continue
			}
			if def.field != "" {
				if err := w.claim(def.field, def.name); err != nil {
					return err
				}
			}
			if def.check != nil {
				if err := def.check(w); err != nil {
					return err
				}
			}
			v := o.value
			if def.secret {
				var err error
				if v, err = w.secret(o); err != nil {
					return err
				}
			}
			w.cat.from(o.at)
			err := def.apply(w, v)
			w.cat.site = -1
			if err != nil {
				return err
			}
		}
	}
	return nil
}

// createdLabel 是新资源在输出里的名字；模型写成 提供方/ModelID。
func (w *writeCtx) createdLabel() string {
	if m := w.doc.GetModel(); m != nil {
		return w.cat.path(agentrewire.CtlKind_CTL_KIND_PROVIDER, m.GetProviderId()) + "/" + m.GetModelId()
	}
	return docOf(w.doc).name
}

// providerModelKey 把 ModelID 解析成目标提供方下那个模型的 ModelKey。
func (w *writeCtx) providerModelKey(modelID string) (string, error) {
	if modelID == "" {
		return "", nil
	}
	providerID := docOf(w.target).id
	// 数字 id（歧义提示给出的示例就是它）：必须是这个提供方下的模型。
	if id, err := strconv.ParseInt(modelID, 10, 64); err == nil {
		if it := w.cat.byID(agentrewire.CtlKind_CTL_KIND_MODEL, id); it != nil && it.GetModel().GetProviderId() == providerID {
			return it.GetModel().GetKey(), nil
		}
	}
	provider := w.cat.path(agentrewire.CtlKind_CTL_KIND_PROVIDER, providerID)
	it, err := w.cat.locate(kindModel, provider+"/"+modelID)
	if err != nil {
		return "", err
	}
	return it.GetModel().GetKey(), nil
}

// renamedLabel 是改名后的名字；模型是 提供方/新 ModelID。
func (w *writeCtx) renamedLabel() string {
	if m := w.doc.GetModel(); m != nil {
		return w.cat.path(agentrewire.CtlKind_CTL_KIND_PROVIDER, w.target.GetModel().GetProviderId()) + "/" + m.GetModelId()
	}
	return docOf(w.doc).name
}

// confirmDelete：人在终端里删除时再问一次 y/N（spec 决策 5）；其它调用方由执行者审批。
func confirmDelete(s *sys, caller agentrewire.CtlCaller, spec *kindSpec, label string) error {
	if caller != agentrewire.CtlCaller_CTL_CALLER_HUMAN {
		return nil
	}
	_, _ = fmt.Fprintf(s.stderr, "Delete %s %s? [y/N] ", spec.name, label)
	line, _ := bufio.NewReader(s.stdin).ReadString('\n')
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "y", "yes":
		return nil
	default:
		return fmt.Errorf("delete of %s %s canceled", spec.name, label)
	}
}

func parseInt(v string) (int64, error) {
	n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("not an integer: %q", v)
	}
	return n, nil
}
