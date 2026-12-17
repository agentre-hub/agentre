package extidentity

import (
	"crypto/rand"
	"crypto/subtle"
	"fmt"
	"math/big"
	"sync"
	"time"
)

const (
	// BindCodeTTL 是 6 位绑定码的有效期。
	BindCodeTTL = 5 * time.Minute
	// BindMaxAttempts 是连续输错后作废绑定码的阈值。
	BindMaxAttempts = 5
)

// BindState 描述一次绑定流程的当前阶段。
type BindState string

const (
	BindStateWaiting   BindState = "waiting"
	BindStateClaimed   BindState = "claimed"
	BindStateConfirmed BindState = "confirmed"
	BindStateExpired   BindState = "expired"
)

// BindChallenge 是发起绑定后生成的一次性 6 位数字验证码与过期时间（unix 毫秒）。
type BindChallenge struct {
	Code      string
	ExpiresAt int64
}

// BindStatus 是绑定流程的状态快照。
type BindStatus struct {
	State      BindState
	ExternalID string
	Name       string
}

type bindEntry struct {
	code          string
	expiresAt     time.Time
	state         BindState
	wrongAttempts int
	externalID    string
	name          string
}

// Bindings 管理各插件的一次性 6 位绑定码状态机；确认后返回 Person 交由宿主持久化。
type Bindings struct {
	mu      sync.Mutex
	now     func() time.Time
	entries map[string]*bindEntry
}

// NewBindings 创建绑定码管理器；now 为 nil 时使用 time.Now。
func NewBindings(now func() time.Time) *Bindings {
	if now == nil {
		now = time.Now
	}
	return &Bindings{
		now:     now,
		entries: make(map[string]*bindEntry),
	}
}

// BindStart 为指定插件生成一个新的 6 位随机绑定码，覆盖该插件此前未完成的绑定码。
func (b *Bindings) BindStart(pluginSyncID string) (BindChallenge, error) {
	if pluginSyncID == "" {
		return BindChallenge{}, ErrNotAllowed
	}
	code, err := randomSixDigitCode()
	if err != nil {
		return BindChallenge{}, err
	}

	b.mu.Lock()
	expiresAt := b.now().Add(BindCodeTTL)
	b.entries[pluginSyncID] = &bindEntry{
		code:      code,
		expiresAt: expiresAt,
		state:     BindStateWaiting,
	}
	b.mu.Unlock()

	return BindChallenge{
		Code:      code,
		ExpiresAt: expiresAt.UnixMilli(),
	}, nil
}

// Redeem 由插件提交用户发来的验证码与外部账号信息。
// 验证码采用常量时间比对；连续输错 5 次后绑定码立即作废；兑换成功后进入 claimed 等待用户确认。
func (b *Bindings) Redeem(pluginSyncID, code, externalID, name string) error {
	if pluginSyncID == "" || externalID == "" {
		return ErrCodeInvalid
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	entry, ok := b.entries[pluginSyncID]
	if !ok {
		return ErrCodeInvalid
	}
	b.expireIfNeededLocked(entry)

	if entry.state != BindStateWaiting {
		return ErrCodeExpired
	}
	if subtle.ConstantTimeCompare([]byte(code), []byte(entry.code)) != 1 {
		entry.wrongAttempts++
		if entry.wrongAttempts >= BindMaxAttempts {
			entry.state = BindStateExpired
		}
		return ErrCodeInvalid
	}

	entry.state = BindStateClaimed
	entry.externalID = externalID
	entry.name = name
	return nil
}

// Status 查询指定插件与绑定码的当前状态；不匹配、被覆盖或已取消时返回 expired。
func (b *Bindings) Status(pluginSyncID, code string) BindStatus {
	b.mu.Lock()
	defer b.mu.Unlock()

	entry, ok := b.entries[pluginSyncID]
	if !ok || subtle.ConstantTimeCompare([]byte(code), []byte(entry.code)) != 1 {
		return BindStatus{State: BindStateExpired}
	}
	b.expireIfNeededLocked(entry)

	return BindStatus{
		State:      entry.state,
		ExternalID: entry.externalID,
		Name:       entry.name,
	}
}

// Confirm 由用户在界面点击「是我」后调用，将 claimed 状态转为 confirmed 并返回待持久化的 Person。
func (b *Bindings) Confirm(pluginSyncID, code string) (Person, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	entry, ok := b.entries[pluginSyncID]
	if !ok || subtle.ConstantTimeCompare([]byte(code), []byte(entry.code)) != 1 {
		return Person{}, ErrCodeExpired
	}
	b.expireIfNeededLocked(entry)

	switch entry.state {
	case BindStateClaimed:
		entry.state = BindStateConfirmed
		return Person{
			ExternalID: entry.externalID,
			Name:       entry.name,
			BoundAt:    b.now().UnixMilli(),
		}, nil
	case BindStateWaiting:
		return Person{}, ErrCodeInvalid
	default:
		return Person{}, ErrCodeExpired
	}
}

// Cancel 取消当前未确认的绑定流程，使其立即失效。
func (b *Bindings) Cancel(pluginSyncID, code string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()

	entry, ok := b.entries[pluginSyncID]
	if !ok || subtle.ConstantTimeCompare([]byte(code), []byte(entry.code)) != 1 {
		return false
	}
	if entry.state == BindStateConfirmed {
		return false
	}
	entry.state = BindStateExpired
	return true
}

func (b *Bindings) expireIfNeededLocked(entry *bindEntry) {
	if (entry.state == BindStateWaiting || entry.state == BindStateClaimed) && !b.now().Before(entry.expiresAt) {
		entry.state = BindStateExpired
	}
}

var sixDigitBound = big.NewInt(1_000_000)

func randomSixDigitCode() (string, error) {
	n, err := rand.Int(rand.Reader, sixDigitBound)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%06d", n.Int64()), nil
}
