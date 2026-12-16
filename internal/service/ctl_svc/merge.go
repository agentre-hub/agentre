package ctl_svc

import (
	"encoding/json"
	"fmt"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/ctldoc"
)

// 写请求的字段合并：执行者只信字段集合里列出的字段，其余一律取当前数据（update）或
// 服务层默认值（create）。字段名是资源文档里字段的 JSON 名，与 agrctl 的约定一致。

// errBadRequest 是写请求本身不成立（字段不可写、文档与类型不符等）→ 400。
type errBadRequest string

func (e errBadRequest) Error() string { return string(e) }

// errInvalidDevice 是自动化的设备字段交来的引用对不上、或对上多台设备：调用方的用法错误
// （422），消息由解析器给，里面列着可选的设备。
type errInvalidDevice struct{ err error }

func (e errInvalidDevice) Error() string { return e.err.Error() }

func (e errInvalidDevice) Unwrap() error { return e.err }

// errDeviceInventoryUnavailable 是执行设备清单此刻读不到（账号服务不可达、未登录），而这次写
// 又点名了一台别的设备：不是名字写错了，而是暂时无法解析它 —— 503，消息里给出离线可用的写法。
type errDeviceInventoryUnavailable struct {
	ref string
	err error
}

func (e errDeviceInventoryUnavailable) Error() string {
	return fmt.Sprintf("execution device %q: the account device list could not be read (the account server is unreachable); "+
		"keep the current fingerprint, use \"local\" for this desktop, or retry when the account is back online", e.ref)
}

func (e errDeviceInventoryUnavailable) Unwrap() error { return e.err }

// errNotReady 是某类资源的写网关没接线 → 503。
type errNotReady string

func (e errNotReady) Error() string { return string(e) }

const (
	writeOnCreate = 1 << iota
	writeOnUpdate
	writeAlways = writeOnCreate | writeOnUpdate
)

// writableFields 是每类资源可写的字段及其时机；不在表里的是只读字段（id、系统标识、引用数、
// 密钥是否已设置、CLI 路径覆盖等——spec 把 CLI 路径覆盖划在范围外）。项目成员在 update 时走 add/remove，不能整体写。
var writableFields = map[agentrewire.CtlKind]map[string]int{
	// 成员的模型 / 力度覆盖只在 update：新成员的生效引擎配置要等它落进部门之后才定。
	agentrewire.CtlKind_CTL_KIND_AGENT: {
		"name": writeAlways, "description": writeAlways, "departmentId": writeAlways,
		"pinned": writeAlways, "avatarColor": writeAlways, "avatarIcon": writeAlways,
		"modelOverride": writeOnUpdate, "reasoningEffortOverride": writeOnUpdate,
	},
	agentrewire.CtlKind_CTL_KIND_DEPARTMENT: {
		"name": writeAlways, "description": writeAlways, "icon": writeAlways, "accentColor": writeAlways,
		"parentId": writeAlways, "leadAgentId": writeAlways,
	},
	agentrewire.CtlKind_CTL_KIND_PROJECT: {
		"name": writeAlways, "description": writeAlways, "icon": writeAlways, "color": writeAlways,
		"path": writeAlways, "parentId": writeAlways, "memberAgentIds": writeOnCreate,
	},
	agentrewire.CtlKind_CTL_KIND_PROVIDER: {
		"type": writeOnCreate, "name": writeAlways, "baseUrl": writeAlways, "apiKey": writeAlways,
		"enabled": writeAlways, "defaultModelKey": writeOnUpdate,
	},
	agentrewire.CtlKind_CTL_KIND_MODEL: {
		"providerId": writeOnCreate, "modelId": writeAlways, "name": writeAlways, "contextWindow": writeAlways,
		"maxOutput": writeAlways, "enabled": writeAlways, "isDefault": writeAlways, "textOnly": writeAlways,
	},
	// 引擎配置没有设备、按设备的 CLI 路径与任何凭据：这些字段根本不可写。
	agentrewire.CtlKind_CTL_KIND_ENGINE: {
		"type": writeOnCreate, "name": writeAlways, "providerId": writeAlways, "modelId": writeAlways,
		"reasoningEffort": writeAlways, "env": writeAlways, "configJson": writeAlways,
	},
	// Webhook 的开关与地址只在界面管理，不在可写表里；写它是调用方的错误（见 mergeDoc）。
	// 密钥环境变量的值可写（只存在执行设备上），读出来是占位。
	agentrewire.CtlKind_CTL_KIND_AUTOMATION: {
		"name": writeAlways, "enabled": writeAlways, "executionDevice": writeAlways,
		"scheduleEnabled": writeAlways, "cron": writeAlways, "timezone": writeAlways,
		"sourceEnabled": writeAlways, "interpreter": writeAlways, "interpreterPath": writeAlways,
		"script": writeAlways, "env": writeAlways,
		"projectId": writeAlways, "agentId": writeAlways, "engineId": writeAlways, "device": writeAlways,
		"providerId": writeAlways, "modelId": writeAlways, "permissionMode": writeAlways, "prompt": writeAlways,
	},
}

