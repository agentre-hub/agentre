package dispatch_test

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/syncwire/dispatch"
)

// profileRow 代表宿主自己的引擎配置类型:规则不看它的内容,只交还同一个指针。
type profileRow struct{ name string }

// engineRows 是一份已读出的账号数据,同时记下每样东西被查了几次。
type engineRows struct {
	profiles    map[string]*profileRow
	departments map[string]dispatch.DepartmentRefs[string]
	def         *profileRow

	profileErr, departmentErr, defaultErr error
	asked                                 []string
}

func (r *engineRows) Profile(id string) (*profileRow, error) {
	r.asked = append(r.asked, "profile "+id)
	return r.profiles[id], r.profileErr
}

func (r *engineRows) Department(id string) (*dispatch.DepartmentRefs[string], error) {
	r.asked = append(r.asked, "department "+id)
	d, ok := r.departments[id]
	if !ok || r.departmentErr != nil {
		return nil, r.departmentErr
	}
	return &d, nil
}

func (r *engineRows) AccountDefault() (*profileRow, error) {
	r.asked = append(r.asked, "default")
	return r.def, r.defaultErr
}

type (
	refs     = dispatch.MemberRefs[string]
	deptRefs = dispatch.DepartmentRefs[string]
)

// 生效引擎:成员指定的 → 最近的上级部门指定的 → 账号默认。asked 同时钉住读取:逐级查到
// 为止,每个部门只查一次 —— 逐条查库的宿主因此不会多查。
func TestResolveEngine(t *testing.T) {
	own, dept, parent, def := &profileRow{"own"}, &profileRow{"dept"}, &profileRow{"parent"}, &profileRow{"def"}
	all := map[string]*profileRow{"own": own, "dept": dept, "parent": parent}
	cases := []struct {
		name       string
		rows       engineRows
		in         refs
		want       *profileRow
		source     dispatch.EngineSource
		department string
		asked      []string
	}{
		{
			name: "the member's own profile wins and nothing else is read",
			rows: engineRows{profiles: all, departments: map[string]deptRefs{"d": {Profile: "dept"}}, def: def},
			in:   refs{Profile: "own", Department: "d"}, want: own, source: dispatch.EngineSourceMember,
			asked: []string{"profile own"},
		},
		{
			name: "the member's department",
			rows: engineRows{profiles: all, departments: map[string]deptRefs{"d": {Parent: "p", Profile: "dept"}, "p": {Profile: "parent"}}, def: def},
			in:   refs{Department: "d"}, want: dept, source: dispatch.EngineSourceDepartment, department: "d",
			asked: []string{"department d", "profile dept"},
		},
		{
			name: "the nearest ancestor that sets one",
			rows: engineRows{profiles: all, departments: map[string]deptRefs{"d": {Parent: "m"}, "m": {Parent: "p"}, "p": {Profile: "parent"}}, def: def},
			in:   refs{Department: "d"}, want: parent, source: dispatch.EngineSourceDepartment, department: "p",
			asked: []string{"department d", "department m", "department p", "profile parent"},
		},
		{
			name: "no reference anywhere falls to the account default",
			rows: engineRows{profiles: all, departments: map[string]deptRefs{"d": {}}, def: def},
			in:   refs{Department: "d"}, want: def, source: dispatch.EngineSourceAccountDefault,
			asked: []string{"department d", "default"},
		},
		{
			name: "a member without a department goes straight to the account default",
			rows: engineRows{profiles: all, def: def},
			want: def, source: dispatch.EngineSourceAccountDefault, asked: []string{"default"},
		},
		{
			name: "deleted references fall through level by level",
			rows: engineRows{profiles: map[string]*profileRow{"parent": parent}, departments: map[string]deptRefs{
				"d": {Parent: "p", Profile: "gone-dept"}, "p": {Profile: "parent"},
			}, def: def},
			in: refs{Profile: "gone-own", Department: "d"}, want: parent, source: dispatch.EngineSourceDepartment, department: "p",
			asked: []string{"profile gone-own", "department d", "profile gone-dept", "department p", "profile parent"},
		},
		{
			name: "every reference deleted falls to the account default",
			rows: engineRows{departments: map[string]deptRefs{"d": {Profile: "gone"}}, def: def},
			in:   refs{Profile: "gone", Department: "d"}, want: def, source: dispatch.EngineSourceAccountDefault,
			asked: []string{"profile gone", "department d", "profile gone", "default"},
		},
		{
			name: "a missing department ends the walk",
			rows: engineRows{profiles: all, departments: map[string]deptRefs{"d": {Parent: "gone"}}, def: def},
			in:   refs{Department: "d"}, want: def, source: dispatch.EngineSourceAccountDefault,
			asked: []string{"department d", "department gone", "default"},
		},
		{
			name: "a cycle visits each department once, then the account default",
			rows: engineRows{profiles: all, departments: map[string]deptRefs{"a": {Parent: "b"}, "b": {Parent: "c"}, "c": {Parent: "a"}}, def: def},
			in:   refs{Department: "a"}, want: def, source: dispatch.EngineSourceAccountDefault,
			asked: []string{"department a", "department b", "department c", "default"},
		},
		{
			name: "a cycle entered from outside ends too",
			rows: engineRows{profiles: all, departments: map[string]deptRefs{"d": {Parent: "a"}, "a": {Parent: "b"}, "b": {Parent: "a"}}, def: def},
			in:   refs{Department: "d"}, want: def, source: dispatch.EngineSourceAccountDefault,
			asked: []string{"department d", "department a", "department b", "default"},
		},
		{
			name: "a department that is its own parent",
			rows: engineRows{profiles: all, departments: map[string]deptRefs{"a": {Parent: "a"}}, def: def},
			in:   refs{Department: "a"}, want: def, source: dispatch.EngineSourceAccountDefault,
			asked: []string{"department a", "default"},
		},
		{
			name: "a cycle still yields the profile set inside it",
			rows: engineRows{profiles: all, departments: map[string]deptRefs{"a": {Parent: "b"}, "b": {Parent: "a", Profile: "dept"}}, def: def},
			in:   refs{Department: "a"}, want: dept, source: dispatch.EngineSourceDepartment, department: "b",
			asked: []string{"department a", "department b", "profile dept"},
		},
		{
			name: "nothing anywhere",
			rows: engineRows{departments: map[string]deptRefs{"d": {}}},
			in:   refs{Department: "d"}, source: dispatch.EngineSourceNone,
			asked: []string{"department d", "default"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			want := dispatch.EffectiveEngine[string, profileRow]{Profile: tc.want, Source: tc.source, Department: tc.department}

			rows := tc.rows
			got, err := dispatch.ResolveEngine(&rows, tc.in)
			require.NoError(t, err)
			assert.Equal(t, want, got)
			assert.Same(t, tc.want, got.Profile)
			assert.Equal(t, tc.asked, rows.asked)

			// 批量形式:同一份数据一次读出,逐个成员解析,结论相同。
			account := dispatch.AccountEngines[string, profileRow]{
				Profiles: tc.rows.profiles, Departments: tc.rows.departments, Default: tc.rows.def,
			}
			assert.Equal(t, want, account.Resolve(tc.in))
		})
	}
}

