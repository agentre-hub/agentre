// Package device_pref_svc 是设备页的可编辑项（spec 2026-11-25「设备与设备情况上报 › 设备页」）：
// 设备标签、账号设备顺序、「本机始终排第一」本地开关，以及仅此设备的 CLI 路径覆盖
// （按（运行时类型, 设备）存，决策 13）。
//
// 参与派发的设备与派发函数（dispatch_svc.candidates）是同一组：本机、账号里的其它桌面端
// 与 agentred、本机配对表里的 agentred（未登录账号时只有本机与已配对的 agentred），从不含
// cli / web。设备事实（在线、运行时、凭据）不在这里——那是设备自己上报的只读数据。
package device_pref_svc

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/cago-frame/cago/database/db"
	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/pkg/i18n"
	"gorm.io/gorm"

	"github.com/agentre-hub/agentre/internal/model/entity/app_setting_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/device_pref_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/repository/app_setting_repo"
	"github.com/agentre-hub/agentre/internal/repository/device_pref_repo"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc"
	"github.com/agentre-hub/agentre/internal/service/server_svc"
	"github.com/agentre-hub/agentre/internal/service/sync_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/syncwire/dispatch"

	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// DevicePrefSvc 设备偏好应用服务。
type DevicePrefSvc interface {
	// ListDevices 参与派发的设备，按「有效顺序」（dispatch.OrderDevices）：账号设备顺序，
	// 位次相同按指纹；没有偏好行的设备（新配对的）排在最后；开着「本机始终排第一」时本机
	// 固定第一位。
	ListDevices(ctx context.Context) (*ListDevicesResponse, error)
	// Reorder 按给出的顺序排前，没列出的设备保持原相对顺序排在后面。order 是页面**显示**
	// 的顺序：开着「本机始终排第一」时本机只是在这台电脑上钉在最前，它在 order 里的位置
	// 不算数——本机留在账号设备顺序里原来的位置，其余设备按 order 填其它位置。
	Reorder(ctx context.Context, order []devicefp.Carrier) error
	// UpdateLabels 整体替换一台设备的标签（去空白、去重）。
	UpdateLabels(ctx context.Context, fingerprint devicefp.Carrier, labels []string) error
	// GetLocalFirst / SetLocalFirst 「在这台电脑上，本机始终排第一」，只存本机、默认开。
	GetLocalFirst(ctx context.Context) (bool, error)
	SetLocalFirst(ctx context.Context, on bool) error
	// GetCLIPath 一台设备上某运行时的 CLI 路径覆盖；空 = 自动探测。device 为空取本机。
	GetCLIPath(ctx context.Context, runtimeType string, device devicefp.Carrier) (string, error)
	// SetCLIPath 写覆盖；空路径删除覆盖（回到自动探测）。device 为空取本机。
	SetCLIPath(ctx context.Context, runtimeType string, device devicefp.Carrier, path string) error
}

// DeviceItem 设备列表的一行（只含可编辑项与展示所需的身份）。
type DeviceItem struct {
	Fingerprint devicefp.Carrier `json:"fingerprint"`
	Name        string           `json:"name"`
	IsSelf      bool             `json:"isSelf"`
	// Kind 是设备类型：desktop（本机与其它桌面端）或 agentred。
	Kind   string   `json:"kind"`
	Labels []string `json:"labels"`
}

// ListDevicesResponse 设备列表与本地开关。
type ListDevicesResponse struct {
	Items      []*DeviceItem `json:"items"`
	LocalFirst bool          `json:"localFirst"`
}

// PairedDevice 一台已配对设备的身份。
type PairedDevice struct {
	Fingerprint devicefp.Carrier
	Name        string
}

// AccountDevice 账号设备清单里的一台设备（server 报的类型原样带着，过滤在本服务）。
type AccountDevice struct {
	Fingerprint devicefp.Carrier
	Name        string
	Kind        string
}

// DeviceSource 是本服务眼中「有哪些设备」的窄端口（ISP）。生产实现读 remote_device_svc 与
// 账号设备清单；先读 Account 再读 Paired。
type DeviceSource interface {
	Self() (devicefp.Carrier, error)
	// Account 账号设备清单；未登录或拉不到时 ok=false（只剩本机与已配对的 agentred）。
	// 读到时同时交给配对来源，随后 Paired 按这份清单判定哪些行已离开账号。
	Account(ctx context.Context) (devices []AccountDevice, ok bool)
	// Paired 已配对设备；只靠账号存在、已离开账号的配对行不算（与派发方案同一条判据）。
	Paired(ctx context.Context) ([]PairedDevice, error)
}

