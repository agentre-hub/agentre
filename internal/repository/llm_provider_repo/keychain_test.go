package llm_provider_repo_test

import (
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/pkg/utils/testutils"
	"github.com/smartystreets/goconvey/convey"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_model_entity"
	"github.com/agentre-hub/agentre/internal/pkg/keychain"
	"github.com/agentre-hub/agentre/internal/repository/llm_provider_repo"
)

// noAPIKeyColumn 匹配不含 api_key 列的 SQL：该列必须永远不进写语句。
const noAPIKeyColumn = "(?:[^a]|a[^p])*$" //nolint:gosec // G101: a SQL-matching regex named after the column, not a credential.

// brokenKeychain 模拟钥匙串不可用：所有读写都失败。
type brokenKeychain struct{}

func (brokenKeychain) Get(string) (string, error) { return "", errors.New("locked") }
func (brokenKeychain) Set(string, string) error   { return errors.New("locked") }
func (brokenKeychain) Delete(string) error        { return errors.New("locked") }

func TestLLMProviderRepo_APIKeyInKeychain(t *testing.T) {
	convey.Convey("API Key 只住在钥匙串，SQLite 没有这一列", t, func() {
		ctx, _, mock := testutils.Database(t)
		kc := keychain.NewMemory()
		repo := llm_provider_repo.NewLLMProviderWithKeychain(kc)
		slot := keychain.LLMProviderAPIKeyAccount("pk-1")

		convey.Convey("CreateWithModels 把 key 写进钥匙串，INSERT 不带 api_key 列，实体仍带 key", func() {
			p := &llm_provider_entity.LLMProvider{ProviderKey: "pk-1", Name: "c", APIKey: "sk-secret", Status: consts.ACTIVE}
			mock.ExpectBegin()
			mock.ExpectExec("^INSERT INTO `llm_providers` " + noAPIKeyColumn).WillReturnResult(sqlmock.NewResult(7, 1))
			mock.ExpectExec("UPDATE `llm_providers` SET `default_model_key`").WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectCommit()

			require.NoError(t, repo.CreateWithModels(ctx, p, nil, "mk"))
			got, err := kc.Get(slot)
			require.NoError(t, err)
			assert.Equal(t, "sk-secret", got)
			assert.Equal(t, "sk-secret", p.APIKey)
			assert.NoError(t, mock.ExpectationsWereMet())
		})

		convey.Convey("Update 写钥匙串且 UPDATE 语句不含 api_key", func() {
			mock.ExpectBegin()
			mock.ExpectExec("^UPDATE `llm_providers` SET " + noAPIKeyColumn).WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectCommit()
			require.NoError(t, repo.Update(ctx, &llm_provider_entity.LLMProvider{ID: 8, ProviderKey: "pk-1", APIKey: "sk-new", Status: consts.ACTIVE}))
			got, _ := kc.Get(slot)
			assert.Equal(t, "sk-new", got)
			assert.NoError(t, mock.ExpectationsWereMet())
		})

		convey.Convey("读路径从钥匙串回填 key（Find / FindByKey / List / BatchFindByKey / ListByKeysAnyStatus / FindByName）", func() {
			require.NoError(t, kc.Set(slot, "sk-kc"))
			row := func() *sqlmock.Rows {
				return providerRows().AddRow(1, "anthropic", "c", "", llm_provider_entity.EnabledOn, "mk", "pk-1", consts.ACTIVE, int64(0), int64(0))
			}
			mock.ExpectQuery("SELECT \\* FROM `llm_providers`").WillReturnRows(row())
			p, err := repo.Find(ctx, 1)
			require.NoError(t, err)
			assert.Equal(t, "sk-kc", p.APIKey)

			mock.ExpectQuery("SELECT \\* FROM `llm_providers`").WillReturnRows(row())
			p, err = repo.FindByKey(ctx, "pk-1")
			require.NoError(t, err)
			assert.Equal(t, "sk-kc", p.APIKey)

			mock.ExpectQuery("SELECT \\* FROM `llm_providers`").WillReturnRows(row())
			p, err = repo.FindByName(ctx, "c")
			require.NoError(t, err)
			assert.Equal(t, "sk-kc", p.APIKey)

			mock.ExpectQuery("SELECT \\* FROM `llm_providers`").WillReturnRows(row())
			list, err := repo.List(ctx)
			require.NoError(t, err)
			assert.Equal(t, "sk-kc", list[0].APIKey)

			mock.ExpectQuery("SELECT \\* FROM `llm_providers`").WillReturnRows(row())
			m, err := repo.BatchFindByKey(ctx, []string{"pk-1"})
			require.NoError(t, err)
			assert.Equal(t, "sk-kc", m["pk-1"].APIKey)

			mock.ExpectQuery("SELECT \\* FROM `llm_providers`").WillReturnRows(row())
			m, err = repo.ListByKeysAnyStatus(ctx, []string{"pk-1"})
			require.NoError(t, err)
			assert.Equal(t, "sk-kc", m["pk-1"].APIKey)
		})

		convey.Convey("UpsertFromSync（下行）把收到的 key 写进钥匙串而不是列", func() {
			mock.ExpectBegin()
			mock.ExpectQuery("SELECT \\* FROM `llm_providers` WHERE provider_key").WillReturnRows(providerRowsWithSyncMeta())
			mock.ExpectExec("^INSERT INTO `llm_providers` " + noAPIKeyColumn).WillReturnResult(sqlmock.NewResult(3, 1))
			mock.ExpectExec("UPDATE `llm_provider_models` SET `status`").WillReturnResult(sqlmock.NewResult(0, 0))
			mock.ExpectCommit()
			p := &llm_provider_entity.LLMProvider{ProviderKey: "pk-1", Name: "c", APIKey: "sk-synced", Status: consts.ACTIVE}
			require.NoError(t, repo.UpsertFromSync(ctx, p, []*llm_provider_model_entity.LLMProviderModel{}, "any", "[]"))
			got, err := kc.Get(slot)
			require.NoError(t, err)
			assert.Equal(t, "sk-synced", got)
			assert.NoError(t, mock.ExpectationsWereMet())
		})

		convey.Convey("空 key 清掉钥匙串槽位", func() {
			require.NoError(t, kc.Set(slot, "old"))
			mock.ExpectBegin()
			mock.ExpectExec("UPDATE `llm_providers` SET").WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectCommit()
			require.NoError(t, repo.Update(ctx, &llm_provider_entity.LLMProvider{ID: 8, ProviderKey: "pk-1", Status: consts.ACTIVE}))
			_, err := kc.Get(slot)
			assert.ErrorIs(t, err, keychain.ErrNotFound)
		})

		convey.Convey("DeleteWithModels 事务成功后清掉钥匙串槽位", func() {
			require.NoError(t, kc.Set(slot, "sk"))
			mock.ExpectQuery("SELECT `provider_key` FROM `llm_providers` WHERE id = \\?").
				WillReturnRows(sqlmock.NewRows([]string{"provider_key"}).AddRow("pk-1"))
			mock.ExpectBegin()
			mock.ExpectExec("UPDATE `llm_providers`").WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectExec("UPDATE `llm_provider_models`").WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectCommit()
			require.NoError(t, repo.DeleteWithModels(ctx, 3))
			_, err := kc.Get(slot)
			assert.ErrorIs(t, err, keychain.ErrNotFound)
		})
	})
}

