package hermes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"

	"github.com/gorilla/websocket"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/hermes/hermesgateway"
)

// The transport handshake lives in the side-effect-free hermesgateway package
// so a host that must not register this runtime can still probe a serve. The
// sentinels are the same values, so errors.Is matches across both packages.
var (
	ErrGatewayUnreachable  = hermesgateway.ErrGatewayUnreachable
	ErrGatewayUnauthorized = hermesgateway.ErrGatewayUnauthorized
	ErrGatewayProtocol     = hermesgateway.ErrGatewayProtocol
	ErrGatewayClosed       = hermesgateway.ErrGatewayClosed
	ErrGatewayLost         = hermesgateway.ErrGatewayLost
)

// Session is the gateway connection of one Run. Production is *gatewaySession; tests
// inject a fake through SessionFactory. The Runtime owns the Session for one Run and
// closes it when that turn, and those Hermes opened behind it, have ended.
type Session interface {
	// Create opens a fresh gateway session and returns (liveSID, storedKey).
	Create(ctx context.Context, cwd string) (liveSID, storedKey string, err error)
	// Resume reopens a stored session and returns its live runtime id and whether a
	// turn is running in it.
	Resume(ctx context.Context, storedKey string) (liveSID string, busy bool, err error)
	// Usage snapshots the gateway's cumulative session usage (pre-submit baseline).
	Usage(ctx context.Context, liveSID string) (*usagePayload, error)
	// Submit starts a turn; it returns once the gateway accepted it. queued means
	// another turn has to end first.
	Submit(ctx context.Context, liveSID, text string) (queued bool, err error)
	// UserTexts returns what the session's user rows say, by row id.
	UserTexts(ctx context.Context, liveSID string) (map[int64]string, error)
	// AttachImage uploads an image for the session's next prompt and returns the
	// path Hermes keeps it under.
	AttachImage(ctx context.Context, liveSID string, image promptImage) (path string, err error)
	// DetachImage takes an uploaded image back.
	DetachImage(ctx context.Context, liveSID, path string) error
	// Steer offers text to the running turn and reports whether Hermes took it. An
	// *unansweredError means it went out and Hermes may have taken it.
	Steer(ctx context.Context, liveSID, text string) (queued bool, err error)
	// Interrupt asks the gateway to stop the in-flight turn (idempotent).
	Interrupt(ctx context.Context, liveSID string) error
	// Events streams decoded event frames; it closes when the connection ends.
	Events() <-chan Event
	// Err reports the terminal read/connection error after Events closes.
	Err() error
	// RespondServerRequest answers a server->client request (delivered on Events
	// as EventServerRequest) with result under its id; each id is answered once.
	RespondServerRequest(id string, result any) error
	// RejectServerRequest answers a server->client request with an error: the
	// host cannot answer it and Hermes withdraws it.
	RejectServerRequest(id string) error
	// Close tears the connection down.
	Close(ctx context.Context) error
}

// SessionFactory dials and readies a gateway connection.
type SessionFactory func(ctx context.Context, req sessionSpec) (Session, error)

// sessionSpec is the launch input the Runtime hands the factory. It is a small
// value (not agentruntime.RunRequest) so the factory has no reverse dependency
// on the run loop.
type sessionSpec struct {
	// URL is the canonical `http(s)://host:port` of the running `hermes serve`.
	URL string
	// AuthProvider is the persisted provider hint for a gated serve (may be empty).
	AuthProvider string
	// Credentials supplies the bearer token for a gated serve. nil means the dial
	// only supports the loopback `?token=` path.
	Credentials CredentialSource
}

// webSocketDialer is the injectable dial seam (gorilla's *websocket.Dialer in
// production, a scripted fake in tests).
type webSocketDialer = hermesgateway.WebSocketDialer

const gatewayEventsBuffer = 64

// gatewaySession owns one WebSocket connection to a `hermes serve` and speaks
// newline-delimited JSON-RPC 2.0 over it. The codec (rpcConn) is transport
// agnostic; this type only moves bytes and classifies transport errors.
type gatewaySession struct {
	conn  *websocket.Conn
	codec *rpcConn

	closeOnce sync.Once
	done      chan struct{}
}

