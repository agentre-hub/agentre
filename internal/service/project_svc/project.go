package project_svc

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/memory_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/project_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/pkg/procattr"
	"github.com/agentre-hub/agentre/internal/repository/project_repo"
	"github.com/agentre-hub/agentre/internal/service/memory_svc"
	"github.com/agentre-hub/agentre/internal/service/sync_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// ProjectSvc Project 模块的应用服务。
type ProjectSvc interface {
	Create(ctx context.Context, req *CreateProjectRequest) (*project_entity.Project, error)
	Update(ctx context.Context, req *UpdateProjectRequest) (*project_entity.Project, error)
	// Move 改父项目，含环检测。见 MoveProjectRequest。
	Move(ctx context.Context, req *MoveProjectRequest) (*project_entity.Project, error)
	Reorder(ctx context.Context, req *ReorderProjectsRequest) error
	// Delete 删掉这个项目连同它的整棵子树（任意深度的全部子项目）。子树里任何一处
	// 还有 running / waiting 会话时整体拒绝，一行都不动。
	Delete(ctx context.Context, id int64) error
	// DeleteLeaf 只删这一个项目：名下还有子项目时拒绝（ProjectHasChildren），不级联。
	// agrctl 的 `delete project` 走它——命令面的约定是带子项目的项目拒删，审批卡上也
	// 只写得出被删的那一个。
	DeleteLeaf(ctx context.Context, id int64) error
	Get(ctx context.Context, id int64) (*ProjectDetail, error)
	ListTree(ctx context.Context) ([]*ProjectNode, error)
	// SetLocalPath 就地指定「本机未配置路径」（R10）项目的本机路径，解除该状态；
	// 路径必须存在。指定之后这个项目与本机创建的项目无任何差别（R10 末段）。
	SetLocalPath(ctx context.Context, id int64, path string) (*project_entity.Project, error)
	// ClearLocalPath 把这个项目打回「本机未配置路径」（规格 2026-08-21 决策 6）：
	// 清掉本机路径并置上该状态。**机器上的目录一个字节都不动**，去掉的只是
	// 「这个项目在本机落在哪」这条记录。已经是该状态时是幂等的。
	ClearLocalPath(ctx context.Context, id int64) (*project_entity.Project, error)
	// SetDefaultDevice 设项目默认设备（派发优先级里排在设备顺序之前）；空串清除。只能是在
	// 这个项目里有路径的设备——本机看项目本机路径，其它设备看 project_locations。
	SetDefaultDevice(ctx context.Context, id int64, fingerprint devicefp.Carrier) error
	GetDefaultDevice(ctx context.Context, id int64) (devicefp.Carrier, error)
	// Merge 把 sourceID / targetID 两个本地项目行合并成一个（R11a）：沿用账号侧的
	// 同步标识（两边都没有时沿用先创建的那个的），保留本机项目的本机路径；
	// chat_sessions / project_agents / projects.parent_id / issues /
	// project_locations 五类引用全部改挂到保留下来的那一行，另一行随后被软删。
	Merge(ctx context.Context, req *MergeProjectsRequest) (*project_entity.Project, error)
	// MergePreview 只读地给出 Merge(sourceID, targetID) 会留下哪一行、消失哪一行
	// （判据与 Merge 同一份 chooseMergeWinner），不写库。入参与缺行的拒绝口径与
	// Merge 一致。
	MergePreview(ctx context.Context, sourceID, targetID int64) (*MergePreview, error)
	AddMember(ctx context.Context, projectID, agentID int64) error
	RemoveMember(ctx context.Context, projectID, agentID int64) error
	DetectGitRepo(ctx context.Context, path string) (*GitRepoInfo, error)

	// cwd
	ResolveSessionCwd(ctx context.Context, session *chat_entity.Session) (string, error)
	ResolveProjectCwd(ctx context.Context, projectID int64, deviceID string) (string, error)
}

type projectSvc struct {
	now      func() int64
	sessions SessionPort
	agents   AgentPort
	tx       TxRunner
	self     func() (devicefp.Carrier, error)
}

var defaultProject ProjectSvc = New()

// Default 取默认服务单例。
func Default() ProjectSvc { return defaultProject }