// TxRunner 把一次改顺序的全部写入收进一个原子单元；单测顶一个直接调用回调的假实现。
type TxRunner interface {
	RunInTx(ctx context.Context, fn func(ctx context.Context) error) error
}

type dbTxRunner struct{}

func (dbTxRunner) RunInTx(ctx context.Context, fn func(ctx context.Context) error) error {
	return db.Ctx(ctx).Transaction(func(tx *gorm.DB) error {
		return fn(db.WithContextDB(ctx, tx))
	})
}

type remoteDeviceSource struct{}

func (remoteDeviceSource) Self() (devicefp.Carrier, error) {
	return remote_device_svc.Default().DeviceFingerprint()
}

func (remoteDeviceSource) Account(ctx context.Context) ([]AccountDevice, bool) {
	server := server_svc.Server()
	if server == nil {
		return nil, false
	}
	devices, err := server.ListDevices(ctx)
	if err != nil {
		return nil, false
	}
	// 交给配对表那一侧：随后 Paired 的离开账号判据按这份清单，而不是上一份。
	remote_device_svc.Default().RecordAccountDevices(devices)
	out := make([]AccountDevice, 0, len(devices))
	for _, d := range devices {
		out = append(out, AccountDevice{Fingerprint: d.Fingerprint, Name: d.Name, Kind: d.Kind})
	}
	return out, true
}

func (remoteDeviceSource) Paired(ctx context.Context) ([]PairedDevice, error) {
	rows, err := remote_device_svc.Default().List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]PairedDevice, 0, len(rows))
	for _, r := range rows {
		if r != nil && r.DaemonFingerprint != "" && !r.LeftAccount {
			out = append(out, PairedDevice{Fingerprint: r.DaemonFingerprint, Name: r.Name})
		}
	}
	return out, nil
}

type devicePrefSvc struct {
	devices DeviceSource
	tx      TxRunner
}

// Option 定制 New 构造出的实例。
type Option func(*devicePrefSvc)

// WithDevices 注入设备来源（测试用）。
func WithDevices(d DeviceSource) Option { return func(s *devicePrefSvc) { s.devices = d } }

// WithTxRunner 注入事务（测试用）。
func WithTxRunner(r TxRunner) Option { return func(s *devicePrefSvc) { s.tx = r } }

// New 构造默认实现。
func New(opts ...Option) DevicePrefSvc {
	s := &devicePrefSvc{devices: remoteDeviceSource{}, tx: dbTxRunner{}}
	for _, o := range opts {
		o(s)
	}
	return s
}

var defaultSvc DevicePrefSvc = New()

// Default 取默认服务单例。
func Default() DevicePrefSvc { return defaultSvc }

// 设备类型（DeviceItem.Kind）。
const (
	KindDesktop  = "desktop"
	KindAgentred = "agentred"
)

// accountKind 账号清单里参与派发的类型折成 Kind；cli / web 等不参与派发的答空。
func accountKind(kind string) string {
	switch kind {
	case KindDesktop:
		return KindDesktop
	case KindAgentred, "daemon": // daemon 是 agentred 的旧称
		return KindAgentred
	}
	return ""
}

