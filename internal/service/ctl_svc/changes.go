package ctl_svc

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/ctldoc"
)

// 变更清单由执行者对照当前数据自己算（spec 决策 7）：客户端给的只是「要改成什么」。
// 引用其它资源的字段写成对方的名字；密钥只标记「已写入」，从不带值（Hard invariant 1）。

// refFields 是各类资源里引用其它资源的字段。
var refFields = map[agentrewire.CtlKind]map[string]agentrewire.CtlKind{
	agentrewire.CtlKind_CTL_KIND_AGENT: {
		"departmentId": agentrewire.CtlKind_CTL_KIND_DEPARTMENT,
	},
	agentrewire.CtlKind_CTL_KIND_DEPARTMENT: {
		"parentId": agentrewire.CtlKind_CTL_KIND_DEPARTMENT, "leadAgentId": agentrewire.CtlKind_CTL_KIND_AGENT,
	},
	agentrewire.CtlKind_CTL_KIND_PROJECT: {
		"parentId": agentrewire.CtlKind_CTL_KIND_PROJECT, "memberAgentIds": agentrewire.CtlKind_CTL_KIND_AGENT,
	},
	agentrewire.CtlKind_CTL_KIND_MODEL: {"providerId": agentrewire.CtlKind_CTL_KIND_PROVIDER},
	agentrewire.CtlKind_CTL_KIND_ENGINE: {
		"providerId": agentrewire.CtlKind_CTL_KIND_PROVIDER, "modelId": agentrewire.CtlKind_CTL_KIND_MODEL,
	},
	agentrewire.CtlKind_CTL_KIND_AUTOMATION: {
		"projectId": agentrewire.CtlKind_CTL_KIND_PROJECT, "agentId": agentrewire.CtlKind_CTL_KIND_AGENT,
		"engineId":   agentrewire.CtlKind_CTL_KIND_ENGINE,
		"providerId": agentrewire.CtlKind_CTL_KIND_PROVIDER, "modelId": agentrewire.CtlKind_CTL_KIND_MODEL,
	},
}

// secretFields 是只写的密钥字段。
var secretFields = map[string]bool{"apiKey": true}

// namer 按 id 取资源的显示名，按类型惰性列一次；设备同样惰性取一次（清单 + 引用 → 名字）。
type namer struct {
	h      *ctlHandler
	ctx    context.Context
	lists  map[agentrewire.CtlKind][]*agentrewire.CtlResource
	device deviceNames
}

func (h *ctlHandler) newNamer(ctx context.Context) *namer {
	return &namer{
		h: h, ctx: ctx, lists: map[agentrewire.CtlKind][]*agentrewire.CtlResource{},
		device: deviceNames{ctx: ctx, catalog: h.resources.Devices, names: map[string]string{}},
	}
}

// deviceNames 把设备引用（名字 / 指纹 / local）写成审批卡上的名字，清单只取一次。
type deviceNames struct {
	ctx     context.Context
	catalog DeviceCatalog
	loaded  bool
	// all 是两份清单原样拼接（不去重）：同一个设备在会话清单与执行设备清单里各有一条，
	// 而「就是这台机器」（Reserved）只出现在其中一条上，去重会把标记丢掉。
	all   []ctldoc.DeviceRef
	refs  []ctldoc.DeviceRef
	names map[string]string
}

// load 取一次两份清单；读失败的那份当作空（卡片上认不出设备就写回引用本身）。
func (d *deviceNames) load() []ctldoc.DeviceRef {
	if d.loaded {
		return d.all
	}
	d.loaded = true
	if d.catalog == nil {
		return d.all
	}
	session, err := d.catalog.SessionDevices(d.ctx)
	if err == nil {
		d.all = append(d.all, session...)
	}
	execution, err := d.catalog.ExecutionDevices(d.ctx)
	if err == nil {
		d.all = append(d.all, execution...)
	}
	return d.all
}

