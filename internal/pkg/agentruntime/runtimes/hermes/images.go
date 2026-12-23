package hermes

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	cagoblocks "github.com/cago-frame/agents/agent/blocks"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"
)

// promptImage is one image of a prompt, ready for image.attach_bytes.
type promptImage struct {
	filename string
	content  string // base64
}

// promptImages collects the images of a prompt. An image without bytes is an
// error: the prompt never goes out without it.
func promptImages(blocks []cagoblocks.ContentBlock) ([]promptImage, error) {
	var images []promptImage
	for _, b := range blocks {
		var img cagoblocks.ImageBlock
		switch v := b.(type) {
		case cagoblocks.ImageBlock:
			img = v
		case *cagoblocks.ImageBlock:
			if v == nil {
				continue
			}
			img = *v
		default:
			continue
		}
		n := len(images) + 1
		if len(img.Source.Inline) == 0 {
			return nil, fmt.Errorf("hermes runtime: image %d has no inline data", n)
		}
		images = append(images, promptImage{
			filename: fmt.Sprintf("image-%d%s", n, imageExt(img.MediaType)),
			content:  base64.StdEncoding.EncodeToString(img.Source.Inline),
		})
	}
	return images, nil
}

// imageExt is the extension Hermes stores the image under. Unknown types get
// none, and Hermes looks at the bytes instead.
func imageExt(mediaType string) string {
	switch strings.ToLower(strings.TrimSpace(mediaType)) {
	case "image/png":
		return ".png"
	case "image/jpeg", "image/jpg":
		return ".jpg"
	case "image/webp":
		return ".webp"
	case "image/gif":
		return ".gif"
	default:
		return ""
	}
}

// stagedImages are attachments the Hermes session holds for its next
// prompt.submit, whichever prompt that turns out to be.
type stagedImages struct {
	sess    Session
	liveSID string
	// uploaded closes once no upload is in flight; paths and err are final then.
	uploaded chan struct{}
	paths    []string
	err      error
}

// stageImages attaches every image and stops at the first failure. When ctx ends
// it returns at once, while discard still learns where an unanswered upload went.
func stageImages(ctx context.Context, sess Session, liveSID string, images []promptImage) (*stagedImages, error) {
	s := &stagedImages{sess: sess, liveSID: liveSID, uploaded: make(chan struct{})}
	go func() {
		defer close(s.uploaded)
		for i, img := range images {
			if s.err = ctx.Err(); s.err != nil {
				return
			}
			path, err := sess.AttachImage(context.WithoutCancel(ctx), liveSID, img)
			if err != nil {
				s.err = fmt.Errorf("hermes runtime: attach image %d of %d: %w", i+1, len(images), err)
				return
			}
			s.paths = append(s.paths, path)
		}
	}()
	select {
	case <-s.uploaded:
		return s, s.err
	case <-ctx.Done():
		return s, ctx.Err()
	}
}

// discard takes back what was attached for a prompt that did not go out. Hermes
// can only drop an attachment by the path it answered the upload with, so one
// whose answer was lost with the connection stays.
func (s *stagedImages) discard(ctx context.Context) {
	<-s.uploaded
	for _, path := range s.paths {
		if err := s.sess.DetachImage(context.WithoutCancel(ctx), s.liveSID, path); err != nil && !errors.Is(err, errSessionClosed) {
			logger.Ctx(ctx).Warn("hermes.Runtime: detach image failed", zap.String("liveSessionID", s.liveSID), zap.Error(err))
		}
	}
}
