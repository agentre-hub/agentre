package devicefacts

import (
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
)

// ToWire 把一份情况折成 device.facts 的应答。本机项目路径不上线:agentred 没有它,
// 桌面端的那份另走 server 上报。
func ToWire(report syncwire.DeviceFactsReport) *agentrewire.DeviceFactsResponse {
	out := &agentrewire.DeviceFactsResponse{CollectedAtMs: report.CollectedAt}
	for _, rt := range report.Runtimes {
		out.Runtimes = append(out.Runtimes, &agentrewire.DeviceRuntimeFact{
			Runtime: rt.Runtime, Found: rt.Found, Version: rt.Version, Path: rt.Path,
			MinimumVersion: rt.MinimumVersion, BelowMinimum: rt.BelowMinimum, NativeLogin: rt.NativeLogin,
			NativeLoginMethod: rt.NativeLoginMethod,
		})
	}
	for _, e := range report.ACPEngines {
		out.AcpEngines = append(out.AcpEngines, &agentrewire.DeviceACPEngineFact{EngineSyncId: e.EngineSyncID, Resolvable: e.Resolvable})
	}
	for _, e := range report.ServiceEngines {
		out.ServiceEngines = append(out.ServiceEngines, &agentrewire.DeviceServiceEngineFact{
			EngineSyncId: e.EngineSyncID, Runtime: e.Runtime, CredentialPresent: e.CredentialPresent, CredentialOptional: e.CredentialOptional,
			LastConnection: e.LastConnection, LastConnectionAtMs: e.LastConnectionAt,
		})
	}
	for _, s := range report.SkillPacks {
		out.SkillPacks = append(out.SkillPacks, &agentrewire.DeviceSkillPacks{Runtime: s.Runtime, PackIds: append([]string(nil), s.PackIDs...)})
	}
	for _, p := range report.Plugins {
		pb := &agentrewire.DevicePluginState{
			SyncId:        p.SyncID,
			Key:           p.Key,
			Version:       p.Version,
			State:         p.State,
			Reason:        p.Reason,
			MissingConfig: append([]string(nil), p.MissingConfig...),
			SecretsSet:    append([]string(nil), p.SecretsSet...),
			Account:       p.Account,
		}
		for _, tl := range p.Tools {
			pb.Tools = append(pb.Tools, &agentrewire.DevicePluginTool{
				Name:        tl.Name,
				Title:       tl.Title,
				Description: tl.Description,
				ReadOnly:    tl.ReadOnly,
				Hidden:      tl.Hidden,
				HoldOpen:    tl.HoldOpen,
			})
		}
		out.Plugins = append(out.Plugins, pb)
	}
	for _, a := range report.Apps {
		pb := &agentrewire.DeviceAppState{
			Id:           a.ID,
			Name:         a.Name,
			Description:  a.Description,
			Icon:         a.Icon,
			Version:      a.Version,
			Kind:         a.Kind,
			State:        a.State,
			Reason:       a.Reason,
			Source:       a.Source,
			Autostart:    a.Autostart,
			UsesAgents:   a.UsesAgents,
			VisitorAware: a.VisitorAware,
			Entry:        a.Entry,
			Panel: &agentrewire.DeviceAppPanel{
				DefaultSlot: a.Panel.DefaultSlot,
				Follow:      a.Panel.Follow,
				Permissions: append([]string(nil), a.Panel.Permissions...),
			},
			Shareable: a.Shareable,
		}
		if a.AgentAccess != nil {
			pb.AgentAccess = &agentrewire.DeviceAppAgentAccess{
				Enabled:      a.AgentAccess.Enabled,
				AgentSyncIds: append([]string(nil), a.AgentAccess.AgentSyncIDs...),
				Pending:      a.AgentAccess.Pending,
			}
		}
		out.Apps = append(out.Apps, pb)
	}
	return out
}