// label 是引用在卡上的写法：认得出来就写设备名（名字与指纹写同一个名字），认不出原样交回——
// 写入随后会用同一条规则拒绝它，卡片上写什么不影响结果。
func (d *deviceNames) label(ref string) string {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return ""
	}
	if name, ok := d.names[ref]; ok {
		return name
	}
	name := ref
	if i, err := ctldoc.ResolveDevice(d.inventory(), ref); err == nil && i >= 0 {
		name = cmp.Or(strings.TrimSpace(d.refs[i].Label), ref)
	}
	d.names[ref] = name
	return name
}

// isCurrent 报告这个引用就是这台机器：空引用（未登录时的执行设备）与清单里带 Reserved 的
// 那台都是。清单读不到时按「不是」算——卡上会写明运行要发到别的设备，宁严不宽。
func (d *deviceNames) isCurrent(ref string) bool {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return true
	}
	for _, r := range d.load() {
		if r.Fingerprint != ref && !slices.Contains(r.Names, ref) {
			continue
		}
		if len(r.Reserved) > 0 {
			return true
		}
	}
	return false
}

// inventory 是两张清单的并集：会话设备认得 agentred，执行设备认得没进派发的账号桌面端。
// 按指纹去重（同一个设备在两张清单里各有一条），写卡片名字用第一条就够了。
func (d *deviceNames) inventory() []ctldoc.DeviceRef {
	if d.refs != nil {
		return d.refs
	}
	seen := map[string]bool{}
	for _, r := range d.load() {
		if seen[r.Fingerprint] {
			continue
		}
		seen[r.Fingerprint] = true
		d.refs = append(d.refs, r)
	}
	return d.refs
}

func (n *namer) find(kind agentrewire.CtlKind, match func(*agentrewire.CtlResource) bool) *agentrewire.CtlResource {
	items, ok := n.lists[kind]
	if !ok {
		items, _ = n.h.listResources(n.ctx, kind) // 取不到名字时退回 #id，不挡写入
		n.lists[kind] = items
	}
	for _, it := range items {
		if match(it) {
			return it
		}
	}
	return nil
}

// refName 是被引用资源的名字：模型用 ModelID，其它用名字；找不到写 #id。
func (n *namer) refName(kind agentrewire.CtlKind, id int64) string {
	it := n.find(kind, func(r *agentrewire.CtlResource) bool { return resourceID(r) == id })
	if it == nil {
		return "#" + strconv.FormatInt(id, 10)
	}
	if m := it.GetModel(); m != nil {
		return m.GetModelId()
	}
	return docMessage(it).Get(docMessage(it).Descriptor().Fields().ByName("name")).String()
}

// label 是资源在变更清单里的名字；模型写成 提供方/ModelID（spec 决策 9）。
func (n *namer) label(r *agentrewire.CtlResource) string {
	if m := r.GetModel(); m != nil {
		return n.refName(agentrewire.CtlKind_CTL_KIND_PROVIDER, m.GetProviderId()) + "/" + m.GetModelId()
	}
	m := docMessage(r)
	return m.Get(m.Descriptor().Fields().ByName("name")).String()
}

// modelIDByKey 把提供方的默认模型 key 写成 ModelID。
func (n *namer) modelIDByKey(key string) string {
	it := n.find(agentrewire.CtlKind_CTL_KIND_MODEL, func(r *agentrewire.CtlResource) bool { return r.GetModel().GetKey() == key })
	if it == nil {
		return key
	}
	return it.GetModel().GetModelId()
}

