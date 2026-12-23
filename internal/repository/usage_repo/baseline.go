package usage_repo

import (
	"context"
	"errors"
	"time"

	"github.com/cago-frame/cago/database/db"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/agentre-hub/agentre/internal/model/entity/usage_entity"
	"github.com/agentre-hub/agentre/internal/pkg/usage"
)

//go:generate mockgen -source baseline.go -destination mock_usage_repo/mock_baseline.go

// BaselineRepo 是落库的 usage.Baselines(usage_baselines):累计计数的基线跨重启仍在。
type BaselineRepo interface {
	// Load 交回上次的值;false 表示这条计数还没有记过。
	Load(ctx context.Context, key usage.Series) (usage.Tokens, bool, error)
	Save(ctx context.Context, key usage.Series, total usage.Tokens) error
}

var _ usage.Baselines = BaselineRepo(nil)

var defaultBaseline BaselineRepo

func Baseline() BaselineRepo             { return defaultBaseline }
func RegisterBaseline(impl BaselineRepo) { defaultBaseline = impl }
func NewBaseline() BaselineRepo          { return &baselineRepo{} }

type baselineRepo struct{}

func (r *baselineRepo) Load(ctx context.Context, key usage.Series) (usage.Tokens, bool, error) {
	var row usage_entity.Baseline
	err := db.Ctx(ctx).Where("conversation_id = ? AND name = ?", key.Session, key.Name).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return usage.Tokens{}, false, nil
	}
	if err != nil {
		return usage.Tokens{}, false, err
	}
	return row.Tokens(), true, nil
}

func (r *baselineRepo) Save(ctx context.Context, key usage.Series, total usage.Tokens) error {
	row := &usage_entity.Baseline{ConversationID: key.Session, Name: key.Name, Updatetime: time.Now().UnixMilli()}
	row.SetTokens(total)
	return db.Ctx(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "conversation_id"}, {Name: "name"}},
		DoUpdates: clause.AssignmentColumns([]string{
			"input_tokens", "output_tokens", "cache_read_tokens", "cache_write_5m_tokens", "cache_write_1h_tokens", "updatetime",
		}),
	}).Create(row).Error
}
