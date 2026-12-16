package device_facts_svc_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/service/device_facts_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

type stubDevicesForAccount struct {
	self   devicefp.Carrier
	paired []device_facts_svc.PairedDevice
	facts  map[int64]syncwire.DeviceFactsReport
}

func (s *stubDevicesForAccount) Self() (devicefp.Carrier, error) { return s.self, nil }
func (s *stubDevicesForAccount) Paired(context.Context) ([]device_facts_svc.PairedDevice, error) {
	return s.paired, nil
}
func (s *stubDevicesForAccount) ReadFacts(_ context.Context, id int64, _ bool) (syncwire.DeviceFactsReport, error) {
	return s.facts[id], nil
}

type stubServerForAccount struct {
	list syncwire.DeviceFactsList
}

func (s *stubServerForAccount) ListDeviceFacts(context.Context) (syncwire.DeviceFactsList, error) {
	return s.list, nil
}

type stubSelfForAccount struct{}

func (stubSelfForAccount) Current(context.Context) (syncwire.DeviceFactsReport, error) {
	return syncwire.DeviceFactsReport{CollectedAt: 1000}, nil
}
func (stubSelfForAccount) Refresh(context.Context) (syncwire.DeviceFactsReport, error) {
	return syncwire.DeviceFactsReport{CollectedAt: 1000}, nil
}
func (stubSelfForAccount) Connected(context.Context) error    { return nil }
func (stubSelfForAccount) Run(context.Context, time.Duration) {}

func TestDeviceFactsSvc_InAccountTracksAccountMembershipAcrossDirectAndServerDevices(t *testing.T) {
	ctx := context.Background()
	selfFP := devicefp.Carrier("sha256:self")
	pairedInAccount := devicefp.Carrier("sha256:paired-logged-in")
	pairedLocalOnly := devicefp.Carrier("sha256:paired-local-only")
	accountOnlyDesktop := devicefp.Carrier("sha256:other-desktop")

	svc := device_facts_svc.New(
		device_facts_svc.WithSelf(stubSelfForAccount{}),
		device_facts_svc.WithDevices(&stubDevicesForAccount{
			self: selfFP,
			paired: []device_facts_svc.PairedDevice{
				{ID: 1, Fingerprint: pairedInAccount, Name: "Box-A"},
				{ID: 2, Fingerprint: pairedLocalOnly, Name: "Box-LAN"},
			},
			facts: map[int64]syncwire.DeviceFactsReport{
				1: {CollectedAt: 2000, Plugins: []syncwire.DevicePlugin{{SyncID: "p1", Key: "gh", State: syncwire.PluginStateReady}}},
				2: {CollectedAt: 2000},
			},
		}),
		device_facts_svc.WithServer(&stubServerForAccount{
			list: syncwire.DeviceFactsList{
				Devices: []syncwire.DeviceFactsEntry{
					{
						Fingerprint: string(pairedInAccount),
						Name:        "Box-A",
						Kind:        "agentred",
						DeviceFactsResponse: syncwire.DeviceFactsResponse{
							Reported:   true,
							ReportedAt: 1500,
							Report:     &syncwire.DeviceFactsReport{CollectedAt: 1500},
						},
					},
					{
						Fingerprint: string(accountOnlyDesktop),
						Name:        "Mac-B",
						Kind:        "desktop",
						DeviceFactsResponse: syncwire.DeviceFactsResponse{
							Reported:   true,
							ReportedAt: 1800,
							Report:     &syncwire.DeviceFactsReport{CollectedAt: 1800},
						},
					},
				},
			},
		}),
	)

	svc.Sync(ctx)
	views, err := svc.List(ctx)
	require.NoError(t, err)

	byFP := make(map[devicefp.Carrier]*device_facts_svc.DeviceFactsView, len(views))
	for _, v := range views {
		byFP[v.Fingerprint] = v
	}

	require.Contains(t, byFP, pairedInAccount)
	assert.True(t, byFP[pairedInAccount].InAccount, "直连已配对且同时在账号清单里的 agentred 必须标 InAccount=true")
	assert.True(t, byFP[pairedInAccount].Reachable)

	require.Contains(t, byFP, pairedLocalOnly)
	assert.False(t, byFP[pairedLocalOnly].InAccount, "仅局域网配对、不在账号清单里的 agentred 必须标 InAccount=false")

	require.Contains(t, byFP, accountOnlyDesktop)
	assert.True(t, byFP[accountOnlyDesktop].InAccount)
}

func TestSelfDeps_PluginsFieldCompiles(t *testing.T) {
	deps := device_facts_svc.SelfDeps{
		Plugins: func(context.Context) []syncwire.DevicePlugin {
			return []syncwire.DevicePlugin{{SyncID: "p1", Key: "gh", State: syncwire.PluginStateReady}}
		},
	}
	assert.NotNil(t, deps.Plugins)
}