// format 把文档里一个字段写成展示值；nil 表示「没有」（空串、0 引用、空集合）。
func (n *namer) format(kind agentrewire.CtlKind, m protoreflect.Message, fd protoreflect.FieldDescriptor) *string {
	name := fd.JSONName()
	v := m.Get(fd)
	if ref, ok := refFields[kind][name]; ok {
		var ids []int64
		if fd.IsList() {
			for i := 0; i < v.List().Len(); i++ {
				ids = append(ids, v.List().Get(i).Int())
			}
		} else if v.Int() != 0 {
			ids = []int64{v.Int()}
		}
		names := make([]string, 0, len(ids))
		for _, id := range ids {
			names = append(names, n.refName(ref, id))
		}
		return nonEmpty(strings.Join(names, ", "))
	}
	if kind == agentrewire.CtlKind_CTL_KIND_AGENT && name == "modelOverride" {
		if !m.Has(fd) {
			return nil
		}
		s := ctldoc.ModelOverrideLabel(v.Message().Interface().(*agentrewire.CtlModelOverride), n.refName)
		return &s
	}
	if kind == agentrewire.CtlKind_CTL_KIND_PROVIDER && name == "defaultModelKey" {
		if v.String() == "" {
			return nil
		}
		s := n.modelIDByKey(v.String())
		return &s
	}
	switch {
	case fd.IsMap():
		var pairs []string
		v.Map().Range(func(k protoreflect.MapKey, val protoreflect.Value) bool {
			pairs = append(pairs, k.String()+"="+val.String())
			return true
		})
		sort.Strings(pairs)
		return nonEmpty(strings.Join(pairs, ", "))
	case fd.Kind() == protoreflect.BoolKind:
		s := strconv.FormatBool(v.Bool())
		return &s
	case fd.Kind() == protoreflect.StringKind:
		return nonEmpty(v.String())
	case fd.Kind() == protoreflect.Int64Kind || fd.Kind() == protoreflect.Int32Kind:
		if v.Int() == 0 {
			return nil
		}
		s := strconv.FormatInt(v.Int(), 10)
		return &s
	}
	s := fmt.Sprint(v.Interface())
	return &s
}

func nonEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func sameValue(a, b *string) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

// fieldChanges 算 create / update 的字段前后值；update 时没变的字段不列。
func (n *namer) fieldChanges(kind agentrewire.CtlKind, cur, next *agentrewire.CtlResource, fields []string) ([]*agentrewire.CtlFieldChange, error) {
	nm := docMessage(next)
	var cm protoreflect.Message
	if cur != nil {
		cm = docMessage(cur)
	}
	var out []*agentrewire.CtlFieldChange
	for _, f := range fields {
		fd := nm.Descriptor().Fields().ByJSONName(f)
		switch {
		case secretFields[f]:
			if c := secretChange(f, nm.Get(fd).String()); c != nil {
				out = append(out, c)
			}
		case f == "configJson":
			before := ""
			if cm != nil {
				before = cm.Get(fd).String()
			}
			changes, err := configChanges(before, nm.Get(fd).String())
			if err != nil {
				return nil, err
			}
			out = append(out, changes...)
		default:
			// 「变了没有」按原始值判断：展示值会丢信息（脚本只剩行数、密钥只剩 ***），
			// 拿它比会把真正的改动整条藏起来。
			if cm != nil && !n.fieldChanged(kind, f, cm, nm, fd) {
				continue
			}
			before, after := n.fieldLabels(kind, f, cur, next, cm, nm, fd)
			out = append(out, &agentrewire.CtlFieldChange{Field: f, Before: before, After: after})
		}
	}
	return out, nil
}

// fieldChanged 报告一个字段的原始值是否变了。顺序不同不算（自动化的环境变量），其余按值比。
func (n *namer) fieldChanged(kind agentrewire.CtlKind, field string, cm, nm protoreflect.Message, fd protoreflect.FieldDescriptor) bool {
	if kind == agentrewire.CtlKind_CTL_KIND_AUTOMATION && field == "env" {
		return ctldoc.AutomationEnvChanged(
			cm.Interface().(*agentrewire.CtlAutomation).GetEnv(),
			nm.Interface().(*agentrewire.CtlAutomation).GetEnv())
	}
	return !sameFieldValue(cm.Get(fd), nm.Get(fd), fd)
}

