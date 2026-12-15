package review_svc

import (
	"context"
	"errors"
	"strings"

	"github.com/cago-frame/cago/pkg/i18n"

	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/service/attachment_svc"
	sharedreview "github.com/agentre-hub/agentre/pkg/syncwire/review"
)

// mapReviewError 把 pkg/syncwire/review 的结构化规则错误 1:1 映射为桌面端业务错误码。
func mapReviewError(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	var re *sharedreview.Error
	if !errors.As(err, &re) {
		return err
	}
	switch re.Code {
	case sharedreview.ErrNothingToReview.Code:
		return i18n.NewError(ctx, code.ReviewNothingToReview)
	case sharedreview.ErrNothingNew.Code:
		return i18n.NewError(ctx, code.ReviewNothingNew)
	case sharedreview.ErrNeedsReason.Code:
		return i18n.NewError(ctx, code.ReviewNeedsReason)
	case sharedreview.ErrTooMany.Code:
		return i18n.NewError(ctx, code.ReviewTooMany)
	case sharedreview.ErrTooLarge.Code:
		return i18n.NewError(ctx, code.ReviewTooLarge)
	case sharedreview.ErrNeedsContent.Code:
		return i18n.NewError(ctx, code.ReviewNeedsContent)
	case sharedreview.ErrNeedsFixer.Code:
		return i18n.NewError(ctx, code.ReviewNeedsFixer)
	case sharedreview.ErrMarksNotApproved.Code:
		return i18n.NewError(ctx, code.ReviewMarksNotApproved)
	case sharedreview.ErrStaleRound.Code:
		return i18n.NewError(ctx, code.ReviewStaleRound)
	case sharedreview.ErrNotOpen.Code:
		return i18n.NewError(ctx, code.ReviewNotOpen)
	case sharedreview.ErrNotReviewer.Code:
		return i18n.NewError(ctx, code.ReviewNotReviewer)
	case sharedreview.ErrHasVerdict.Code:
		return i18n.NewError(ctx, code.ReviewHasVerdict)
	case sharedreview.ErrLastReviewer.Code:
		return i18n.NewError(ctx, code.ReviewLastReviewer)
	case sharedreview.ErrNoCode.Code:
		return i18n.NewError(ctx, code.ReviewNoCode)
	case sharedreview.ErrNotApproved.Code:
		return i18n.NewError(ctx, code.ReviewNotApproved)
	case sharedreview.ErrSourceMoved.Code:
		return i18n.NewError(ctx, code.ReviewSourceMoved)
	case sharedreview.ErrWrongStatus.Code:
		return i18n.NewError(ctx, code.ReviewWrongStatus)
	case sharedreview.ErrAmbiguousID.Code:
		return i18n.NewError(ctx, code.ReviewAmbiguousID)
	case sharedreview.ErrNotFound.Code:
		return i18n.NewError(ctx, code.ReviewNotFound)
	case sharedreview.ErrInvalidInput.Code:
		return i18n.NewError(ctx, code.InvalidParameter)
	default:
		return i18n.NewError(ctx, code.InvalidParameter)
	}
}

func mapAttachmentError(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	switch {
	case errors.Is(err, attachment_svc.ErrTooLarge):
		return i18n.NewError(ctx, code.AttachmentTooLarge)
	case errors.Is(err, attachment_svc.ErrNotFound):
		return i18n.NewError(ctx, code.AttachmentNotFound)
	case errors.Is(err, attachment_svc.ErrAmbiguousID):
		return i18n.NewError(ctx, code.AttachmentAmbiguousID)
	case errors.Is(err, attachment_svc.ErrInvalidHash):
		return i18n.NewError(ctx, code.InvalidParameter)
	case errors.Is(err, attachment_svc.ErrNotText):
		return i18n.NewError(ctx, code.AttachmentNotText)
	case errors.Is(err, attachment_svc.ErrHashMismatch):
		return i18n.NewError(ctx, code.AttachmentHashMismatch)
	default:
		return err
	}
}

// hostErrDetail 把宿主 / 推送错误收成给用户看的原因（拒绝发起、请求重审时随错误返回）。
func hostErrDetail(err error) string {
	if err == nil {
		return ""
	}
	if reason, detail, ok := HostUnavailableReasonOf(err); ok {
		if d := strings.TrimSpace(detail); d != "" {
			return d
		}
		return string(reason)
	}
	return strings.TrimPrefix(err.Error(), "review_svc: ")
}
