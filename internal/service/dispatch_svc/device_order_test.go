package dispatch_svc_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/device_pref_entity"
	"github.com/agentre-hub/agentre/internal/repository/device_pref_repo"
	"github.com/agentre-hub/agentre/internal/repository/device_pref_repo/mock_device_pref_repo"
	"github.com/agentre-hub/agentre/internal/service/dispatch_svc"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// 派发的设备顺序与设备页用同一条规则：先看位次；位次相同、或都没有位次时按指纹，不看
// 读出来的先后。
func TestPlan_DeviceOrder(t *testing.T) {
	account := []dispatch_svc.AccountDevice{
		{Fingerprint: "sha256:zeta", Kind: "desktop", Online: true}, {Fingerprint: otherFP, Kind: "desktop", Online: true},
	}
	cases := []struct {
		name  string
		order []dispatch_svc.DevicePref
		want  []devicefp.Carrier
	}{
		{"the position decides, whatever order the rows are read in",
			[]dispatch_svc.DevicePref{{Fingerprint: boxFP, SortOrder: 2}, {Fingerprint: selfFP, SortOrder: 1}, {Fingerprint: "sha256:zeta"}},
			[]devicefp.Carrier{"sha256:zeta", selfFP, boxFP, otherFP}},
		{"ties and devices without a position go by fingerprint",
			[]dispatch_svc.DevicePref{{Fingerprint: selfFP, SortOrder: 2}, {Fingerprint: boxFP, SortOrder: 2}},
			[]devicefp.Carrier{boxFP, selfFP, otherFP, "sha256:zeta"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld()
			w.localFirst = false
			w.accountOK, w.account, w.order = true, account, tc.order
			p, err := w.svc(t).Plan(context.Background(), &dispatch_svc.PlanRequest{AgentID: 1})
			require.NoError(t, err)
			assert.Equal(t, tc.want, fingerprints(p))
		})
	}
}

// 生产来源把位次与标签都交给判定；少了位次，所有设备就都成了同一位。
func TestDefaultDeps_PrefsCarryThePosition(t *testing.T) {
	repo := mock_device_pref_repo.NewMockDevicePrefRepo(gomock.NewController(t))
	prev := device_pref_repo.DevicePref()
	device_pref_repo.RegisterDevicePref(repo)
	t.Cleanup(func() { device_pref_repo.RegisterDevicePref(prev) })
	repo.EXPECT().List(gomock.Any()).Return([]*device_pref_entity.DevicePref{
		{ID: 9, DeviceFingerprint: selfFP, SortOrder: 3, LabelsJSON: `["gpu"]`},
	}, nil)

	got, err := dispatch_svc.DefaultDeps(nil).Prefs.Order(context.Background())
	require.NoError(t, err)
	assert.Equal(t, []dispatch_svc.DevicePref{{Fingerprint: selfFP, SortOrder: 3, Labels: []string{"gpu"}}}, got)
}