// sameFieldValue 按字段类型比较原始值：地图按键、列表逐项、消息用 proto.Equal，其余按值。
func sameFieldValue(a, b protoreflect.Value, fd protoreflect.FieldDescriptor) bool {
	switch {
	case fd.IsMap():
		am, bm := a.Map(), b.Map()
		if am.Len() != bm.Len() {
			return false
		}
		equal := true
		am.Range(func(k protoreflect.MapKey, v protoreflect.Value) bool {
			if ov := bm.Get(k); !ov.IsValid() || !sameScalar(v, ov, fd.MapValue().Kind()) {
				equal = false
				return false
			}
			return true
		})
		return equal
	case fd.IsList():
		al, bl := a.List(), b.List()
		if al.Len() != bl.Len() {
			return false
		}
		for i := 0; i < al.Len(); i++ {
			if !sameScalar(al.Get(i), bl.Get(i), fd.Kind()) {
				return false
			}
		}
		return true
	}
	return sameScalar(a, b, fd.Kind())
}

// sameScalar 比较一个值（地图的值与列表的元素也走这里）。
func sameScalar(a, b protoreflect.Value, kind protoreflect.Kind) bool {
	if kind == protoreflect.MessageKind || kind == protoreflect.GroupKind {
		return proto.Equal(a.Message().Interface(), b.Message().Interface())
	}
	return a.Equal(b)
}

// fieldLabels 写一个字段的前后展示值：自动化里需要专门写法的几个字段两仓库共用（ctldoc），
// 别在各自执行端漂移；其余用通用格式。
func (n *namer) fieldLabels(kind agentrewire.CtlKind, field string, cur, next *agentrewire.CtlResource,
	cm, nm protoreflect.Message, fd protoreflect.FieldDescriptor) (before, after *string) {
	if kind == agentrewire.CtlKind_CTL_KIND_AUTOMATION {
		var curDoc *agentrewire.CtlAutomation
		if cur != nil {
			curDoc = cur.GetAutomation()
		}
		if b, a, handled := ctldoc.AutomationFieldLabels(field, curDoc, next.GetAutomation(), n.device.label); handled {
			return b, a
		}
	}
	if cm != nil {
		before = n.format(kind, cm, fd)
	}
	return before, n.format(kind, nm, fd)
}

// secretChange：写入了值就标记 secret；空的 api key 按服务层规则是「沿用原值」，不算变更。
func secretChange(field, value string) *agentrewire.CtlFieldChange {
	if value == "" {
		return nil
	}
	return &agentrewire.CtlFieldChange{Field: field, Secret: true}
}

// configChanges 按键比较后端类型独占设置，字段名写成 config.<键>。
func configChanges(before, after string) ([]*agentrewire.CtlFieldChange, error) {
	b, err := configValues(before)
	if err != nil {
		return nil, err
	}
	a, err := configValues(after)
	if err != nil {
		return nil, err
	}
	keys := map[string]bool{}
	for k := range b {
		keys[k] = true
	}
	for k := range a {
		keys[k] = true
	}
	sorted := make([]string, 0, len(keys))
	for k := range keys {
		sorted = append(sorted, k)
	}
	sort.Strings(sorted)
	var out []*agentrewire.CtlFieldChange
	for _, k := range sorted {
		if sameValue(b[k], a[k]) {
			continue
		}
		out = append(out, &agentrewire.CtlFieldChange{Field: "config." + k, Before: b[k], After: a[k]})
	}
	return out, nil
}

// configValues 把设置对象展开成键 → 展示值：字符串去引号，其它保持紧凑 JSON；空值算「没有」。
func configValues(raw string) (map[string]*string, error) {
	out := map[string]*string{}
	if raw == "" {
		return out, nil
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &obj); err != nil {
		return nil, errBadRequest("configJson must be a JSON object")
	}
	for k, v := range obj {
		var s string
		if json.Unmarshal(v, &s) == nil {
			out[k] = nonEmpty(s)
			continue
		}
		if t := strings.TrimSpace(string(v)); t != "null" {
			out[k] = &t
		}
	}
	return out, nil
}

// approvalInput 把变更清单转成审批卡的 ToolInput。
func approvalInput(command string, c *agentrewire.CtlChange, cascade *blocks.CtlApprovalCascade) blocks.CtlApprovalInput {
	return blocks.CtlApprovalInput{Command: command, Changes: []blocks.CtlApprovalChange{blocks.NewCtlApprovalChange(c, cascade)}}
}