// SetDefault 注入服务实现（测试用 / bootstrap 替换 stub git client 时用）。
func SetDefault(svc ProjectSvc) { defaultProject = svc }

// Option 定制 New 构造出的实例；未给出的窄依赖落到生产仓储单例(ISP,决策 5)。
type Option func(*projectSvc)

// WithSessionPort 供测试注入窄 chat_repo.SessionRepo mock。
func WithSessionPort(p SessionPort) Option { return func(s *projectSvc) { s.sessions = p } }

// WithAgentPort 供测试注入窄 agent_repo.AgentRepo mock。
func WithAgentPort(p AgentPort) Option { return func(s *projectSvc) { s.agents = p } }

// WithTxRunner 供测试注入不连库的事务假实现。
func WithTxRunner(r TxRunner) Option { return func(s *projectSvc) { s.tx = r } }

// WithSelfDevice 供测试注入本机设备指纹来源；默认读 remote_device_svc（钥匙串里的设备身份）。
func WithSelfDevice(f func() (devicefp.Carrier, error)) Option {
	return func(s *projectSvc) { s.self = f }
}

// New 构造默认实现。
func New(opts ...Option) ProjectSvc {
	s := &projectSvc{
		now:      func() int64 { return time.Now().UnixMilli() },
		sessions: sessionRepoDelegate{},
		agents:   agentRepoDelegate{},
		tx:       dbTxRunner{},
		self:     selfDeviceFingerprint,
	}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// ──────────────────────────────────────────────────────────────────────────────
// CRUD
// ──────────────────────────────────────────────────────────────────────────────

func (s *projectSvc) Create(ctx context.Context, req *CreateProjectRequest) (*project_entity.Project, error) {
	now := s.now()
	path := strings.TrimSpace(req.Path)
	p := &project_entity.Project{
		ParentID:    req.ParentID,
		Name:        strings.TrimSpace(req.Name),
		Icon:        strings.TrimSpace(req.Icon),
		Color:       strings.TrimSpace(req.Color),
		Description: strings.TrimSpace(req.Description),
		Path:        path,
		// 路径不必填（规格 2026-08-22 决策 9）：没填就落成「本机未配置路径」那一档
		// （R10），与从账号同步下来、本机还没配路径的项目行是**同一种状态**——
		// 组头那枚可点的「未配置」角标就是它的出口。
		//
		// 由这里推导而不是让调用方传一个标志位：两者互斥（Check 保证 Path 非空与
		// LocalPathMissing 不同时成立），多一个入参就多一种说不通的组合。
		LocalPathMissing: path == "",
		Status:           consts.ACTIVE,
		Createtime:       now,
		Updatetime:       now,
	}
	if err := p.Check(ctx); err != nil {
		return nil, err
	}
	// 路径必须存在 —— 避免用户填错路径后 cwd 解析时才发现。「本机未配置路径」
	// (LocalPathMissing，R10)的项目行没有路径可校验，跳过这一步(R11 读取点)；
	// Check() 已保证此时 Path 非空，两者互斥。
	if !p.LocalPathMissing {
		if _, err := os.Stat(p.Path); err != nil {
			return nil, i18n.NewError(ctx, code.ProjectPathNotExist)
		}
	}
	// 父项目存在且 active。
	if p.ParentID > 0 {
		parent, err := project_repo.Project().Find(ctx, p.ParentID)
		if err != nil {
			return nil, err
		}
		if parent == nil {
			return nil, i18n.NewError(ctx, code.ProjectParentNotFound)
		}
		if !parent.IsActive() {
			return nil, i18n.NewError(ctx, code.ProjectParentInactive)
		}
	}
	// 同级名字唯一。
	dup, err := project_repo.Project().FindByName(ctx, p.ParentID, p.Name)
	if err != nil {
		return nil, err
	}
	if dup != nil {
		return nil, i18n.NewError(ctx, code.ProjectNameDuplicated)
	}
	next, err := project_repo.Project().NextSortOrder(ctx, p.ParentID)
	if err != nil {
		return nil, err
	}
	p.SortOrder = next

	if err := project_repo.Project().Create(ctx, p); err != nil {
		return nil, err
	}
	sync_svc.NotifyCreate(ctx, syncwire.KindProject, p.ID, p.SyncMeta)

	// 初始成员 —— 失败不回滚（用户可以在设置里再加），但记日志。
	for _, agentID := range req.InitialAgentIDs {
		if agentID <= 0 {
			continue
		}
		if err := project_repo.ProjectAgent().Add(ctx, p.ID, agentID); err != nil {
			logger.Ctx(ctx).Warn("project_svc.Create: initial agent add failed",
				zap.Int64("projectId", p.ID),
				zap.Int64("agentId", agentID), zap.Error(err))
			continue
		}
		notifyMemberChange(ctx, p.ID, agentID, sync_svc.OpCreate)
	}
	// 成员写完再发：订阅方据此重新拉取，要拉到带成员的项目。
	sync_svc.NotifyConfigChanged(syncwire.KindProject)
	return p, nil
}

func (s *projectSvc) Update(ctx context.Context, req *UpdateProjectRequest) (*project_entity.Project, error) {
	existing, err := project_repo.Project().Find(ctx, req.ID)
	if err != nil {
		return nil, err
	}
	if existing == nil {
		return nil, i18n.NewError(ctx, code.ProjectNotFound)
	}
	newName := strings.TrimSpace(req.Name)
	if newName != existing.Name {
		dup, err := project_repo.Project().FindByName(ctx, existing.ParentID, newName)
		if err != nil {
			return nil, err
		}
		if dup != nil && dup.ID != existing.ID {
			return nil, i18n.NewError(ctx, code.ProjectNameDuplicated)
		}
	}
	existing.Name = newName
	existing.Icon = strings.TrimSpace(req.Icon)
	existing.Color = strings.TrimSpace(req.Color)
	existing.Description = strings.TrimSpace(req.Description)
	if err := existing.Check(ctx); err != nil {
		return nil, err
	}
	if err := project_repo.Project().Update(ctx, existing); err != nil {
		return nil, err
	}
	sync_svc.NotifyUpdate(ctx, syncwire.KindProject, existing.ID, existing.SyncMeta)
	sync_svc.NotifyConfigChanged(syncwire.KindProject)
	return existing, nil
}

// Move 改父项目，含环检测（规格 2026-08-22 B 段「基本」里的「父项目」那一格）。
//
// 形状照部门那份 `department_svc.Move`：父级存在 + active + 环检测。同一条判据不该
// 在两棵树上长出两个样子。
//
// 环检测**必须在服务端**：设置弹窗把自己从候选里剔掉了，但禁用一个下拉项拦不住
// 直接打端点，而一个环会让每一端的树遍历都走不完。
func (s *projectSvc) Move(ctx context.Context, req *MoveProjectRequest) (*project_entity.Project, error) {
	if req == nil {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	existing, err := project_repo.Project().Find(ctx, req.ID)
	if err != nil {
		return nil, err
	}
	if existing == nil {
		return nil, i18n.NewError(ctx, code.ProjectNotFound)
	}
	if existing.ParentID == req.NewParentID {
		return existing, nil
	}
	if req.NewParentID > 0 {
		parent, err := project_repo.Project().Find(ctx, req.NewParentID)
		if err != nil {
			return nil, err
		}
		if parent == nil {
			return nil, i18n.NewError(ctx, code.ProjectParentNotFound)
		}
		if !parent.IsActive() {
			return nil, i18n.NewError(ctx, code.ProjectParentInactive)
		}
		all, err := project_repo.Project().List(ctx)
		if err != nil {
			return nil, err
		}
		if hasProjectCycle(all, req.NewParentID, existing.ID) {
			return nil, i18n.NewError(ctx, code.ProjectCircularReference)
		}
	}
	// 换了一层之后同级重名要重新判：原来那一层下不重名，不代表新的一层下也不重名。
	dup, err := project_repo.Project().FindByName(ctx, req.NewParentID, existing.Name)
	if err != nil {
		return nil, err
	}
	if dup != nil && dup.ID != existing.ID {
		return nil, i18n.NewError(ctx, code.ProjectNameDuplicated)
	}
	existing.ParentID = req.NewParentID
	existing.Updatetime = s.now()
	if err := project_repo.Project().Update(ctx, existing); err != nil {
		return nil, err
	}
	sync_svc.NotifyUpdate(ctx, syncwire.KindProject, existing.ID, existing.SyncMeta)
	sync_svc.NotifyConfigChanged(syncwire.KindProject)
	return existing, nil
}

// hasProjectCycle 从 startParentID 沿 parent 链向上爬，命中 selfID 即成环。
// 「挂到自己身上」是这条链上最短的那个环，不必单独判。
//
// 走过的节点不再走第二遍：数据里已经有一个不经过 selfID 的环时，这条链永远到不了
// 根，而调用方（Move / Merge）都攥着用户的一次操作在等——Merge 还在事务里。
func hasProjectCycle(all []*project_entity.Project, startParentID, selfID int64) bool {
	index := make(map[int64]*project_entity.Project, len(all))
	for _, p := range all {
		index[p.ID] = p
	}
	seen := make(map[int64]struct{}, len(all))
	cur := startParentID
	for cur > 0 {
		if cur == selfID {
			return true
		}
		if _, visited := seen[cur]; visited {
			return false
		}
		seen[cur] = struct{}{}
		next, ok := index[cur]
		if !ok {
			return false
		}
		cur = next.ParentID
	}
	return false
}

// SetLocalPath 见 ProjectSvc 接口注释（R10）。
//
// 校验与 Create 的路径守卫一致：非空 + 目录存在。不调用 sync_svc.NotifyUpdate——
// 本机路径本就不参与同步载荷（决策 6），指定/更换它是纯本地事件，不应该让这一行
// 在账号侧显得「又改了」。
func (s *projectSvc) SetLocalPath(ctx context.Context, id int64, path string) (*project_entity.Project, error) {
	existing, err := project_repo.Project().Find(ctx, id)
	if err != nil {
		return nil, err
	}
	if existing == nil {
		return nil, i18n.NewError(ctx, code.ProjectNotFound)
	}
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return nil, i18n.NewError(ctx, code.ProjectInvalidPath)
	}
	if _, err := os.Stat(trimmed); err != nil {
		return nil, i18n.NewError(ctx, code.ProjectPathNotExist)
	}
	existing.Path = trimmed
	existing.LocalPathMissing = false
	if err := project_repo.Project().Update(ctx, existing); err != nil {
		return nil, err
	}
	// 本机路径不参与跨端同步，但它照样是这台桌面端项目树要展示的字段——
	// config:changed 与 sync_svc.NotifyUpdate 是两条独立的信号，前者不受「不同步」
	// 的例外约束。
	sync_svc.NotifyConfigChanged(syncwire.KindProject)
	return existing, nil
}

// ClearLocalPath 见 ProjectSvc 接口注释（规格 2026-08-21 决策 6）。
//
// 与 SetLocalPath 同样不调用 sync_svc.NotifyUpdate——本机路径本就不参与同步载荷，
// 去掉它是纯本地事件，不该让这一行在账号侧显得「又改了」。
func (s *projectSvc) ClearLocalPath(ctx context.Context, id int64) (*project_entity.Project, error) {
	existing, err := project_repo.Project().Find(ctx, id)
	if err != nil {
		return nil, err
	}
	if existing == nil {
		return nil, i18n.NewError(ctx, code.ProjectNotFound)
	}
	existing.Path = ""
	existing.LocalPathMissing = true
	if err := project_repo.Project().Update(ctx, existing); err != nil {
		return nil, err
	}
	// 默认设备只能是有路径的设备：本机是默认设备时，去掉本机路径一并清除。
	if existing.DefaultDeviceFingerprint != "" {
		self, err := s.self()
		if err != nil {
			return nil, err
		}
		if existing.DefaultDeviceFingerprint == self {
			if err := project_repo.Project().SetDefaultDevice(ctx, id, ""); err != nil {
				return nil, err
			}
			existing.DefaultDeviceFingerprint = ""
			// 默认设备是项目同步载荷的一部分(本机路径不是):清掉的默认设备要上行。
			sync_svc.NotifyUpdate(ctx, syncwire.KindProject, existing.ID, existing.SyncMeta)
		}
	}
	sync_svc.NotifyConfigChanged(syncwire.KindProject)
	return existing, nil
}

func (s *projectSvc) Reorder(ctx context.Context, req *ReorderProjectsRequest) error {
	if req == nil || req.ParentID < 0 || len(req.OrderedIDs) == 0 {
		return i18n.NewError(ctx, code.InvalidParameter)
	}
	siblings, err := project_repo.Project().ListByParent(ctx, req.ParentID)
	if err != nil {
		return err
	}
	if len(siblings) != len(req.OrderedIDs) {
		return i18n.NewError(ctx, code.InvalidParameter)
	}
	allowed := make(map[int64]struct{}, len(siblings))
	for _, p := range siblings {
		allowed[p.ID] = struct{}{}
	}
	seen := make(map[int64]struct{}, len(req.OrderedIDs))
	for _, id := range req.OrderedIDs {
		if id <= 0 {
			return i18n.NewError(ctx, code.InvalidParameter)
		}
		if _, ok := allowed[id]; !ok {
			return i18n.NewError(ctx, code.InvalidParameter)
		}
		if _, ok := seen[id]; ok {
			return i18n.NewError(ctx, code.InvalidParameter)
		}
		seen[id] = struct{}{}
	}
	if err := project_repo.Project().ReorderSiblings(ctx, req.ParentID, req.OrderedIDs); err != nil {
		return err
	}
	for _, sibling := range siblings {
		sync_svc.NotifyUpdate(ctx, syncwire.KindProject, sibling.ID, sibling.SyncMeta)
	}
	sync_svc.NotifyConfigChanged(syncwire.KindProject)
	return nil
}

// Delete 删掉这个项目**连同它的整棵子树**（任意深度的全部子项目）——删除确认框对
// 用户说的就是「它的 N 个子项目会一并删除」，web 后端同一个动作也是级联的
// （agentre-server 的 workspace_svc.cascadeProjectDelete）。
//
// 全部读写跑在同一个事务里：删了一半的子树比一次拒绝更糟。同步通知与 Merge 同一条
// 口径——事务里只收集，提交成功之后再用外层 ctx 逐条发出（见 Merge 的注释）。
func (s *projectSvc) Delete(ctx context.Context, id int64) error {
	var deleted []sync_svc.LocalChange
	if err := s.tx.RunInTx(ctx, func(txCtx context.Context) error {
		var err error
		deleted, err = s.deleteSubtreeRows(txCtx, id)
		return err
	}); err != nil {
		return err
	}
	cascaded := -1
	for _, ch := range deleted {
		sync_svc.Notify(ctx, ch)
		if ch.Kind == syncwire.KindProject {
			cascaded++
		}
	}
	if cascaded > 0 {
		// 项目名与路径不进日志，只报数。
		logger.Ctx(ctx).Info("project_svc.Delete: subtree deleted with the project",
			zap.Int64("projectId", id), zap.Int("cascadedCount", cascaded))
	}
	sync_svc.NotifyConfigChanged(syncwire.KindProject)
	return nil
}

// DeleteLeaf 见 ProjectSvc 接口注释。摘会话与软删项目行在同一个事务里，通知在提交
// 之后发出，与 Delete 同一条口径。
func (s *projectSvc) DeleteLeaf(ctx context.Context, id int64) error {
	var deleted []sync_svc.LocalChange
	if err := s.tx.RunInTx(ctx, func(txCtx context.Context) error {
		var err error
		deleted, err = s.deleteRows(txCtx, id)
		return err
	}); err != nil {
		return err
	}
	for _, ch := range deleted {
		sync_svc.Notify(ctx, ch)
	}
	sync_svc.NotifyConfigChanged(syncwire.KindProject)
	return nil
}

// deleteSubtreeRows 是 Delete 在事务里的那一段，ctx 必须是事务的 ctx。返回提交成功后
// 要按次序发出的删除通知，子树里每个项目一条。
//
// 先把整棵子树的守卫看完、再动第一行：子树里任何一处还有进行中的会话就整体拒绝，
// 此时一行都还没写。
//
// 次序是**子项目在前、父项目在后**，落库与通知都是。出站队列按入队次序上行、server
// 逐条处理（sync_svc.flush），父项目的墓碑若先到，其它端在子项目的墓碑到达之前看到的
// 是一批指向已删父项目的孤儿——项目树会把它们当顶层挂出来。子在前则每一个中间状态
// 都还是一棵完整的树。
func (s *projectSvc) deleteSubtreeRows(ctx context.Context, id int64) ([]sync_svc.LocalChange, error) {
	all, err := project_repo.Project().List(ctx)
	if err != nil {
		return nil, err
	}
	subtree := projectSubtreeChildrenFirst(all, id)
	if len(subtree) == 0 {
		return nil, i18n.NewError(ctx, code.ProjectNotFound)
	}
	for _, p := range subtree {
		if err := s.refuseIfSessionsInFlight(ctx, p.ID); err != nil {
			return nil, err
		}
	}
	deleted := make([]sync_svc.LocalChange, 0, len(subtree))
	for _, p := range subtree {
		chs, err := s.detachSessionsAndDeleteRow(ctx, p)
		if err != nil {
			return nil, err
		}
		deleted = append(deleted, chs...)
	}
	return deleted, nil
}

// projectSubtreeChildrenFirst 回「rootID 自己 + 它的全部后代」，后序排列：每个项目都
// 排在它的子项目之后，rootID 自己在最后。rootID 不在 all 里时回 nil。
//
// all 只有存活的行（project_repo.List），所以这里展开的就是项目树上看得见的那棵
// 子树。访问过的节点不再展开——数据里已经有环时这里不该转不出来。
func projectSubtreeChildrenFirst(all []*project_entity.Project, rootID int64) []*project_entity.Project {
	childrenOf := make(map[int64][]*project_entity.Project, len(all))
	var root *project_entity.Project
	for _, p := range all {
		if p.ID == rootID {
			root = p
		}
		childrenOf[p.ParentID] = append(childrenOf[p.ParentID], p)
	}
	if root == nil {
		return nil
	}
	out := make([]*project_entity.Project, 0, 1+len(childrenOf[rootID]))
	seen := make(map[int64]struct{}, len(all))
	var walk func(p *project_entity.Project)
	walk = func(p *project_entity.Project) {
		if _, visited := seen[p.ID]; visited {
			return
		}
		seen[p.ID] = struct{}{}
		for _, child := range childrenOf[p.ID] {
			walk(child)
		}
		out = append(out, p)
	}
	walk(root)
	return out
}

// deleteRows 删**单独一行**项目：守卫、摘会话、软删项目行，ctx 必须是事务的 ctx。它
// 返回落库成功后该发的那条删除通知，自己不发——DeleteLeaf 与 Merge 都在事务里用它，
// 通知要等事务提交之后。
//
// 与 Delete 不同，这里遇到子项目是**拒绝**而不是级联。对 Merge 而言走到这一步时
// drop 的子项目应当已经全部改挂到 keep 名下，还剩下任何一个都说明改挂漏了，这时把
// 它连同子树一起删掉会把用户没打算删的项目带走。
func (s *projectSvc) deleteRows(ctx context.Context, id int64) ([]sync_svc.LocalChange, error) {
	existing, err := project_repo.Project().Find(ctx, id)
	if err != nil {
		return nil, err
	}
	if existing == nil {
		return nil, i18n.NewError(ctx, code.ProjectNotFound)
	}
	hasChildren, err := project_repo.Project().HasActiveChildren(ctx, id)
	if err != nil {
		return nil, err
	}
	if hasChildren {
		return nil, i18n.NewError(ctx, code.ProjectHasChildren)
	}
	if err := s.refuseIfSessionsInFlight(ctx, id); err != nil {
		return nil, err
	}
	return s.detachSessionsAndDeleteRow(ctx, existing)
}

// refuseIfSessionsInFlight 还有 running / waiting 会话时拒绝；idle / error 等允许
// （用户主动归档）。
func (s *projectSvc) refuseIfSessionsInFlight(ctx context.Context, id int64) error {
	n, err := s.sessions.CountActiveByProject(ctx, id, []string{"running", "waiting"})
	if err != nil {
		return err
	}
	if n > 0 {
		return i18n.NewError(ctx, code.ProjectHasActiveSessions)
	}
	return nil
}

// detachSessionsAndDeleteRow 是删一行项目的写入部分，守卫由调用方先做完。
func (s *projectSvc) detachSessionsAndDeleteRow(
	ctx context.Context, p *project_entity.Project,
) ([]sync_svc.LocalChange, error) {
	// 名下幸存的（idle / error）会话改挂成自由会话，而不是留下指向已删项目的悬空
	// project_id。ReassignProject 刻意不带 status / purpose 过滤（见 chat_repo 那边
	// 的注释），软删会话与子 agent 委派会话一并摘干净，与 R11a 合并同一条要求。
	//
	// 顺序是「先摘引用、再删项目行」：中途失败时项目还在，用户可以重试；反过来会
	// 留下一批指向不存在项目的会话。失败即整体失败，不留半个状态。
	if err := s.sessions.ReassignProject(ctx, p.ID, 0); err != nil {
		return nil, err
	}
	// 名下的记忆随它一并删，与项目行同一个事务。记忆是硬删，墓碑凭删前读到的元数据，
	// 排在项目的墓碑之前（与子在前同理：每个中间状态都不留孤儿）。
	changes, err := memory_svc.DeleteOwned(ctx, memory_entity.Owner{Kind: memory_entity.OwnerProject, ID: p.ID})
	if err != nil {
		return nil, err
	}
	if err := project_repo.Project().Delete(ctx, p.ID); err != nil {
		return nil, err
	}
	// 名下的路径记录与成员关系随它一并落墓碑，级联在同步层展开（R6）。
	return append(changes, sync_svc.LocalChange{
		Kind: syncwire.KindProject, LocalID: p.ID, Op: sync_svc.OpDelete, Meta: p.SyncMeta,
	}), nil
}

// ──────────────────────────────────────────────────────────────────────────────
// Read / Tree
// ──────────────────────────────────────────────────────────────────────────────

func (s *projectSvc) Get(ctx context.Context, id int64) (*ProjectDetail, error) {
	p, err := project_repo.Project().Find(ctx, id)
	if err != nil {
		return nil, err
	}
	if p == nil {
		return nil, i18n.NewError(ctx, code.ProjectNotFound)
	}
	direct, inherited, err := s.aggregateMembers(ctx, p)
	if err != nil {
		return nil, err
	}
	if err := s.hydrateMemberAgents(ctx, direct, inherited); err != nil {
		return nil, err
	}
	return &ProjectDetail{Project: p, DirectMembers: direct, InheritedMembers: inherited}, nil
}

func (s *projectSvc) ListTree(ctx context.Context) ([]*ProjectNode, error) {
	rows, err := project_repo.Project().List(ctx)
	if err != nil {
		return nil, err
	}
	byID := make(map[int64]*ProjectNode, len(rows))
	roots := make([]*ProjectNode, 0)
	for _, p := range rows {
		byID[p.ID] = &ProjectNode{Project: p}
	}
	for _, p := range rows {
		node := byID[p.ID]
		if p.ParentID == 0 {
			roots = append(roots, node)
			continue
		}
		parent, ok := byID[p.ParentID]
		if !ok {
			// 父项目被软删 / 不存在 —— 当顶层挂出，避免「漂浮」节点丢失。
			roots = append(roots, node)
			continue
		}
		parent.Children = append(parent.Children, node)
	}
	return roots, nil
}

// ──────────────────────────────────────────────────────────────────────────────
// Members
// ──────────────────────────────────────────────────────────────────────────────

func (s *projectSvc) AddMember(ctx context.Context, projectID, agentID int64) error {
	if projectID <= 0 || agentID <= 0 {
		return i18n.NewError(ctx, code.InvalidParameter)
	}
	p, err := project_repo.Project().Find(ctx, projectID)
	if err != nil {
		return err
	}
	if p == nil {
		return i18n.NewError(ctx, code.ProjectNotFound)
	}
	a, err := s.agents.Find(ctx, agentID)
	if err != nil {
		return err
	}
	if a == nil {
		return i18n.NewError(ctx, code.ProjectAgentNotFound)
	}
	if err := project_repo.ProjectAgent().Add(ctx, projectID, agentID); err != nil {
		return err
	}
	notifyMemberChange(ctx, projectID, agentID, sync_svc.OpCreate)
	// 成员关系没有自己的一份前端数据可刷——config:changed 报 KindProject（而不是内部
	// 同步用的 KindProjectAgent），让组织页把这个项目的成员列表重拉一遍（command
	// surface 的 `update project --add-member`）。
	sync_svc.NotifyConfigChanged(syncwire.KindProject)
	return nil
}

func (s *projectSvc) RemoveMember(ctx context.Context, projectID, agentID int64) error {
	if projectID <= 0 || agentID <= 0 {
		return i18n.NewError(ctx, code.InvalidParameter)
	}
	// 成员关系是硬删：同步标识必须在行消失之前读出来（R6 的墓碑靠它上行）。
	meta := memberSyncMeta(ctx, projectID, agentID)
	if err := project_repo.ProjectAgent().Remove(ctx, projectID, agentID); err != nil {
		return err
	}
	sync_svc.NotifyDelete(ctx, syncwire.KindProjectAgent, 0, meta)
	sync_svc.NotifyConfigChanged(syncwire.KindProject)
	return nil
}

// notifyMemberChange / memberSyncMeta 把成员关系那一行的同步元数据交给同步层。
// 同步未装配时一次库都不查（Add 不回传落库后的行，只能反查一次）。
func notifyMemberChange(ctx context.Context, projectID, agentID int64, op string) {
	if !sync_svc.Active() {
		return
	}
	sync_svc.Notify(ctx, sync_svc.LocalChange{
		Kind: syncwire.KindProjectAgent, Op: op,
		Meta: memberSyncMeta(ctx, projectID, agentID),
	})
}

func memberSyncMeta(ctx context.Context, projectID, agentID int64) syncmeta_entity.SyncMeta {
	if !sync_svc.Active() {
		return syncmeta_entity.SyncMeta{}
	}
	rows, err := project_repo.ProjectAgent().ListByProject(ctx, projectID)
	if err != nil {
		logger.Ctx(ctx).Warn("project_svc.memberSyncMeta: read membership failed",
			zap.Int64("projectId", projectID), zap.Error(err))
		return syncmeta_entity.SyncMeta{}
	}
	for _, row := range rows {
		if row.AgentID == agentID {
			return row.SyncMeta
		}
	}
	return syncmeta_entity.SyncMeta{}
}

// ──────────────────────────────────────────────────────────────────────────────
// Git detect（轻量探测，不进入热路径）
// ──────────────────────────────────────────────────────────────────────────────

// DetectGitRepo 探测 path 是否 git 仓库，返回当前分支 / origin。
// 新建项目模态用 —— 用户选完目录后立刻探测一次。git 子命令失败（无 origin / detached HEAD）
// 不算硬错，只是少填字段；只在 Stat 出错时返回 IsGitRepo=false。
//
// path 是用户从「目录选择器」拿到的字符串 —— 已限定为本地路径，不会被远端 inject。
// gosec G204 在这里属于误报，但仍把 path 转成 absolute 再透传，避免 git 解释成
// option（如 --no-pager）。
func (s *projectSvc) DetectGitRepo(ctx context.Context, path string) (*GitRepoInfo, error) {
	path = strings.TrimSpace(path)
	out := &GitRepoInfo{}
	if path == "" {
		return out, nil
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return out, nil //nolint:nilerr // 路径非法对 UI 是"不是 git 仓库"等价信号
	}
	if _, err := os.Stat(filepath.Join(abs, ".git")); err != nil {
		return out, nil //nolint:nilerr // 同上，缺 .git 等价"非 git 仓库"
	}
	out.IsGitRepo = true
	branchCmd := exec.CommandContext( //nolint:gosec // abs 来自本地目录选择器
		ctx, "git", "-C", abs, "rev-parse", "--abbrev-ref", "HEAD")
	procattr.ApplyNoConsoleWindow(branchCmd)
	if branch, err := branchCmd.Output(); err == nil {
		out.CurrentBranch = strings.TrimSpace(string(branch))
	}
	originCmd := exec.CommandContext( //nolint:gosec // 同上
		ctx, "git", "-C", abs, "remote", "get-url", "origin")
	procattr.ApplyNoConsoleWindow(originCmd)
	if origin, err := originCmd.Output(); err == nil {
		out.Origin = strings.TrimSpace(string(origin))
	}
	return out, nil
}
