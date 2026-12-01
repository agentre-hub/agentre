// Package paired_agentred_entity 维护桌面端 LAN 直连 agentred 的充血实体。
package paired_agentred_entity

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/pkg/i18n"

	"github.com/agentre-hub/agentre/internal/pkg/code"

	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// PairedAgentred 单台已配对 agentred 的元数据。
type PairedAgentred struct {
	ID                int64            `gorm:"column:id;primaryKey;autoIncrement"`
	Name              string           `gorm:"column:name;type:text;not null"`
	URL               string           `gorm:"column:url;type:text;not null"`
	DaemonFingerprint devicefp.Carrier `gorm:"column:daemon_fingerprint;type:text;not null"`
	InstanceUUID      string           `gorm:"column:instance_uuid;type:text;not null"`
	TLSMode           string           `gorm:"column:tls_mode;type:text;not null;default:'default'"`
	TLSCertPEM        string           `gorm:"column:tls_cert_pem;type:text;not null;default:''"`
	PairedAt          int64            `gorm:"column:paired_at;type:bigint;not null"`
	LastSeenAt        int64            `gorm:"column:last_seen_at;type:bigint;not null;default:0"`
	LastError         string           `gorm:"column:last_error;type:text;not null;default:''"`
	Status            int              `gorm:"column:status;type:int;not null;default:1"`
	// Origin 标记这一行的直连凭证来源："manual"（默认；手动 LAN 配对与纯中转收编
	// 都是这个值——它们都不是账号下发的直连内容）或 "account"
	// （账号握手下发过地址/证书/凭据，见 IsAccountDirect）。与 IsRelayOnly 正交：
	// 后者只看 url 是否为空，account-direct 行清空前 url 非空、IsRelayOnly()==false。
	Origin string `gorm:"column:origin;type:text;not null;default:'manual'"`
	// DirectURLsJSON 是账号一次下发的全部地址（D6：保存下发的全部地址），JSON 数组。
	// URL 字段单独跟着"地址位"语义走——展示最近一次直连成功的地址，没成功过时是
	// 这个列表的第一个（D6）；手动 LAN 配对/纯中转收编行留空数组。见 DirectURLs /
	// SetDirectURLs。
	DirectURLsJSON string `gorm:"column:direct_urls_json;type:text;not null;default:'[]'"`
	Createtime     int64  `gorm:"column:createtime;type:bigint;not null;default:0"`
	Updatetime     int64  `gorm:"column:updatetime;type:bigint;not null;default:0"`
}

// lastErrorProtocolMismatch 是 LastError 里「协议版本不一致」的取值。
const lastErrorProtocolMismatch = "protocol_mismatch"

// LastErrorProtocolMismatch 给出「协议版本不一致」要落库的 LastError。设备面板要显示两端的
// 版本，而它只读得到这一列，所以对端报来的版本跟在冒号后面；对端没报时没有后半段。
func LastErrorProtocolMismatch(peerVersion string) string {
	if peerVersion == "" {
		return lastErrorProtocolMismatch
	}
	return lastErrorProtocolMismatch + ":" + peerVersion
}

// TableName 绑定表名。
func (*PairedAgentred) TableName() string { return "paired_agentreds" }

// IsActive 是否处于启用态。
func (p *PairedAgentred) IsActive() bool { return p != nil && p.Status == consts.ACTIVE }

// originAccount 是 Origin 列在「账号下发过直连内容」时的取值。其余取值（含默认的
// "manual" 与零值 ""）一概不是账号直连行——本类型不对 Origin 做枚举校验
// （Check 不检查它），零值故意也判 false：手写成零值的行仍是手动配对那一档。
const originAccount = "account"

// IsAccountDirect 报告这一行是否「来自账号的直连」（D6）：账号握手下发过地址/
// 证书/本地直连凭据。与 IsRelayOnly 正交——账号直连行清空前 url 非空，
// IsRelayOnly()==false；手动 LAN 配对来的行 Origin!="account"，即使 url 非空也
// 不是账号直连行。
func (p *PairedAgentred) IsAccountDirect() bool {
	return p != nil && p.Origin == originAccount
}

// DirectURLs 反序列化账号下发的全部地址（D6）。JSON 为空或解析失败一律给空切片
// （非 nil），不 panic。
func (p *PairedAgentred) DirectURLs() []string {
	out := []string{}
	if p == nil || strings.TrimSpace(p.DirectURLsJSON) == "" {
		return out
	}
	if err := json.Unmarshal([]byte(p.DirectURLsJSON), &out); err != nil {
		return []string{}
	}
	if out == nil {
		out = []string{}
	}
	return out
}

// SetDirectURLs 序列化并写回 DirectURLsJSON。nil 存成 "[]" 而不是 "null"，
// 与 DirectURLs 的「未下发时给空切片」对称。
func (p *PairedAgentred) SetDirectURLs(urls []string) {
	if urls == nil {
		urls = []string{}
	}
	b, _ := json.Marshal(urls)
	p.DirectURLsJSON = string(b)
}

// IsRelayOnly 报告这一行只有中转一条路径。它由账号来源收编而来（本机从没 LAN 配对
// 过这台机器），因此没有 LAN 地址可拨；连接侧据此跳过直连、只走中转。
func (p *PairedAgentred) IsRelayOnly() bool {
	return p != nil && strings.TrimSpace(p.URL) == ""
}

// onlineWindowMs 是 last_seen_at 之后被视为「在线」的窗口。
const onlineWindowMs = int64(5 * 60 * 1000)

// IsOnline 给定 now（unix ms）判断是否仍在 5 min 探活窗口内。
// LastSeenAt 为 0（从未握手成功）一律 false。
func (p *PairedAgentred) IsOnline(nowMs int64) bool {
	if p == nil || p.LastSeenAt == 0 {
		return false
	}
	return nowMs-p.LastSeenAt <= onlineWindowMs
}

// validTLSModes 与 internal/daemon/client/tls.go::TLSMode 一致。
var validTLSModes = map[string]struct{}{
	"default": {}, "pin-cert": {}, "ca-bundle": {}, "skip-verify": {},
}

// Check 校验跨字段一致性。
func (p *PairedAgentred) Check(ctx context.Context) error {
	if p == nil {
		return i18n.NewError(ctx, code.RemoteDeviceNotFound)
	}
	if strings.TrimSpace(p.Name) == "" {
		return i18n.NewError(ctx, code.InvalidParameter)
	}
	// 空 URL 合法，且**只**表示一件事：这一行没有 LAN 路径（IsRelayOnly）。
	// 账号里已有、本机从没配对过的 agentred 就长这样——中转按 DaemonFingerprint
	// 寻址，本来就不需要地址。填了地址就必须是个能拨的 ws 地址。
	url := strings.TrimSpace(p.URL)
	if url != "" && !strings.HasPrefix(url, "ws://") && !strings.HasPrefix(url, "wss://") {
		return i18n.NewError(ctx, code.RemoteDeviceURLInvalid)
	}
	if _, ok := validTLSModes[p.TLSMode]; !ok {
		return i18n.NewError(ctx, code.RemoteDeviceTLSConfigInvalid)
	}
	needsPEM := p.TLSMode == "pin-cert" || p.TLSMode == "ca-bundle"
	hasPEM := strings.TrimSpace(p.TLSCertPEM) != ""
	if needsPEM != hasPEM {
		return i18n.NewError(ctx, code.RemoteDeviceTLSConfigInvalid)
	}
	if strings.TrimSpace(string(p.DaemonFingerprint)) == "" {
		return i18n.NewError(ctx, code.InvalidParameter)
	}
	return nil
}
