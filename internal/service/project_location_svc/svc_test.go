package project_location_svc

import (
	"context"
	"testing"

	"github.com/cago-frame/cago/pkg/consts"
	. "github.com/smartystreets/goconvey/convey"
	"go.uber.org/mock/gomock"
	"gorm.io/gorm"

	"github.com/agentre-hub/agentre/internal/model/entity/project_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/project_location_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/repository/project_location_repo"
	"github.com/agentre-hub/agentre/internal/repository/project_location_repo/mock_project_location_repo"
	"github.com/agentre-hub/agentre/internal/repository/project_repo"
	"github.com/agentre-hub/agentre/internal/repository/project_repo/mock_project_repo"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc"
	mockRD "github.com/agentre-hub/agentre/internal/service/remote_device_svc/mock_remote_device_svc"
	"github.com/agentre-hub/agentre/internal/service/sync_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

func setupSvc(t *testing.T) (context.Context, *mock_project_location_repo.MockProjectLocationRepo, *mockRD.MockRemoteDeviceSvc, *projectLocationImpl) {
	t.Helper()
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	repo := mock_project_location_repo.NewMockProjectLocationRepo(ctrl)
	rd := mockRD.NewMockRemoteDeviceSvc(ctrl)
	project_location_repo.RegisterProjectLocation(repo)
	remote_device_svc.SetDefault(rd)
	return context.Background(), repo, rd, &projectLocationImpl{}
}

func TestUpsert(t *testing.T) {
	Convey("Upsert", t, func() {
		Convey("新建：no existing row → repo.Create", func() {
			ctx, repo, rd, svc := setupSvc(t)
			rd.EXPECT().Get(ctx, int64(7)).Return(
				&remote_device_svc.DeviceView{ID: 7, Name: "linux-srv", Online: true, DaemonFingerprint: "fp-7"}, nil,
			).AnyTimes()
			repo.EXPECT().FindByProjectAndFingerprint(ctx, int64(1), devicefp.Carrier("fp-7")).Return(nil, gorm.ErrRecordNotFound)
			repo.EXPECT().Create(ctx, gomock.Any()).DoAndReturn(
				func(_ context.Context, p *project_location_entity.ProjectLocation) error {
					p.ID = 42
					return nil
				},
			)
			v, err := svc.Upsert(ctx, 1, "7", "/home/me/foo")
			So(err, ShouldBeNil)
			So(v.ID, ShouldEqual, 42)
			So(v.Path, ShouldEqual, "/home/me/foo")
			So(v.DeviceName, ShouldEqual, "linux-srv")
			So(v.Online, ShouldBeTrue)
		})
		Convey("更新：existing row（同一指纹，device_id 缓存未过期）→ repo.UpdatePath，不动缓存", func() {
			ctx, repo, rd, svc := setupSvc(t)
			rd.EXPECT().Get(ctx, int64(7)).Return(
				&remote_device_svc.DeviceView{ID: 7, Name: "linux-srv", Online: true, DaemonFingerprint: "fp-7"}, nil,
			).AnyTimes()
			existing := &project_location_entity.ProjectLocation{ID: 42, ProjectID: 1, DeviceID: "7", DeviceFingerprint: "fp-7", Path: "/old", Status: consts.ACTIVE}
			repo.EXPECT().FindByProjectAndFingerprint(ctx, int64(1), devicefp.Carrier("fp-7")).Return(existing, nil)
			repo.EXPECT().UpdatePath(ctx, int64(42), "/new").Return(nil)
			v, err := svc.Upsert(ctx, 1, "7", "/new")
			So(err, ShouldBeNil)
			So(v.Path, ShouldEqual, "/new")
		})
		Convey("更新：existing row 的 device_id 缓存过期（重新配对换了本地 id）→ 一并回填缓存", func() {
			ctx, repo, rd, svc := setupSvc(t)
			rd.EXPECT().Get(ctx, int64(9)).Return(
				&remote_device_svc.DeviceView{ID: 9, Name: "linux-srv", Online: true, DaemonFingerprint: "fp-7"}, nil,
			).AnyTimes()
			existing := &project_location_entity.ProjectLocation{ID: 42, ProjectID: 1, DeviceID: "7", DeviceFingerprint: "fp-7", Path: "/old", Status: consts.ACTIVE}
			repo.EXPECT().FindByProjectAndFingerprint(ctx, int64(1), devicefp.Carrier("fp-7")).Return(existing, nil)
			repo.EXPECT().UpdatePath(ctx, int64(42), "/new").Return(nil)
			repo.EXPECT().UpdateDeviceID(ctx, int64(42), "9").Return(nil)
			v, err := svc.Upsert(ctx, 1, "9", "/new")
			So(err, ShouldBeNil)
			So(v.DeviceID, ShouldEqual, "9")
		})
		Convey("远端 device 不存在 → EngineProfileInvalidDevice", func() {
			ctx, _, rd, svc := setupSvc(t)
			rd.EXPECT().Get(ctx, int64(99)).Return(nil, gorm.ErrRecordNotFound)
			_, err := svc.Upsert(ctx, 1, "99", "/foo")
			So(err, ShouldNotBeNil)
		})
		Convey("路径校验失败 → ProjectLocationInvalidPath", func() {
			ctx, _, rd, svc := setupSvc(t)
			rd.EXPECT().Get(ctx, int64(7)).Return(
				&remote_device_svc.DeviceView{ID: 7, Name: "linux-srv", Online: true, DaemonFingerprint: "fp-7"}, nil,
			).AnyTimes()
			_, err := svc.Upsert(ctx, 1, "7", "relative/path")
			So(err, ShouldNotBeNil)
		})
	})
}

func TestListByProject(t *testing.T) {
	Convey("ListByProject 包含 device 状态", t, func() {
		ctx, repo, rd, svc := setupSvc(t)
		repo.EXPECT().ListByProject(ctx, int64(1)).Return([]*project_location_entity.ProjectLocation{
			{ID: 42, ProjectID: 1, DeviceID: "7", DeviceFingerprint: "fp-7", Path: "/home/me/foo", Status: consts.ACTIVE},
		}, nil)
		rd.EXPECT().List(ctx).Return([]*remote_device_svc.DeviceView{
			{ID: 7, Name: "linux-srv", Online: true, DaemonFingerprint: "fp-7"},
		}, nil)
		list, err := svc.ListByProject(ctx, 1)
		So(err, ShouldBeNil)
		So(len(list), ShouldEqual, 1)
		So(list[0].DeviceID, ShouldEqual, "7")
		So(list[0].DeviceName, ShouldEqual, "linux-srv")
		So(list[0].Online, ShouldBeTrue)
	})

	Convey("R2b：本机配对表里查不到该指纹 → 该行不呈现，且清空已缓存的 device_id（数据不丢，行还在）", t, func() {
		ctx, repo, rd, svc := setupSvc(t)
		repo.EXPECT().ListByProject(ctx, int64(1)).Return([]*project_location_entity.ProjectLocation{
			{ID: 43, ProjectID: 1, DeviceID: "9", DeviceFingerprint: "fp-unpaired", Path: "/srv/app", Status: consts.ACTIVE},
		}, nil)
		rd.EXPECT().List(ctx).Return([]*remote_device_svc.DeviceView{}, nil)
		repo.EXPECT().UpdateDeviceID(ctx, int64(43), "").Return(nil)

		list, err := svc.ListByProject(ctx, 1)
		So(err, ShouldBeNil)
		So(list, ShouldBeEmpty)
	})

	Convey("R2b：取得配对行后自动生效 → 回填 device_id 并呈现，用户不需要再做第二件事", t, func() {
		ctx, repo, rd, svc := setupSvc(t)
		repo.EXPECT().ListByProject(ctx, int64(1)).Return([]*project_location_entity.ProjectLocation{
			{ID: 44, ProjectID: 1, DeviceID: "", DeviceFingerprint: "fp-newly-paired", Path: "/srv/app2", Status: consts.ACTIVE},
		}, nil)
		rd.EXPECT().List(ctx).Return([]*remote_device_svc.DeviceView{
			{ID: 11, Name: "new-box", Online: true, DaemonFingerprint: "fp-newly-paired"},
		}, nil)
		repo.EXPECT().UpdateDeviceID(ctx, int64(44), "11").Return(nil)

		list, err := svc.ListByProject(ctx, 1)
		So(err, ShouldBeNil)
		So(len(list), ShouldEqual, 1)
		So(list[0].DeviceID, ShouldEqual, "11")
		So(list[0].DeviceName, ShouldEqual, "new-box")
	})

	Convey("多条未解析记录（不同指纹、同一项目）可并存：各自独立清空缓存，都不呈现", t, func() {
		ctx, repo, rd, svc := setupSvc(t)
		repo.EXPECT().ListByProject(ctx, int64(1)).Return([]*project_location_entity.ProjectLocation{
			{ID: 45, ProjectID: 1, DeviceID: "", DeviceFingerprint: "fp-a", Path: "/srv/a", Status: consts.ACTIVE},
			{ID: 46, ProjectID: 1, DeviceID: "", DeviceFingerprint: "fp-b", Path: "/srv/b", Status: consts.ACTIVE},
		}, nil)
		rd.EXPECT().List(ctx).Return([]*remote_device_svc.DeviceView{}, nil)

		list, err := svc.ListByProject(ctx, 1)
		So(err, ShouldBeNil)
		So(list, ShouldBeEmpty)
	})
}

// 视图必须带上指纹：宿主那侧唯一拿得到的 Agent 设备键是**指纹**
// （chat_svc 的 ChatAgentItem.DeviceID 来自 ExternalDeviceID(be.DeviceFingerprint)），
// 而 DeviceID 是配对表的数字 id 缓存。两个键不同源，前端要按指纹比才对得上；
// 缺了这个字段，「远端 Agent + 已配路径」在界面上永远被判成「还没配路径」。
func TestViewCarriesFingerprintSoHostsCanMatchAgents(t *testing.T) {
	Convey("ListByProject 的每一行都带着该设备的指纹", t, func() {
		ctx, repo, rd, svc := setupSvc(t)
		repo.EXPECT().ListByProject(ctx, int64(1)).Return([]*project_location_entity.ProjectLocation{
			{ID: 42, ProjectID: 1, DeviceID: "7", DeviceFingerprint: "sha256:fp-7", Path: "/home/me/foo", Status: consts.ACTIVE},
		}, nil)
		rd.EXPECT().List(ctx).Return([]*remote_device_svc.DeviceView{
			{ID: 7, Name: "linux-srv", Online: true, DaemonFingerprint: "sha256:fp-7"},
		}, nil)

		list, err := svc.ListByProject(ctx, 1)
		So(err, ShouldBeNil)
		So(len(list), ShouldEqual, 1)
		So(list[0].DeviceFingerprint, ShouldEqual, devicefp.Carrier("sha256:fp-7"))
		// 数字 id 仍旧照常给出——它是缓存，不是自然键。
		So(list[0].DeviceID, ShouldEqual, "7")
	})

	Convey("Upsert 刚写完就回一份带指纹的视图（配完路径立刻能对上 Agent）", t, func() {
		ctx, repo, rd, svc := setupSvc(t)
		rd.EXPECT().Get(ctx, int64(7)).Return(
			&remote_device_svc.DeviceView{ID: 7, Name: "linux-srv", Online: true, DaemonFingerprint: "sha256:fp-7"}, nil,
		).AnyTimes()
		repo.EXPECT().FindByProjectAndFingerprint(ctx, int64(1), devicefp.Carrier("sha256:fp-7")).Return(nil, gorm.ErrRecordNotFound)
		repo.EXPECT().Create(ctx, gomock.Any()).DoAndReturn(
			func(_ context.Context, p *project_location_entity.ProjectLocation) error {
				p.ID = 42
				return nil
			},
		)

		v, err := svc.Upsert(ctx, 1, "7", "/home/me/foo")
		So(err, ShouldBeNil)
		So(v.DeviceFingerprint, ShouldEqual, devicefp.Carrier("sha256:fp-7"))
	})
}

func TestRemoveByProjectAndDevice(t *testing.T) {
	Convey("RemoveByProjectAndDevice → repo.Delete", t, func() {
		ctx, repo, _, svc := setupSvc(t)
		projects := registerProjects(t)
		repo.EXPECT().FindByProjectAndDevice(ctx, int64(1), "7").Return(
			&project_location_entity.ProjectLocation{ID: 42, DeviceFingerprint: "sha256:fp-7"}, nil,
		)
		repo.EXPECT().Delete(ctx, int64(42)).Return(nil)
		projects.EXPECT().Find(ctx, int64(1)).Return(&project_entity.Project{ID: 1, DefaultDeviceFingerprint: "sha256:other"}, nil)
		err := svc.RemoveByProjectAndDevice(ctx, 1, "7")
		So(err, ShouldBeNil)
	})
}

// 规格「项目」:默认设备只能是有路径的设备;移除默认设备的路径时一并清除默认设置,且这一改
// 随项目载荷排进上行。清除本身由 repo.Delete 在同一事务里完成(同步下行删路径也走它),
// 所以替身按真实 repo 的契约:Delete 之后再读项目,默认设备已经是空。
func TestRemoveByProjectAndDevice_GivenTheDefaultDevice_ThenTheDefaultIsCleared(t *testing.T) {
	Convey("Given 项目默认设备是 fp-7 When 移除 fp-7 的路径 Then 默认设备清空并排进上行", t, func() {
		ctx, repo, _, svc := setupSvc(t)
		projects := registerProjects(t)
		rec := &recordingSync{}
		sync_svc.SetDefault(rec)
		t.Cleanup(func() { sync_svc.SetDefault(nil) })
		stored := &project_entity.Project{
			ID: 1, DefaultDeviceFingerprint: "sha256:fp-7", SyncMeta: syncmeta_entity.SyncMeta{SyncID: "proj-1"},
		}
		repo.EXPECT().FindByProjectAndDevice(ctx, int64(1), "7").Return(
			&project_location_entity.ProjectLocation{ID: 42, ProjectID: 1, DeviceFingerprint: "sha256:fp-7"}, nil,
		)
		repo.EXPECT().Delete(ctx, int64(42)).DoAndReturn(func(context.Context, int64) error {
			stored.DefaultDeviceFingerprint = "" // 真实 repo.Delete 在同一事务里清掉默认设备
			return nil
		})
		projects.EXPECT().Find(ctx, int64(1)).DoAndReturn(func(context.Context, int64) (*project_entity.Project, error) {
			cp := *stored
			return &cp, nil
		}).AnyTimes()

		So(svc.RemoveByProjectAndDevice(ctx, 1, "7"), ShouldBeNil)
		var projectUpdates int
		for _, ch := range rec.changes {
			if ch.Kind == syncwire.KindProject && ch.Op == sync_svc.OpUpdate && ch.Meta.SyncID == "proj-1" {
				projectUpdates++
			}
		}
		So(projectUpdates, ShouldEqual, 1)
		So(stored.DefaultDeviceFingerprint, ShouldEqual, devicefp.Carrier(""))
	})
}

func registerProjects(t *testing.T) *mock_project_repo.MockProjectRepo {
	t.Helper()
	m := mock_project_repo.NewMockProjectRepo(gomock.NewController(t))
	project_repo.RegisterProject(m)
	return m
}

// recordingSync 记下交给同步层的每一条本地改动。
type recordingSync struct {
	sync_svc.SyncSvc
	changes []sync_svc.LocalChange
}

func (r *recordingSync) NotifyLocalChange(_ context.Context, ch sync_svc.LocalChange) {
	r.changes = append(r.changes, ch)
}
