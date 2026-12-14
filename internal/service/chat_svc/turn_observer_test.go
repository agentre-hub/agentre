package chat_svc

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	. "github.com/smartystreets/goconvey/convey"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo/mock_chat_repo"
)

func TestTurnEndedObserver(t *testing.T) {
	Convey("Given 已注册的轮次结束观察者", t, func() {
		sessions := mock_chat_repo.NewMockSessionRepo(gomock.NewController(t))
		prev := chat_repo.Session()
		chat_repo.RegisterSession(sessions)
		defer chat_repo.RegisterSession(prev)
		sessions.EXPECT().Find(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, id int64) (*chat_entity.Session, error) {
			return &chat_entity.Session{ID: id, ConversationID: "conv-101", AgentID: 7}, nil
		}).AnyTimes()
		gotCh := make(chan TurnEndedEvent, 2)
		unsub := AddTurnEndedObserver(func(_ context.Context, ev TurnEndedEvent) {
			gotCh <- ev
		})
		defer unsub()

		Convey("When 一轮结束时，Then 异步收到会话与收尾消息信息且不阻塞", func() {
			s := &chatSvc{}
			s.dispatchTurnEnded(101, &chat_entity.Message{ID: 555}, nil)
			select {
			case ev := <-gotCh:
				So(ev.SessionID, ShouldEqual, 101)
				So(ev.ConversationID, ShouldEqual, "conv-101")
				So(ev.AgentID, ShouldEqual, 7)
				So(ev.MessageID, ShouldEqual, 555)
				So(ev.StopErr, ShouldBeNil)
			case <-time.After(2 * time.Second):
				t.Fatal("timed out waiting for turn ended observer")
			}
		})

		Convey("When 某个观察者 panic 时，Then 不影响其他观察者也不导致崩溃", func() {
			panicUnsub := AddTurnEndedObserver(func(_ context.Context, _ TurnEndedEvent) {
				panic("observer boom")
			})
			defer panicUnsub()

			s := &chatSvc{}
			s.dispatchTurnEnded(102, &chat_entity.Message{ID: 666}, errors.New("aborted"))
			select {
			case ev := <-gotCh:
				So(ev.SessionID, ShouldEqual, 102)
				So(ev.MessageID, ShouldEqual, 666)
				So(ev.StopErr, ShouldNotBeNil)
			case <-time.After(2 * time.Second):
				t.Fatal("timed out waiting for non-panicking observer")
			}
		})

		Convey("When 自主续轮结束但用户的一轮还在跑时，Then 不通知：那一轮结束才算数", func() {
			s := &chatSvc{activeCancels: &sync.Map{}}
			s.activeCancels.Store(int64(103), &activeTurnControl{})
			s.dispatchAutonomousTurnEnded(103, &chat_entity.Message{ID: 777}, nil)
			s.activeCancels.Delete(int64(103))
			s.dispatchAutonomousTurnEnded(103, &chat_entity.Message{ID: 778}, nil)
			select {
			case ev := <-gotCh:
				So(ev.MessageID, ShouldEqual, 778)
			case <-time.After(2 * time.Second):
				t.Fatal("timed out waiting for the observer")
			}
		})
	})
}
