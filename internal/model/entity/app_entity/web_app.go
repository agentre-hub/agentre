// Package app_entity 维护网页应用（同步）、本机程序应用（仅本机）以及应用/插件与会话的关联记录。
package app_entity

import (
	"errors"
	"strings"

	"github.com/cago-frame/cago/pkg/consts"

	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// MaxWebAppHTMLBytes 是单个网页应用 HTML 的大小上限（1 MiB）。
const MaxWebAppHTMLBytes = syncwire.MaxWebAppHTMLBytes

var (
	ErrInvalidName           = errors.New("app: name is required")
	ErrHTMLTooLarge          = errors.New("web app: html exceeds 1 MiB limit")
	ErrInvalidAppID          = errors.New("device app: app_id is required")
	ErrInvalidKind           = errors.New("device app: invalid kind")
	ErrSecretInConfig        = errors.New("device app: secret config key cannot be persisted in config")
	ErrInvalidJSON           = errors.New("device app: invalid json field")
	ErrInvalidConversationID = errors.New("app session: conversation_id is required")
	ErrInvalidSubject        = errors.New("app session: invalid subject")
	ErrInvalidSessionKind    = errors.New("app session: invalid kind")
)

// WebApp 用户保存的单文件网页应用，随账号同步。
type WebApp struct {
	ID                       int64  `gorm:"column:id;primaryKey;autoIncrement"`
	Name                     string `gorm:"column:name;type:text;not null"`
	Icon                     string `gorm:"column:icon;type:text;not null;default:''"`
	HTML                     string `gorm:"column:html;type:text;not null;default:''"`
	OriginConversationID     string `gorm:"column:origin_conversation_id;type:text;not null;default:''"`
	Status                   int    `gorm:"column:status;type:int;not null;default:1"`
	Createtime               int64  `gorm:"column:createtime;type:bigint;not null;default:0"`
	Updatetime               int64  `gorm:"column:updatetime;type:bigint;not null;default:0"`
	syncmeta_entity.SyncMeta `gorm:"embedded"`
}

func (*WebApp) TableName() string { return "web_apps" }

func (w *WebApp) IsActive() bool { return w != nil && w.Status == consts.ACTIVE }

// Check 校验网页应用名称与 HTML 体积上限。
func (w *WebApp) Check() error {
	if w == nil || strings.TrimSpace(w.Name) == "" {
		return ErrInvalidName
	}
	if len(w.HTML) > MaxWebAppHTMLBytes {
		return ErrHTMLTooLarge
	}
	return nil
}
