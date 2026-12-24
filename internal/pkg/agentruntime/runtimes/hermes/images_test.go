package hermes

import (
	"context"
	"testing"
	"time"

	cagoblocks "github.com/cago-frame/agents/agent/blocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
)

func gatewayRequest(g *fakeGateway, sessionID int64, text string, extra ...cagoblocks.ContentBlock) agentruntime.RunRequest {
	req := runRequest(sessionID)
	req.Backend.HermesURL = g.url
	req.UserText = text
	if len(extra) > 0 {
		req.UserBlocks = append([]cagoblocks.ContentBlock{&cagoblocks.TextBlock{Text: text}}, extra...)
	}
	return req
}

func inlineImage(mediaType, data string) cagoblocks.ContentBlock {
	return cagoblocks.ImageBlock{MediaType: mediaType, Source: cagoblocks.BlobSource{Inline: []byte(data)}}
}

func TestRun_ImagesAreAttachedBeforeThePrompt(t *testing.T) {
	g, rt := newFakeGateway(t), New()
	out, result, err := rt.Run(context.Background(), gatewayRequest(g, 41, "look",
		inlineImage("image/png", "png-bytes"), inlineImage("image/jpeg", "jpg-bytes")))
	require.NoError(t, err)

	got := g.Prompt(t)
	assert.Equal(t, "look", got.Text)
	assert.Equal(t, 2, got.Images)
	assert.Equal(t, []uploadedImage{{"image-1.png", "png-bytes"}, {"image-2.jpg", "jpg-bytes"}}, g.uploadedImages())
	g.Finish(t)
	collect(t, out)
	assert.NoError(t, result.StopErr)
	assert.Zero(t, g.called("image.detach"), "the prompt took them")
}

// A prompt that cannot go out with all of its images does not go out at all, and
// the images already uploaded do not ride along with the user's next prompt.
func TestRun_ImagesThatCannotBeSentFailTheTurn(t *testing.T) {
	cases := []struct {
		name    string
		arrange func(g *fakeGateway)
		second  cagoblocks.ContentBlock
		wantErr string
	}{
		{
			name:    "the gateway refuses the attachment",
			arrange: func(g *fakeGateway) { g.refuseCalls("image.attach_bytes", "image is too large") },
			second:  inlineImage("image/png", "two"), wantErr: "image is too large",
		},
		{
			name:    "the gateway refuses the prompt",
			arrange: func(g *fakeGateway) { g.refuseCalls("prompt.submit", "session is owned by another client") },
			second:  inlineImage("image/png", "two"), wantErr: "owned by another client",
		},
		{
			name:    "an image carries no bytes",
			arrange: func(*fakeGateway) {},
			second:  &cagoblocks.ImageBlock{Source: cagoblocks.BlobSource{URL: "https://example.com/a.png"}}, wantErr: "image 2",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			g, rt := newFakeGateway(t), New()
			tc.arrange(g)
			_, _, err := rt.Run(context.Background(), gatewayRequest(g, 42, "look", inlineImage("image/png", "one"), tc.second))
			require.ErrorContains(t, err, tc.wantErr)
			assert.Empty(t, g.prompts, "never sent as text alone")
			assert.Empty(t, g.stagedImages())
			g.refuseCalls("prompt.submit", "")

			out, _, err := rt.Run(context.Background(), gatewayRequest(g, 42, "next"))
			require.NoError(t, err)
			assert.Zero(t, g.Prompt(t).Images)
			g.Finish(t)
			collect(t, out)
		})
	}
}

// The second of two attachments is refused: the first one is already staged.
func TestRun_StagedImageIsTakenBackWhenALaterOneFails(t *testing.T) {
	g, rt := newFakeGateway(t), New()
	release := g.withholdReplies("image.attach_bytes")
	done := make(chan error, 1)
	go func() {
		_, _, err := rt.Run(context.Background(), gatewayRequest(g, 43, "look", inlineImage("image/png", "one"), inlineImage("image/png", "two")))
		done <- err
	}()
	waitFor(t, peerWait, func() bool { return len(g.stagedImages()) == 1 })
	g.refuseCalls("image.attach_bytes", "disk full")
	release()
	require.ErrorContains(t, <-done, "disk full")
	assert.Empty(t, g.stagedImages())
	assert.Empty(t, g.prompts)
}

// The user stops while an upload is unanswered: Run returns at once, and the
// image is taken back as soon as the gateway says where it put it.
func TestRun_StopDuringUploadTakesTheImageBack(t *testing.T) {
	g, rt := newFakeGateway(t), New()
	release := g.withholdReplies("image.attach_bytes")
	defer release()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, _, err := rt.Run(ctx, gatewayRequest(g, 44, "look", inlineImage("image/png", "one")))
		done <- err
	}()
	waitFor(t, peerWait, func() bool { return len(g.stagedImages()) == 1 })
	cancel()
	select {
	case err := <-done:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(peerWait):
		t.Fatal("stopping must not wait for the gateway")
	}
	release()
	waitFor(t, peerWait, func() bool { return len(g.stagedImages()) == 0 })
	assert.Empty(t, g.prompts)
}