func TestLLMProviderRepo_KeychainUnavailable(t *testing.T) {
	convey.Convey("钥匙串不可用：写失败报 ErrKeychainUnavailable，且不落明文、不发写 SQL", t, func() {
		ctx, _, mock := testutils.Database(t)
		repo := llm_provider_repo.NewLLMProviderWithKeychain(brokenKeychain{})

		convey.Convey("CreateWithModels", func() {
			err := repo.CreateWithModels(ctx, &llm_provider_entity.LLMProvider{ProviderKey: "pk-1", APIKey: "sk"}, nil, "")
			assert.ErrorIs(t, err, llm_provider_repo.ErrKeychainUnavailable)
			assert.NoError(t, mock.ExpectationsWereMet())
		})
		convey.Convey("Update", func() {
			err := repo.Update(ctx, &llm_provider_entity.LLMProvider{ID: 1, ProviderKey: "pk-1", APIKey: "sk"})
			assert.ErrorIs(t, err, llm_provider_repo.ErrKeychainUnavailable)
			assert.NoError(t, mock.ExpectationsWereMet())
		})
		convey.Convey("UpsertFromSync", func() {
			err := repo.UpsertFromSync(ctx, &llm_provider_entity.LLMProvider{ProviderKey: "pk-1", APIKey: "sk"}, nil, "any", "[]")
			assert.ErrorIs(t, err, llm_provider_repo.ErrKeychainUnavailable)
			assert.NoError(t, mock.ExpectationsWereMet())
		})
		convey.Convey("没有注册任何钥匙串（nil）同样拒绝", func() {
			keychain.SetDefault(nil)
			err := llm_provider_repo.NewLLMProvider().Update(ctx, &llm_provider_entity.LLMProvider{ID: 1, ProviderKey: "pk-1", APIKey: "sk"})
			assert.ErrorIs(t, err, llm_provider_repo.ErrKeychainUnavailable)
			// 同步下行要在动数据库之前就拒绝，不能留下一家有新设置、没有 key 的供应商。
			err = llm_provider_repo.NewLLMProvider().UpsertFromSync(ctx, &llm_provider_entity.LLMProvider{ProviderKey: "pk-1", APIKey: "sk"}, nil, "any", "[]")
			assert.ErrorIs(t, err, llm_provider_repo.ErrKeychainUnavailable)
			assert.NoError(t, mock.ExpectationsWereMet())
		})
	})
}