// defaultSessionFactory dials a gateway connection, waits for gateway.ready and
// declares that this connection answers server->client requests.
func defaultSessionFactory(ctx context.Context, spec sessionSpec) (Session, error) {
	sess, err := dialGatewayWithAuth(ctx, spec.URL, spec.AuthProvider, spec.Credentials, nil, nil)
	if err != nil {
		return nil, err
	}
	if err := sess.WaitReady(ctx); err != nil {
		_ = sess.Close(context.Background())
		return nil, err
	}
	if err := sess.declareServerRequests(ctx); err != nil {
		_ = sess.Close(context.Background())
		return nil, err
	}
	return sess, nil
}

// declareServerRequests sends client.capabilities once per connection. Hermes
// sends approval / clarify / ... requests only to a connection that did; without
// it every such request is treated as unanswerable.
func (s *gatewaySession) declareServerRequests(ctx context.Context) error {
	if _, err := s.codec.call(ctx, "client.capabilities", map[string]any{"server_requests": true}); err != nil {
		return fmt.Errorf("hermes gateway: client.capabilities: %w", err)
	}
	return nil
}

// dialGatewayWithAuth dials a `hermes serve` (see hermesgateway.Dial) and wraps
// the upgraded connection in the JSON-RPC session. The returned session is
// connected but not necessarily ready; callers wait on WaitReady.
func dialGatewayWithAuth(ctx context.Context, baseURL, provider string, creds CredentialSource, dialer webSocketDialer, client *http.Client) (*gatewaySession, error) {
	conn, err := hermesgateway.Dial(ctx, hermesgateway.DialRequest{
		URL: baseURL, AuthProvider: provider, Credentials: creds, Dialer: dialer, HTTPClient: client,
	})
	if err != nil {
		return nil, err
	}
	s := &gatewaySession{
		conn: conn,
		done: make(chan struct{}),
	}
	s.codec = newRPCConn(func(line []byte) error {
		return conn.WriteMessage(websocket.TextMessage, line)
	})
	go s.readLoop()
	return s, nil
}

// fetchSessionToken reads the loopback session token; see
// hermesgateway.FetchSessionToken.
func fetchSessionToken(ctx context.Context, baseURL string, client *http.Client) (string, error) {
	return hermesgateway.FetchSessionToken(ctx, baseURL, client)
}

// readLoop pumps WebSocket messages into the codec. A single message may carry
// several newline-delimited JSON frames, so each message is split by newline.
func (s *gatewaySession) readLoop() {
	defer close(s.done)
	for {
		_, message, err := s.conn.ReadMessage()
		if err != nil {
			s.codec.failConnection(s.classifyReadError(err))
			return
		}
		for _, line := range strings.Split(string(message), "\n") {
			if err := s.codec.handleLine([]byte(line)); err != nil {
				s.codec.failConnection(err)
				return
			}
		}
	}
}

// classifyReadError distinguishes an explicit Close (the turn is over) from a
// clean server close and an abnormal connection loss.
func (s *gatewaySession) classifyReadError(err error) error {
	if s.codec.isClosed() {
		return errSessionClosed
	}
	return classifyReadError(err)
}

func classifyReadError(err error) error { return hermesgateway.ClassifyReadError(err) }

func (s *gatewaySession) WaitReady(ctx context.Context) error { return s.codec.WaitReady(ctx) }
func (s *gatewaySession) Events() <-chan Event                { return s.codec.Events() }
func (s *gatewaySession) Err() error                          { return s.codec.Err() }

func (s *gatewaySession) RespondServerRequest(id string, result any) error {
	return s.codec.RespondServerRequest(id, result)
}

func (s *gatewaySession) RejectServerRequest(id string) error {
	return s.codec.RejectServerRequest(id)
}