// 键是宿主自己的标识:桌面端的本地 id 同样可用,0 就是没有引用。
func TestResolveEngine_GivenNumericIDs_ThenZeroMeansNoReference(t *testing.T) {
	own, def := &profileRow{"own"}, &profileRow{"def"}
	account := dispatch.AccountEngines[int64, profileRow]{
		Profiles: map[int64]*profileRow{0: {"never"}, 7: own},
		Departments: map[int64]dispatch.DepartmentRefs[int64]{
			0: {Profile: 7}, 3: {},
		},
		Default: def,
	}
	assert.Same(t, own, account.Resolve(dispatch.MemberRefs[int64]{Profile: 7}).Profile)
	assert.Same(t, def, account.Resolve(dispatch.MemberRefs[int64]{Department: 3}).Profile)
	assert.Same(t, def, account.Resolve(dispatch.MemberRefs[int64]{}).Profile)
}

// 读取失败不能当作「没有」:那会悄悄换成另一份引擎配置。
func TestResolveEngine_GivenALookupFails_ThenTheErrorIsReturned(t *testing.T) {
	boom := errors.New("boom")
	base := func() engineRows {
		return engineRows{departments: map[string]deptRefs{"d": {Profile: "gone"}}, def: &profileRow{"def"}}
	}
	for name, fail := range map[string]func(*engineRows){
		"profile":         func(r *engineRows) { r.profileErr = boom },
		"department":      func(r *engineRows) { r.departmentErr = boom },
		"account default": func(r *engineRows) { r.defaultErr = boom },
	} {
		t.Run(name, func(t *testing.T) {
			rows := base()
			fail(&rows)
			got, err := dispatch.ResolveEngine(&rows, refs{Department: "d"})
			assert.ErrorIs(t, err, boom)
			assert.Equal(t, dispatch.EffectiveEngine[string, profileRow]{}, got)
		})
	}
}