// 同步用它决定要不要去补取：有 key、没有 key 都算能用，读不了才算不能。
func TestLLMProviderRepo_CheckKeyStore(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	kc := keychain.NewMemory()
	repo := llm_provider_repo.NewLLMProviderWithKeychain(kc)
	require.NoError(t, repo.CheckKeyStore(ctx, "pk-1"))
	require.NoError(t, kc.Set(keychain.LLMProviderAPIKeyAccount("pk-1"), "sk"))
	require.NoError(t, repo.CheckKeyStore(ctx, "pk-1"))

	err := llm_provider_repo.NewLLMProviderWithKeychain(brokenKeychain{}).CheckKeyStore(ctx, "pk-1")
	require.ErrorIs(t, err, llm_provider_repo.ErrKeychainUnavailable)
	assert.NoError(t, mock.ExpectationsWereMet())
}

type toggleKeychain struct {
	keychain.Keychain
	failSet    bool
	failDelete bool
	writes     int
}

func (k *toggleKeychain) Set(account, secret string) error {
	k.writes++
	if k.failSet {
		return errors.New("set failed")
	}
	return k.Keychain.Set(account, secret)
}

func (k *toggleKeychain) Delete(account string) error {
	k.writes++
	if k.failDelete {
		return errors.New("delete failed")
	}
	return k.Keychain.Delete(account)
}

func existingProviderRow(key string) *sqlmock.Rows {
	return sqlmock.NewRows([]string{
		"id", "provider_key", "type", "name", "base_url", "enabled",
		"default_model_key", "status", "createtime", "updatetime",
		"sync_id", "sync_account_id", "sync_version", "sync_updated_at",
		"sync_origin_fingerprint", "sync_deleted_at",
	}).AddRow(
		int64(5), key, "anthropic", "old", "", llm_provider_entity.EnabledOn,
		"", consts.ACTIVE, int64(1), int64(1),
		key, int64(0), int64(0), int64(0), "", int64(0),
	)
}