// known 参与派发的设备：本机、账号里的桌面端与 agentred、本机配对表里的 agentred，先后
// 没有意义。每台只出现一次；名字先取账号清单的，没有再取配对表的。
func (s *devicePrefSvc) known(ctx context.Context) (self devicefp.Carrier, items []*DeviceItem, err error) {
	self, err = s.devices.Self()
	if err != nil {
		return "", nil, err
	}
	// 先读账号清单：配对行是否已离开账号按这一次读到的清单判定（见 DeviceSource）。
	account, accountOK := s.devices.Account(ctx)
	paired, err := s.devices.Paired(ctx)
	if err != nil {
		return "", nil, err
	}
	byFP := map[devicefp.Carrier]*DeviceItem{}
	add := func(it *DeviceItem) {
		byFP[it.Fingerprint] = it
		items = append(items, it)
	}
	add(&DeviceItem{Fingerprint: self, IsSelf: true, Kind: KindDesktop, Labels: []string{}})
	if accountOK {
		for _, d := range account {
			kind := accountKind(d.Kind)
			if d.Fingerprint == "" || kind == "" {
				continue
			}
			if it := byFP[d.Fingerprint]; it != nil {
				if it.Name == "" {
					it.Name = d.Name
				}
				continue
			}
			add(&DeviceItem{Fingerprint: d.Fingerprint, Name: d.Name, Kind: kind, Labels: []string{}})
		}
	}
	for _, p := range paired {
		if p.Fingerprint == "" {
			continue
		}
		if it := byFP[p.Fingerprint]; it != nil {
			if it.Name == "" && !it.IsSelf {
				it.Name = p.Name
			}
			continue
		}
		add(&DeviceItem{Fingerprint: p.Fingerprint, Name: p.Name, Kind: KindAgentred, Labels: []string{}})
	}
	return self, items, nil
}

// storedDevices 是参与派发的设备（标签已带进条目）与它们的偏好行。
type storedDevices struct {
	self  devicefp.Carrier
	items []*DeviceItem
	rows  map[devicefp.Carrier]*device_pref_entity.DevicePref
}

func (s *devicePrefSvc) stored(ctx context.Context) (*storedDevices, error) {
	self, items, err := s.known(ctx)
	if err != nil {
		return nil, err
	}
	prefs, err := device_pref_repo.DevicePref().List(ctx)
	if err != nil {
		return nil, err
	}
	d := &storedDevices{self: self, items: items, rows: make(map[devicefp.Carrier]*device_pref_entity.DevicePref, len(prefs))}
	for _, p := range prefs {
		d.rows[p.DeviceFingerprint] = p
	}
	for _, it := range items {
		if p := d.rows[it.Fingerprint]; p != nil {
			it.Labels = p.Labels()
		}
	}
	return d, nil
}

// ordered 按派发用的同一条规则排好；first 是要固定在最前的设备，空即纯账号设备顺序。
func (d *storedDevices) ordered(first devicefp.Carrier) []*DeviceItem {
	fingerprints := make([]string, 0, len(d.items))
	byFP := make(map[string]*DeviceItem, len(d.items))
	places := make([]dispatch.DevicePlace, 0, len(d.rows))
	for _, it := range d.items {
		fingerprints = append(fingerprints, string(it.Fingerprint))
		byFP[string(it.Fingerprint)] = it
	}
	for fp, p := range d.rows {
		places = append(places, dispatch.DevicePlace{Fingerprint: string(fp), SortOrder: p.SortOrder})
	}
	out := make([]*DeviceItem, 0, len(d.items))
	for _, fp := range dispatch.OrderDevices(fingerprints, places, string(first)) {
		out = append(out, byFP[fp])
	}
	return out
}

func nowMillis() int64 { return time.Now().UnixMilli() }

func (s *devicePrefSvc) ListDevices(ctx context.Context) (*ListDevicesResponse, error) {
	devices, err := s.stored(ctx)
	if err != nil {
		return nil, err
	}
	localFirst, err := s.GetLocalFirst(ctx)
	if err != nil {
		return nil, err
	}
	var first devicefp.Carrier
	if localFirst {
		first = devices.self
	}
	return &ListDevicesResponse{Items: devices.ordered(first), LocalFirst: localFirst}, nil
}