// docMessage 取资源文档里具体那一类的消息；文档为空时返回 nil。
func docMessage(r *agentrewire.CtlResource) protoreflect.Message {
	if r == nil {
		return nil
	}
	m := r.ProtoReflect()
	fd := m.WhichOneof(m.Descriptor().Oneofs().ByName("doc"))
	if fd == nil {
		return nil
	}
	return m.Get(fd).Message()
}

// docKindOf 是文档所属的资源类型（oneof 分支名与 kindNames 一致）。
func docKindOf(r *agentrewire.CtlResource) agentrewire.CtlKind {
	if r == nil {
		return agentrewire.CtlKind_CTL_KIND_UNSPECIFIED
	}
	m := r.ProtoReflect()
	fd := m.WhichOneof(m.Descriptor().Oneofs().ByName("doc"))
	if fd == nil {
		return agentrewire.CtlKind_CTL_KIND_UNSPECIFIED
	}
	for kind, name := range kindNames {
		if string(fd.Name()) == name {
			return kind
		}
	}
	return agentrewire.CtlKind_CTL_KIND_UNSPECIFIED
}

// newDocOf 造一份某类的空文档。
func newDocOf(kind agentrewire.CtlKind) *agentrewire.CtlResource {
	r := &agentrewire.CtlResource{}
	m := r.ProtoReflect()
	fd := m.Descriptor().Fields().ByName(protoreflect.Name(kindNames[kind]))
	m.Set(fd, m.NewField(fd))
	return r
}

// mergeDoc 算出写入后的完整文档：cur（create 时为空文档）叠加请求里 fields 列出的字段。
// configJson 只替换请求里出现的键（spec「Executors」/ ctl 契约）。密钥字段只有本次写入
// 时才保留值，否则清空——cur 里的是掩码，绝不能当成新值交下去。
func mergeDoc(kind agentrewire.CtlKind, op agentrewire.CtlOp, cur, req *agentrewire.CtlResource, fields []string) (*agentrewire.CtlResource, error) {
	allowed := writableFields[kind]
	when := writeOnUpdate
	if op == agentrewire.CtlOp_CTL_OP_CREATE {
		when = writeOnCreate
	}
	var next *agentrewire.CtlResource
	if cur != nil {
		next = proto.Clone(cur).(*agentrewire.CtlResource)
	} else {
		next = newDocOf(kind)
	}
	nm := docMessage(next)
	if len(fields) > 0 && docKindOf(req) != kind {
		return nil, errBadRequest(fmt.Sprintf("the request document is not a %s", kindNames[kind]))
	}
	rm := docMessage(req)
	set := map[string]bool{}
	for _, f := range fields {
		if kind == agentrewire.CtlKind_CTL_KIND_AUTOMATION && f == ctldoc.FieldWebhookEnabled {
			return nil, errBadRequest(ctldoc.WebhookManagedNote)
		}
		fd := nm.Descriptor().Fields().ByJSONName(f)
		if fd == nil || allowed[f]&when == 0 {
			return nil, errBadRequest(fmt.Sprintf("%s field %q cannot be written by %s", kindNames[kind], f, opName(op)))
		}
		set[f] = true
		if f == "configJson" {
			merged, err := mergeConfigJSON(nm.Get(fd).String(), rm.Get(fd).String())
			if err != nil {
				return nil, err
			}
			nm.Set(fd, protoreflect.ValueOfString(merged))
			continue
		}
		// 成员的模型 / 力度覆盖按两仓库共用的规则合并（缺席 / 空串 = 跟随引擎配置）。
		if kind == agentrewire.CtlKind_CTL_KIND_AGENT && ctldoc.MergeAgentOverride(next.GetAgent(), req.GetAgent(), f) {
			continue
		}
		v := rm.Get(fd)
		if (fd.IsList() && v.List().Len() == 0) || (fd.IsMap() && v.Map().Len() == 0) {
			nm.Clear(fd)
			continue
		}
		nm.Set(fd, v)
	}
	if p := next.GetProvider(); p != nil && !set["apiKey"] {
		p.ApiKey = ""
	}
	return next, nil
}

// mergeConfigJSON 把请求里的键盖到当前的类型独占设置上。
func mergeConfigJSON(cur, req string) (string, error) {
	out := map[string]json.RawMessage{}
	if cur != "" {
		if err := json.Unmarshal([]byte(cur), &out); err != nil {
			return "", fmt.Errorf("current backend config is not a JSON object: %w", err)
		}
	}
	var patch map[string]json.RawMessage
	if err := json.Unmarshal([]byte(req), &patch); err != nil || patch == nil {
		return "", errBadRequest("configJson must be a JSON object")
	}
	for k, v := range patch {
		out[k] = v
	}
	raw, err := json.Marshal(out)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// mergeMembers 是 update 时项目成员的增减：保持原顺序，去掉 remove，追加新的 add。
func mergeMembers(cur, add, remove []int64) []int64 {
	drop := map[int64]bool{}
	for _, id := range remove {
		drop[id] = true
	}
	var out []int64
	seen := map[int64]bool{}
	for _, id := range append(append([]int64(nil), cur...), add...) {
		if drop[id] || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}

func opName(op agentrewire.CtlOp) string { return blocks.CtlOpName(op) }
