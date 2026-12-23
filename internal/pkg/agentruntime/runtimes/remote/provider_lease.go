package remote

import (
	"context"
	"sort"
	"strings"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/protowire"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// ProviderLeaseSource hands out this desktop's own credential for providers, as
// short leases attached to a run it sends over a direct connection
// (规格「凭据 › agentred：按需租用」:直连派发时桌面端随这一轮附带一份租约). Providers it
// cannot hand out — including those the target agentred (device) cannot reach —
// are simply absent from the result.
type ProviderLeaseSource interface {
	ProviderLeases(ctx context.Context, device devicefp.Carrier, providerKeys []string) []*agentrewire.ProviderLease
}

// WithProviderLeases installs the lease source used for direct runs. Without it
// no run carries a lease and the agentred leases on its own.
func WithProviderLeases(source ProviderLeaseSource) Option {
	return func(r *Runtime) { r.leaseSource = source }
}

// directRouted is implemented by a connection dialed straight to the agentred
// (LAN), as opposed to a channel through the account relay.
type directRouted interface {
	DirectRoute() bool
}

// buildRunRequest turns the run parameters into the wire request, attaching a
// lease per provider the turn may route to when the current connection is
// direct. Over the relay the agentred leases from the account server itself, so
// no key crosses the relay.
func (r *Runtime) buildRunRequest(ctx context.Context, params wire.RunParams) (*agentrewire.RuntimeRunRequest, error) {
	if r.account != nil {
		params.OriginatorServerURL, params.OriginatorAccountID = r.account(ctx)
	}
	request, err := protowire.RunRequestToProto(params)
	if err != nil {
		return nil, err
	}
	request.ProviderLeases = r.directLeases(ctx, request)
	return request, nil
}

// buildGoalRequest is buildRunRequest for a goal: a goal starts turns on the same
// CLI, so it needs the same leases.
func (r *Runtime) buildGoalRequest(ctx context.Context, params wire.GoalParams) (*agentrewire.RuntimeGoalRequest, error) {
	request, err := protowire.GoalRequestToProto(params)
	if err != nil {
		return nil, err
	}
	request.ProviderLeases = r.directLeases(ctx, request)
	return request, nil
}

// providerTarget is the part of a run or goal request that names its providers.
type providerTarget interface {
	GetLlmProviderKey() string
	GetEngineProfile() *agentrewire.EngineProfile
}

// directLeases returns this desktop's leases for the request's providers when the
// current connection is direct, nil otherwise.
func (r *Runtime) directLeases(ctx context.Context, request providerTarget) []*agentrewire.ProviderLease {
	if r.leaseSource == nil {
		return nil
	}
	if direct, ok := r.conn().(directRouted); !ok || !direct.DirectRoute() {
		return nil
	}
	keys := runProviderKeys(request)
	if len(keys) == 0 {
		return nil
	}
	return r.leaseSource.ProviderLeases(ctx, r.fingerprint(), keys)
}

// runProviderKeys lists, sorted and deduplicated, every provider a turn may
// route to: the turn's own target, the profile's bound provider and each model
// route's provider.
func runProviderKeys(request providerTarget) []string {
	set := map[string]struct{}{}
	add := func(key string) {
		if key = strings.TrimSpace(key); key != "" {
			set[key] = struct{}{}
		}
	}
	add(request.GetLlmProviderKey())
	profile := request.GetEngineProfile()
	add(profile.GetLlmProviderKey())
	if parsed, err := engine_profile_entity.ParseModelRoutes(profile.GetModelRoutes()); err == nil {
		for _, target := range parsed {
			add(target.ProviderKey)
		}
	}
	keys := make([]string, 0, len(set))
	for key := range set {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