func (s *devicePrefSvc) Reorder(ctx context.Context, order []devicefp.Carrier) error {
	seen := make(map[devicefp.Carrier]struct{}, len(order))
	for _, fp := range order {
		if strings.TrimSpace(string(fp)) == "" {
			return i18n.NewError(ctx, code.DevicePrefInvalidOrder)
		}
		if _, dup := seen[fp]; dup {
			return i18n.NewError(ctx, code.DevicePrefInvalidOrder)
		}
		seen[fp] = struct{}{}
	}
	devices, err := s.stored(ctx)
	if err != nil {
		return err
	}
	current := devices.ordered("")
	isKnown := make(map[devicefp.Carrier]struct{}, len(current))
	for _, it := range current {
		isKnown[it.Fingerprint] = struct{}{}
	}
	for _, fp := range order {
		if _, ok := isKnown[fp]; !ok {
			return i18n.NewError(ctx, code.DevicePrefInvalidDevice)
		}
	}
	localFirst, err := s.GetLocalFirst(ctx)
	if err != nil {
		return err
	}
	final := reorderedAccountOrder(current, order, devices.self, localFirst)
	// 同步通知等整笔事务提交之后再发：回滚的写入不该上行。只发位置真的变了的行与新建的行。
	var changes []sync_svc.LocalChange
	err = s.tx.RunInTx(ctx, func(ctx context.Context) error {
		changes = changes[:0]
		for i, fp := range final {
			ch, err := s.place(ctx, fp, i, devices.rows[fp])
			if err != nil {
				return err
			}
			if ch != nil {
				changes = append(changes, *ch)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, ch := range changes {
		sync_svc.Notify(ctx, ch)
	}
	return nil
}

// reorderedAccountOrder 算出新的账号设备顺序：order 里的设备排前，没列出的保持 current
// 里的相对顺序接在后面。pinSelf（本机优先开着）时本机不随 order 移动，留在它在 current
// 里的位置——那个「排第一」只是这台电脑上的显示，不能经同步写进所有人的账号顺序。
func reorderedAccountOrder(current []*DeviceItem, order []devicefp.Carrier, self devicefp.Carrier, pinSelf bool) []devicefp.Carrier {
	selfAt := -1
	if pinSelf {
		selfAt = slices.IndexFunc(current, func(it *DeviceItem) bool { return it.Fingerprint == self })
	}
	moved := func(fp devicefp.Carrier) bool { return selfAt < 0 || fp != self }
	listed := make(map[devicefp.Carrier]struct{}, len(order))
	final := make([]devicefp.Carrier, 0, len(current))
	for _, fp := range order {
		if moved(fp) {
			final = append(final, fp)
			listed[fp] = struct{}{}
		}
	}
	for _, it := range current {
		if _, ok := listed[it.Fingerprint]; !ok && moved(it.Fingerprint) {
			final = append(final, it.Fingerprint)
		}
	}
	if selfAt >= 0 {
		final = slices.Insert(final, min(selfAt, len(final)), self)
	}
	return final
}

// place 把一台设备放到 position：没有偏好行就建一行。返回要上行的改动（位置没变时为 nil）。
func (s *devicePrefSvc) place(ctx context.Context, fp devicefp.Carrier, position int, row *device_pref_entity.DevicePref) (*sync_svc.LocalChange, error) {
	if row == nil {
		p, err := s.createRow(ctx, fp, position, "")
		if err != nil {
			return nil, err
		}
		return &sync_svc.LocalChange{Kind: syncwire.KindDevicePref, LocalID: p.ID, Op: sync_svc.OpCreate, Meta: p.SyncMeta}, nil
	}
	if err := device_pref_repo.DevicePref().SetSortOrder(ctx, fp, position); err != nil {
		return nil, err
	}
	if row.SortOrder == position {
		return nil, nil
	}
	return &sync_svc.LocalChange{Kind: syncwire.KindDevicePref, LocalID: row.ID, Op: sync_svc.OpUpdate, Meta: row.SyncMeta}, nil
}

func (s *devicePrefSvc) createRow(ctx context.Context, fp devicefp.Carrier, position int, labelsJSON string) (*device_pref_entity.DevicePref, error) {
	p := &device_pref_entity.DevicePref{DeviceFingerprint: fp, SortOrder: position, Status: consts.ACTIVE, LabelsJSON: labelsJSON}
	if err := p.Check(ctx); err != nil {
		return nil, err
	}
	if err := device_pref_repo.DevicePref().Create(ctx, p); err != nil {
		return nil, err
	}
	return p, nil
}

func (s *devicePrefSvc) UpdateLabels(ctx context.Context, fingerprint devicefp.Carrier, labels []string) error {
	devices, err := s.stored(ctx)
	if err != nil {
		return err
	}
	rows := devices.rows
	position := slices.IndexFunc(devices.ordered(""), func(it *DeviceItem) bool { return it.Fingerprint == fingerprint })
	if position < 0 {
		return i18n.NewError(ctx, code.DevicePrefInvalidDevice)
	}
	p := &device_pref_entity.DevicePref{}
	p.SetLabels(labels)
	if rows[fingerprint] == nil {
		created, err := s.createRow(ctx, fingerprint, position, p.LabelsJSON)
		if err != nil {
			return err
		}
		sync_svc.NotifyCreate(ctx, syncwire.KindDevicePref, created.ID, created.SyncMeta)
		return nil
	}
	if err := device_pref_repo.DevicePref().SetLabels(ctx, fingerprint, p.LabelsJSON); err != nil {
		return err
	}
	sync_svc.NotifyUpdate(ctx, syncwire.KindDevicePref, rows[fingerprint].ID, rows[fingerprint].SyncMeta)
	return nil
}

func (s *devicePrefSvc) GetLocalFirst(ctx context.Context) (bool, error) {
	item, err := app_setting_repo.AppSetting().Get(ctx, app_setting_entity.KeyDeviceLocalFirst)
	if err != nil {
		return false, err
	}
	if item == nil {
		return true, nil
	}
	return strings.TrimSpace(item.Value) != "false", nil
}

func (s *devicePrefSvc) SetLocalFirst(ctx context.Context, on bool) error {
	value := "false"
	if on {
		value = "true"
	}
	return app_setting_repo.AppSetting().Set(ctx, &app_setting_entity.AppSetting{
		Key: app_setting_entity.KeyDeviceLocalFirst, Value: value, Updatetime: nowMillis(),
	})
}

// resolveDevice 空 = 本机；非空必须是参与派发的设备。
//
// 本机不必列出全部设备（那要向 server 拉账号清单）：派发每次读本机覆盖都走这里。
func (s *devicePrefSvc) resolveDevice(ctx context.Context, device devicefp.Carrier) (devicefp.Carrier, error) {
	if strings.TrimSpace(string(device)) == "" {
		return s.devices.Self()
	}
	_, items, err := s.known(ctx)
	if err != nil {
		return "", err
	}
	if !slices.ContainsFunc(items, func(it *DeviceItem) bool { return it.Fingerprint == device }) {
		return "", i18n.NewError(ctx, code.DevicePrefInvalidDevice)
	}
	return device, nil
}

func (s *devicePrefSvc) GetCLIPath(ctx context.Context, runtimeType string, device devicefp.Carrier) (string, error) {
	fp, err := s.resolveDevice(ctx, device)
	if err != nil {
		return "", err
	}
	row, err := device_pref_repo.CLIPath().Find(ctx, strings.TrimSpace(runtimeType), fp)
	if err != nil || row == nil {
		return "", err
	}
	return row.CLIPath, nil
}

func (s *devicePrefSvc) SetCLIPath(ctx context.Context, runtimeType string, device devicefp.Carrier, path string) error {
	runtimeType = strings.TrimSpace(runtimeType)
	probe := &device_pref_entity.CLIPathOverride{RuntimeType: runtimeType, DeviceFingerprint: "x"}
	if err := probe.Check(ctx); err != nil {
		return err
	}
	fp, err := s.resolveDevice(ctx, device)
	if err != nil {
		return err
	}
	path = strings.TrimSpace(path)
	row, err := device_pref_repo.CLIPath().Find(ctx, runtimeType, fp)
	if err != nil {
		return err
	}
	switch {
	case row == nil && path == "":
		return nil
	case row == nil:
		created := &device_pref_entity.CLIPathOverride{
			RuntimeType: runtimeType, DeviceFingerprint: fp, CLIPath: path, Status: consts.ACTIVE,
		}
		if err := device_pref_repo.CLIPath().Create(ctx, created); err != nil {
			return err
		}
		sync_svc.NotifyCreate(ctx, syncwire.KindDeviceCLIPath, created.ID, created.SyncMeta)
		return nil
	case path == "":
		if err := device_pref_repo.CLIPath().Delete(ctx, row.ID); err != nil {
			return err
		}
		sync_svc.NotifyDelete(ctx, syncwire.KindDeviceCLIPath, row.ID, row.SyncMeta)
		return nil
	default:
		if err := device_pref_repo.CLIPath().UpdatePath(ctx, row.ID, path); err != nil {
			return err
		}
		sync_svc.NotifyUpdate(ctx, syncwire.KindDeviceCLIPath, row.ID, row.SyncMeta)
		return nil
	}
}