// 派发要的那几项从引擎配置载荷换来;用到的供应商:主供应商在前,分级路由按档位名排序在后,
// 同一家只列一次。
func TestEngineFrom(t *testing.T) {
	cases := []struct {
		name     string
		main     string
		routes   string
		source   dispatch.ModelSource
		wantKeys []string
	}{
		{"native login", "", "", dispatch.ModelNative, nil},
		{"blank provider key is native login", "  ", "", dispatch.ModelNative, nil},
		{"native login never reaches the routes", "", `{"OPUS":{"providerKey":"a"}}`, dispatch.ModelNative, nil},
		{"main only", " main ", "", dispatch.ModelProvider, []string{"main"}},
		{"empty routes", "main", "{}", dispatch.ModelProvider, []string{"main"}},
		{"null routes", "main", "null", dispatch.ModelProvider, []string{"main"}},
		{
			"main first, then routes by alias", "main",
			`{"SONNET":{"providerKey":"a"},"HAIKU":{"providerKey":"z"},"OPUS":{"providerKey":"m","modelKey":"x"}}`,
			dispatch.ModelProvider, []string{"main", "z", "m", "a"},
		},
		{
			"alias case and spaces do not change the order", "main",
			`{"sonnet":{"providerKey":"a"}," HAIKU ":{"providerKey":" z "},"Opus":{"providerKey":"m"}}`,
			dispatch.ModelProvider, []string{"main", "z", "m", "a"},
		},
		{
			"each provider once", "main",
			`{"OPUS":{"providerKey":"main"},"HAIKU":{"providerKey":"a"},"SONNET":{"providerKey":"a"}}`,
			dispatch.ModelProvider, []string{"main", "a"},
		},
		// 坏路由跑不起来(网关签不出 token),判成「找不到供应商」而不是当它不存在。
		{"a route without a provider", "main", `{"OPUS":{"modelKey":"x"}}`, dispatch.ModelProvider, []string{"main", "modelRoutes.OPUS"}},
		{"unreadable routes", "main", `["OPUS"]`, dispatch.ModelProvider, []string{"main", "modelRoutes"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := dispatch.EngineFrom("e1", syncwire.EngineProfilePayload{
				Type: "claudecode", Name: "main engine", ProviderKey: tc.main,
				Config: syncwire.EngineProfileConfig{ModelRoutes: json.RawMessage(tc.routes)},
			})
			assert.Equal(t, dispatch.EngineProfile{
				SyncID: "e1", Name: "main engine", Runtime: "claudecode",
				ModelSource: tc.source, ProviderKeys: tc.wantKeys,
			}, got)
		})
	}
}