// FromWire 是 ToWire 的反方向;列表一律是非 nil 的切片。
func FromWire(resp *agentrewire.DeviceFactsResponse) syncwire.DeviceFactsReport {
	out := syncwire.DeviceFactsReport{
		CollectedAt:    resp.GetCollectedAtMs(),
		Runtimes:       make([]syncwire.RuntimeFact, 0, len(resp.GetRuntimes())),
		ACPEngines:     make([]syncwire.ACPEngineFact, 0, len(resp.GetAcpEngines())),
		ServiceEngines: make([]syncwire.ServiceEngineFact, 0, len(resp.GetServiceEngines())),
		SkillPacks:     make([]syncwire.RuntimeSkillPacks, 0, len(resp.GetSkillPacks())),
		LocalPaths:     []syncwire.LocalPathItem{},
	}
	for _, rt := range resp.GetRuntimes() {
		out.Runtimes = append(out.Runtimes, syncwire.RuntimeFact{
			Runtime: rt.GetRuntime(), Found: rt.GetFound(), Version: rt.GetVersion(), Path: rt.GetPath(),
			MinimumVersion: rt.GetMinimumVersion(), BelowMinimum: rt.GetBelowMinimum(), NativeLogin: rt.GetNativeLogin(),
			NativeLoginMethod: rt.GetNativeLoginMethod(),
		})
	}
	for _, e := range resp.GetAcpEngines() {
		out.ACPEngines = append(out.ACPEngines, syncwire.ACPEngineFact{EngineSyncID: e.GetEngineSyncId(), Resolvable: e.GetResolvable()})
	}
	for _, e := range resp.GetServiceEngines() {
		out.ServiceEngines = append(out.ServiceEngines, syncwire.ServiceEngineFact{
			EngineSyncID: e.GetEngineSyncId(), Runtime: e.GetRuntime(), CredentialPresent: e.GetCredentialPresent(), CredentialOptional: e.GetCredentialOptional(),
			LastConnection: e.GetLastConnection(), LastConnectionAt: e.GetLastConnectionAtMs(),
		})
	}
	for _, s := range resp.GetSkillPacks() {
		out.SkillPacks = append(out.SkillPacks, syncwire.RuntimeSkillPacks{Runtime: s.GetRuntime(), PackIDs: append([]string(nil), s.GetPackIds()...)})
	}
	for _, p := range resp.GetPlugins() {
		if p == nil {
			continue
		}
		dp := syncwire.DevicePlugin{
			SyncID:        p.GetSyncId(),
			Key:           p.GetKey(),
			Version:       p.GetVersion(),
			State:         p.GetState(),
			Reason:        p.GetReason(),
			MissingConfig: append([]string(nil), p.GetMissingConfig()...),
			SecretsSet:    append([]string(nil), p.GetSecretsSet()...),
			Account:       p.GetAccount(),
		}
		for _, tl := range p.GetTools() {
			if tl == nil {
				continue
			}
			dp.Tools = append(dp.Tools, syncwire.DevicePluginTool{
				Name:        tl.GetName(),
				Title:       tl.GetTitle(),
				Description: tl.GetDescription(),
				ReadOnly:    tl.GetReadOnly(),
				Hidden:      tl.GetHidden(),
				HoldOpen:    tl.GetHoldOpen(),
			})
		}
		out.Plugins = append(out.Plugins, dp)
	}
	for _, a := range resp.GetApps() {
		if a == nil {
			continue
		}
		da := syncwire.DeviceApp{
			ID:           a.GetId(),
			Name:         a.GetName(),
			Description:  a.GetDescription(),
			Icon:         a.GetIcon(),
			Version:      a.GetVersion(),
			Kind:         a.GetKind(),
			State:        a.GetState(),
			Reason:       a.GetReason(),
			Source:       a.GetSource(),
			Autostart:    a.GetAutostart(),
			UsesAgents:   a.GetUsesAgents(),
			VisitorAware: a.GetVisitorAware(),
			Entry:        a.GetEntry(),
			Panel: syncwire.AppPanel{
				DefaultSlot: a.GetPanel().GetDefaultSlot(),
				Follow:      a.GetPanel().GetFollow(),
				Permissions: append([]string(nil), a.GetPanel().GetPermissions()...),
			},
			Shareable: a.GetShareable(),
		}
		if acc := a.GetAgentAccess(); acc != nil {
			da.AgentAccess = &syncwire.DeviceAppAgentAccess{
				Enabled:      acc.GetEnabled(),
				AgentSyncIDs: append([]string(nil), acc.GetAgentSyncIds()...),
				Pending:      acc.GetPending(),
			}
		}
		out.Apps = append(out.Apps, da)
	}
	return out
}