// Close signals the close first, then tears the socket down. Order matters: a
// racing write must observe "closed" (see errSessionClosed), never a raw socket
// error that callers would have to match by string.
func (s *gatewaySession) Close(ctx context.Context) error {
	s.closeOnce.Do(func() {
		s.codec.signalClose()
		_ = s.conn.Close()
	})
	select {
	case <-s.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *gatewaySession) Create(ctx context.Context, cwd string) (string, string, error) {
	params := map[string]any{"cols": 80}
	if strings.TrimSpace(cwd) != "" {
		params["cwd"] = cwd
	}
	result, err := s.codec.call(ctx, "session.create", params)
	if err != nil {
		return "", "", err
	}
	var r struct {
		SessionID       string `json:"session_id"`
		StoredSessionID string `json:"stored_session_id"`
	}
	if err := json.Unmarshal(result, &r); err != nil {
		return "", "", fmt.Errorf("hermes gateway: decode session.create: %w", err)
	}
	if strings.TrimSpace(r.SessionID) == "" {
		return "", "", errors.New("hermes gateway: session.create returned no session_id")
	}
	stored := strings.TrimSpace(r.StoredSessionID)
	if stored == "" {
		stored = strings.TrimSpace(r.SessionID)
	}
	return strings.TrimSpace(r.SessionID), stored, nil
}

func (s *gatewaySession) Resume(ctx context.Context, storedKey string) (string, bool, error) {
	result, err := s.codec.call(ctx, "session.resume", map[string]any{"session_id": strings.TrimSpace(storedKey)})
	if err != nil {
		return "", false, err
	}
	var r struct {
		SessionID string `json:"session_id"`
		Running   bool   `json:"running"`
	}
	if err := json.Unmarshal(result, &r); err != nil {
		return "", false, fmt.Errorf("hermes gateway: decode session.resume: %w", err)
	}
	if strings.TrimSpace(r.SessionID) == "" {
		return "", false, errors.New("hermes gateway: session.resume returned no session_id")
	}
	return strings.TrimSpace(r.SessionID), r.Running, nil
}

func (s *gatewaySession) UserTexts(ctx context.Context, liveSID string) (map[int64]string, error) {
	result, err := s.codec.call(ctx, "session.history", map[string]any{"session_id": liveSID})
	if err != nil {
		return nil, err
	}
	var r struct {
		Messages []struct {
			Role  string `json:"role"`
			RowID int64  `json:"row_id"`
			Text  string `json:"text"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(result, &r); err != nil {
		return nil, fmt.Errorf("hermes gateway: decode session.history: %w", err)
	}
	texts := map[int64]string{}
	for _, m := range r.Messages {
		if m.Role == "user" {
			texts[m.RowID] = strings.TrimSpace(m.Text)
		}
	}
	return texts, nil
}

func (s *gatewaySession) Usage(ctx context.Context, liveSID string) (*usagePayload, error) {
	result, err := s.codec.call(ctx, "session.usage", map[string]any{"session_id": liveSID})
	if err != nil {
		return nil, err
	}
	var u usagePayload
	if err := json.Unmarshal(result, &u); err != nil {
		return nil, err
	}
	return counters(u), nil
}

func (s *gatewaySession) Submit(ctx context.Context, liveSID, text string) (bool, error) {
	// Without queued, Hermes by default turns a prompt that finds a turn running
	// into a correction of that turn: it would never get a turn, or an end, of its own.
	result, err := s.codec.call(ctx, "prompt.submit", map[string]any{"session_id": liveSID, "text": text, "queued": true})
	if err != nil {
		return false, err
	}
	var r struct {
		Status string `json:"status"`
	}
	// An answer we cannot read still means the prompt was accepted.
	_ = json.Unmarshal(result, &r)
	return r.Status == "queued", nil
}

func (s *gatewaySession) Interrupt(ctx context.Context, liveSID string) error {
	_, err := s.codec.call(ctx, "session.interrupt", map[string]any{"session_id": liveSID})
	return err
}

func (s *gatewaySession) AttachImage(ctx context.Context, liveSID string, image promptImage) (string, error) {
	result, err := s.codec.call(ctx, "image.attach_bytes", map[string]any{
		"session_id": liveSID, "content_base64": image.content, "filename": image.filename,
	})
	if err != nil {
		return "", err
	}
	var r struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal(result, &r); err != nil {
		return "", fmt.Errorf("hermes gateway: decode image.attach_bytes: %w", err)
	}
	return r.Path, nil
}

func (s *gatewaySession) DetachImage(ctx context.Context, liveSID, path string) error {
	_, err := s.codec.call(ctx, "image.detach", map[string]any{"session_id": liveSID, "path": path})
	return err
}

func (s *gatewaySession) Steer(ctx context.Context, liveSID, text string) (bool, error) {
	result, err := s.codec.call(ctx, "session.steer", map[string]any{"session_id": liveSID, "text": text})
	if err != nil {
		return false, err
	}
	var r struct {
		Status string `json:"status"`
	}
	if err := json.Unmarshal(result, &r); err != nil {
		return false, &unansweredError{err: fmt.Errorf("hermes gateway: decode session.steer: %w", err)}
	}
	return r.Status == "queued", nil
}