// 数据库任一步失败时，旧 key 必须还在钥匙串里；新 key 一律不落地。
func TestLLMProviderRepo_UpsertFromSync_GivenDatabaseFailure_ThenOldKeyStays(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(sqlmock.Sqlmock)
		// 没删过旧 key 就一次也不碰钥匙串：开头读到的那份可能已经过时，写回去会盖掉
		// 用户刚在设置里换的 key。提交失败时才有一次删、一次恢复。
		wantWrites int
	}{
		{
			name: "row write",
			setup: func(mock sqlmock.Sqlmock) {
				mock.ExpectExec("UPDATE `llm_providers` SET").WillReturnError(errors.New("write failed"))
			},
		},
		{
			name: "model write",
			setup: func(mock sqlmock.Sqlmock) {
				mock.ExpectExec("UPDATE `llm_providers` SET").WillReturnResult(sqlmock.NewResult(0, 1))
				mock.ExpectQuery("SELECT \\* FROM `llm_provider_models` WHERE model_key = \\?").
					WillReturnError(gorm.ErrRecordNotFound)
				mock.ExpectExec("INSERT INTO `llm_provider_models`").WillReturnError(errors.New("model failed"))
			},
		},
		{
			name: "commit",
			setup: func(mock sqlmock.Sqlmock) {
				mock.ExpectExec("UPDATE `llm_providers` SET").WillReturnResult(sqlmock.NewResult(0, 1))
				mock.ExpectExec("UPDATE `llm_provider_models` SET `status`=\\?").WillReturnResult(sqlmock.NewResult(0, 0))
				mock.ExpectCommit().WillReturnError(errors.New("commit failed"))
			},
			wantWrites: 2,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, _, mock := testutils.Database(t)
			kc := &toggleKeychain{Keychain: keychain.NewMemory()}
			slot := keychain.LLMProviderAPIKeyAccount("pk-1")
			require.NoError(t, kc.Keychain.Set(slot, "sk-old"))
			repo := llm_provider_repo.NewLLMProviderWithKeychain(kc)

			mock.ExpectBegin()
			mock.ExpectQuery("SELECT \\* FROM `llm_providers` WHERE provider_key = \\?").
				WithArgs("pk-1", 1).WillReturnRows(existingProviderRow("pk-1"))
			tc.setup(mock)
			if tc.name != "commit" {
				mock.ExpectRollback()
			}

			models := []*llm_provider_model_entity.LLMProviderModel{}
			if tc.name == "model write" {
				models = append(models, &llm_provider_model_entity.LLMProviderModel{
					ModelKey: "mk-new", ModelID: "m", Enabled: llm_provider_model_entity.EnabledOn, Status: consts.ACTIVE,
				})
			}
			err := repo.UpsertFromSync(ctx, &llm_provider_entity.LLMProvider{
				ProviderKey: "pk-1", Type: "anthropic", Name: "new", APIKey: "sk-new", Status: consts.ACTIVE,
			}, models, "devices", `["sha256:a"]`)
			require.Error(t, err)

			got, err := kc.Get(slot)
			require.NoError(t, err, "数据库失败后旧 key 必须原样保留")
			assert.Equal(t, "sk-old", got)
			assert.Equal(t, tc.wantWrites, kc.writes)
			assert.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

// 提交失败后连旧 key 也恢复不了：两个错误都要报出来，不能只剩提交失败。
func TestLLMProviderRepo_UpsertFromSync_GivenRestoreFails_ThenBothErrorsAreReported(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	inner := keychain.NewMemory()
	require.NoError(t, inner.Set(keychain.LLMProviderAPIKeyAccount("pk-1"), "sk-old"))
	repo := llm_provider_repo.NewLLMProviderWithKeychain(&toggleKeychain{Keychain: inner, failSet: true})

	commitErr := errors.New("commit failed")
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT \\* FROM `llm_providers` WHERE provider_key = \\?").
		WithArgs("pk-1", 1).WillReturnRows(existingProviderRow("pk-1"))
	mock.ExpectExec("UPDATE `llm_providers` SET").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("UPDATE `llm_provider_models` SET `status`=\\?").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectCommit().WillReturnError(commitErr)

	err := repo.UpsertFromSync(ctx, &llm_provider_entity.LLMProvider{
		ProviderKey: "pk-1", Type: "anthropic", Name: "new", APIKey: "sk-new", Status: consts.ACTIVE,
	}, nil, "any", "[]")
	assert.ErrorIs(t, err, commitErr)
	assert.ErrorIs(t, err, llm_provider_repo.ErrKeychainUnavailable)
}

// 事务内清旧 key 失败：整个数据库事务回滚，旧 key 不变；不会先换成新 key。
func TestLLMProviderRepo_UpsertFromSync_GivenDeleteOldKeyFails_ThenRollsBack(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	inner := keychain.NewMemory()
	slot := keychain.LLMProviderAPIKeyAccount("pk-1")
	require.NoError(t, inner.Set(slot, "sk-old"))
	kc := &toggleKeychain{Keychain: inner, failDelete: true}
	repo := llm_provider_repo.NewLLMProviderWithKeychain(kc)

	mock.ExpectBegin()
	mock.ExpectQuery("SELECT \\* FROM `llm_providers` WHERE provider_key = \\?").
		WithArgs("pk-1", 1).WillReturnRows(existingProviderRow("pk-1"))
	mock.ExpectExec("UPDATE `llm_providers` SET").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("UPDATE `llm_provider_models` SET `status`=\\?").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectRollback()

	err := repo.UpsertFromSync(ctx, &llm_provider_entity.LLMProvider{
		ProviderKey: "pk-1", Type: "anthropic", Name: "new", APIKey: "sk-new", Status: consts.ACTIVE,
	}, nil, "devices", `["sha256:a"]`)
	require.ErrorIs(t, err, llm_provider_repo.ErrKeychainUnavailable)
	got, err := inner.Get(slot)
	require.NoError(t, err)
	assert.Equal(t, "sk-old", got)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 提交成功后写新 key 失败：数据库已是新设置，但旧 key 已在提交前删掉，供应商没有任何
// 可用的 key——不会拿旧 key 去请求新地址。apply 返回错误，现有暂缓重试会再落地。
func TestLLMProviderRepo_UpsertFromSync_GivenSetNewKeyFails_ThenNoKeyIsLeft(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	inner := keychain.NewMemory()
	slot := keychain.LLMProviderAPIKeyAccount("pk-1")
	require.NoError(t, inner.Set(slot, "sk-old"))
	kc := &toggleKeychain{Keychain: inner, failSet: true}
	repo := llm_provider_repo.NewLLMProviderWithKeychain(kc)

	mock.ExpectBegin()
	mock.ExpectQuery("SELECT \\* FROM `llm_providers` WHERE provider_key = \\?").
		WithArgs("pk-1", 1).WillReturnRows(existingProviderRow("pk-1"))
	mock.ExpectExec("UPDATE `llm_providers` SET").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("UPDATE `llm_provider_models` SET `status`=\\?").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectCommit()

	err := repo.UpsertFromSync(ctx, &llm_provider_entity.LLMProvider{
		ProviderKey: "pk-1", Type: "anthropic", Name: "new", APIKey: "sk-new", Status: consts.ACTIVE,
	}, nil, "devices", `["sha256:a"]`)
	require.ErrorIs(t, err, llm_provider_repo.ErrKeychainUnavailable)
	_, err = inner.Get(slot)
	assert.ErrorIs(t, err, keychain.ErrNotFound, "旧 key 已删、新 key 没写上，供应商不可用而不是用旧 key")
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 空 key 与今天一致：成功后清掉槽位。
func TestLLMProviderRepo_UpsertFromSync_GivenEmptyKey_ThenClearsSlot(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	kc := keychain.NewMemory()
	slot := keychain.LLMProviderAPIKeyAccount("pk-1")
	require.NoError(t, kc.Set(slot, "sk-old"))
	repo := llm_provider_repo.NewLLMProviderWithKeychain(kc)

	mock.ExpectBegin()
	mock.ExpectQuery("SELECT \\* FROM `llm_providers` WHERE provider_key = \\?").
		WithArgs("pk-1", 1).WillReturnRows(existingProviderRow("pk-1"))
	mock.ExpectExec("UPDATE `llm_providers` SET").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("UPDATE `llm_provider_models` SET `status`=\\?").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectCommit()

	require.NoError(t, repo.UpsertFromSync(ctx, &llm_provider_entity.LLMProvider{
		ProviderKey: "pk-1", Type: "anthropic", Name: "new", Status: consts.ACTIVE,
	}, nil, "any", "[]"))
	_, err := kc.Get(slot)
	assert.ErrorIs(t, err, keychain.ErrNotFound)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// Given 钥匙串锁着, When 只要供应商的名字, Then 照样读得出:这条查询不取 key,也不逐家去问钥匙串。
func TestLLMProviderRepo_ListNamesNeverAsksTheKeychain(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	repo := llm_provider_repo.NewLLMProviderWithKeychain(brokenKeychain{})
	mock.ExpectQuery("^SELECT `llm_providers`.`id`,`llm_providers`.`provider_key`,`llm_providers`.`name` FROM `llm_providers` WHERE status = \\? ORDER BY id ASC$").
		WithArgs(consts.ACTIVE).
		WillReturnRows(sqlmock.NewRows([]string{"id", "provider_key", "name"}).AddRow(3, "relay", "示例中转").AddRow(5, "ds", "DeepSeek"))

	got, err := repo.ListNames(ctx)
	require.NoError(t, err)
	assert.Equal(t, []llm_provider_repo.ProviderName{{ID: 3, ProviderKey: "relay", Name: "示例中转"}, {ID: 5, ProviderKey: "ds", Name: "DeepSeek"}}, got)

	mock.ExpectQuery("llm_providers").WillReturnError(errors.New("database is locked"))
	_, err = repo.ListNames(ctx)
	require.ErrorContains(t, err, "database is locked")
	assert.NoError(t, mock.ExpectationsWereMet())
}
