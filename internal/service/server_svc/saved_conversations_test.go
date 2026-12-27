package server_svc_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/server_state_entity"
	"github.com/agentre-hub/agentre/internal/service/server_svc"
	"github.com/agentre-hub/agentre/internal/service/sync_svc"
)

// lookupServer 按 saved 应答 /v1/agent-sessions/lookup，记下每一次请求带的会话。
type lookupServer struct {
	*httptest.Server
	saved    map[string]bool
	requests [][]string
	status   int
}

func newLookupServer(t *testing.T, saved ...string) *lookupServer {
	t.Helper()
	s := &lookupServer{saved: map[string]bool{}, status: http.StatusOK}
	for _, id := range saved {
		s.saved[id] = true
	}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPost+" /v1/agent-sessions/lookup", r.Method+" "+r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		raw, _ := io.ReadAll(r.Body)
		var body struct {
			ConversationIDs []string `json:"conversation_ids"`
		}
		assert.NoError(t, json.Unmarshal(raw, &body))
		s.requests = append(s.requests, body.ConversationIDs)
		if s.status != http.StatusOK {
			w.WriteHeader(s.status)
			_, _ = w.Write([]byte(`{"code":10001,"msg":"no"}`))
			return
		}
		items := []map[string]any{}
		for _, id := range body.ConversationIDs {
			if s.saved[id] {
				items = append(items, map[string]any{"conversation_id": id, "title": "标题", "last_message_at": 1})
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"items": items}})
	}))
	t.Cleanup(s.Close)
	return s
}

func convID(n int) string { return fmt.Sprintf("0194f3a2-7b1c-7d2e-8f30-%012d", n) }

func savedLookup(t *testing.T, url string, state *server_state_entity.ServerState) sync_svc.SavedConversationLookup {
	t.Helper()
	svc, repo, _ := setupServerSvc(t, url)
	repo.EXPECT().Get(gomock.Any()).Return(state, nil).AnyTimes()
	lookup, ok := svc.(sync_svc.SavedConversationLookup)
	require.True(t, ok, "同步引擎从出入口上取这个能力")
	return lookup
}

// 只有账号里保存着的会话在结果里；重复的只问一次。
func TestSavedConversations_GivenAMix_ThenOnlySavedOnesAreReported(t *testing.T) {
	srv := newLookupServer(t, convID(1), convID(3))
	lookup := savedLookup(t, srv.URL, loggedInState(srv.URL))

	got, err := lookup.SavedConversations(context.Background(), []string{convID(1), convID(2), convID(1), convID(3)})

	require.NoError(t, err)
	assert.Equal(t, map[string]bool{convID(1): true, convID(3): true}, got)
	assert.Equal(t, [][]string{{convID(1), convID(2), convID(3)}}, srv.requests)
}

// 一次请求最多 500 条，超出的分批问。
func TestSavedConversations_GivenMoreThanOneBatch_ThenEveryIDIsAsked(t *testing.T) {
	srv := newLookupServer(t, convID(0), convID(500))
	lookup := savedLookup(t, srv.URL, loggedInState(srv.URL))
	ids := make([]string, 501)
	for i := range ids {
		ids[i] = convID(i)
	}

	got, err := lookup.SavedConversations(context.Background(), ids)

	require.NoError(t, err)
	assert.Equal(t, map[string]bool{convID(0): true, convID(500): true}, got)
	require.Len(t, srv.requests, 2)
	assert.Len(t, srv.requests[0], 500)
	assert.Equal(t, []string{convID(500)}, srv.requests[1])
}

// server 逐条校验 uuid，一条不合法会让整批被拒；这样的标识不可能存在账号里，不去问。
func TestSavedConversations_GivenNothingAskable_ThenNoRequestIsMade(t *testing.T) {
	srv := newLookupServer(t)
	lookup := savedLookup(t, srv.URL, loggedInState(srv.URL))

	got, err := lookup.SavedConversations(context.Background(), []string{"", "sess-12"})

	require.NoError(t, err)
	assert.Empty(t, got)
	assert.Empty(t, srv.requests)
}

// 问不到时交回错误，不能当成「都没保存」。
func TestSavedConversations_GivenAFailure_ThenItIsAnError(t *testing.T) {
	srv := newLookupServer(t, convID(1))
	srv.status = http.StatusBadRequest
	_, err := savedLookup(t, srv.URL, loggedInState(srv.URL)).SavedConversations(context.Background(), []string{convID(1)})
	require.Error(t, err)

	loggedOut := savedLookup(t, srv.URL, &server_state_entity.ServerState{ID: 1})
	_, err = loggedOut.SavedConversations(context.Background(), []string{convID(1)})
	assert.ErrorIs(t, err, server_svc.ErrNotLoggedIn)
	assert.Len(t, srv.requests, 1, "未登录不发请求")
}
