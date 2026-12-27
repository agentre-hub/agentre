package handlers_test

import (
	"context"
	"testing"
	"time"

	"github.com/agentre-hub/agentre/internal/daemon/handlers"
	"github.com/agentre-hub/agentre/internal/daemon/handlers/mock_handlers"
	"github.com/agentre-hub/agentre/internal/pkg/pty"
	"github.com/agentre-hub/agentre/pkg/agentred/protocol"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

// TestTerminal_CloseAll_ClosesLiveHandlesAndClearsMap verifies that CloseAll
// terminates every live PTY and empties the registry. The daemon calls this
// when a desktop connection drops, so orphaned remote shells don't leak.
func TestTerminal_CloseAll_ClosesLiveHandlesAndClearsMap(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mbe := mock_handlers.NewMockPTYBackend(ctrl)
	mh1 := mock_handlers.NewMockPTYHandle(ctrl)
	mh2 := mock_handlers.NewMockPTYHandle(ctrl)
	for _, mh := range []*mock_handlers.MockPTYHandle{mh1, mh2} {
		mh.EXPECT().Data().AnyTimes().Return(make(chan []byte))
		mh.EXPECT().Exit().AnyTimes().Return(make(chan pty.ExitInfo))
		mh.EXPECT().Close().Return(nil)
	}
	gomock.InOrder(
		mbe.EXPECT().Open(gomock.Any(), gomock.Any()).Return(mh1, nil),
		mbe.EXPECT().Open(gomock.Any(), gomock.Any()).Return(mh2, nil),
	)

	h := handlers.NewTerminalHandlers(mbe, &recordingEmitter{})
	r1, _ := h.Open(context.Background(), protocol.TerminalOpenParams{Cols: 80, Rows: 24})
	r2, _ := h.Open(context.Background(), protocol.TerminalOpenParams{Cols: 80, Rows: 24})

	h.CloseAll()

	_, err := h.Write(context.Background(), protocol.TerminalWriteParams{TerminalID: r1.TerminalID})
	require.ErrorIs(t, err, handlers.ErrTerminalNotFound)
	_, err = h.Write(context.Background(), protocol.TerminalWriteParams{TerminalID: r2.TerminalID})
	require.ErrorIs(t, err, handlers.ErrTerminalNotFound)
}

// TestTerminal_EndAll_TellsThePeerAndStaysUsable: the connection outlives
// EndAll, so the peer has to see each exit and may open terminals again later.
func TestTerminal_EndAll_TellsThePeerAndStaysUsable(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	data, exit := make(chan []byte), make(chan pty.ExitInfo, 1)
	live := mock_handlers.NewMockPTYHandle(ctrl)
	live.EXPECT().Data().AnyTimes().Return(data)
	live.EXPECT().Exit().AnyTimes().Return(exit)
	live.EXPECT().Close().DoAndReturn(func() error {
		exit <- pty.ExitInfo{Code: -1, Reason: "killed"}
		close(data)
		return nil
	})
	next := mock_handlers.NewMockPTYHandle(ctrl)
	next.EXPECT().Data().AnyTimes().Return(make(chan []byte))
	next.EXPECT().Exit().AnyTimes().Return(make(chan pty.ExitInfo))

	opening := make(chan struct{})
	mbe := mock_handlers.NewMockPTYBackend(ctrl)
	gomock.InOrder(
		mbe.EXPECT().Open(gomock.Any(), gomock.Any()).Return(live, nil),
		mbe.EXPECT().Open(gomock.Any(), gomock.Any()).DoAndReturn(
			func(ctx context.Context, _ pty.Spec) (handlers.PTYHandle, error) {
				close(opening)
				<-ctx.Done()
				return nil, ctx.Err()
			}),
		mbe.EXPECT().Open(gomock.Any(), gomock.Any()).Return(next, nil),
	)

	rec := &recordingEmitter{}
	h := handlers.NewTerminalHandlers(mbe, rec)
	_, err := h.Open(t.Context(), protocol.TerminalOpenParams{TerminalID: "live", Cols: 80, Rows: 24})
	require.NoError(t, err)
	pending := make(chan error, 1)
	go func() {
		_, openErr := h.Open(t.Context(), protocol.TerminalOpenParams{TerminalID: "pending", Cols: 80, Rows: 24})
		pending <- openErr
	}()
	<-opening

	h.EndAll()

	select {
	case openErr := <-pending:
		require.ErrorIs(t, openErr, handlers.ErrTerminalOpenCanceled)
	case <-time.After(2 * time.Second):
		t.Fatal("a pending open survived EndAll")
	}
	require.Eventually(t, func() bool { return rec.len() == 1 }, 2*time.Second, 5*time.Millisecond)
	require.Equal(t, handlers.EventNameTerminalExit, rec.snapshot()[0].Name)
	require.Equal(t, "live", rec.snapshot()[0].Payload.(protocol.TerminalExitEvent).TerminalID)

	_, err = h.Open(t.Context(), protocol.TerminalOpenParams{TerminalID: "next", Cols: 80, Rows: 24})
	require.NoError(t, err)
}
