package extidentity

import (
	"errors"
	"sync"
	"testing"
	"time"
)

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock() *fakeClock {
	return &fakeClock{now: time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

func TestBindings_HappyPathAndSingleUse(t *testing.T) {
	clk := newFakeClock()
	b := NewBindings(clk.Now)

	ch, err := b.BindStart("plug-1")
	if err != nil {
		t.Fatalf("BindStart failed: %v", err)
	}
	if len(ch.Code) != 6 {
		t.Fatalf("code length = %d, want 6", len(ch.Code))
	}
	for _, r := range ch.Code {
		if r < '0' || r > '9' {
			t.Fatalf("code %q contains non-digit", ch.Code)
		}
	}
	wantExp := clk.Now().Add(BindCodeTTL).UnixMilli()
	if ch.ExpiresAt != wantExp {
		t.Fatalf("ExpiresAt = %d, want %d", ch.ExpiresAt, wantExp)
	}

	if st := b.Status("plug-1", ch.Code); st.State != BindStateWaiting {
		t.Fatalf("initial status = %+v, want waiting", st)
	}

	// 机器人提交验证码 → claimed。
	if err := b.Redeem("plug-1", ch.Code, "tg:1001", "Bob"); err != nil {
		t.Fatalf("Redeem failed: %v", err)
	}
	st := b.Status("plug-1", ch.Code)
	if st.State != BindStateClaimed || st.ExternalID != "tg:1001" || st.Name != "Bob" {
		t.Fatalf("claimed status = %+v", st)
	}

	// 一次性：同一验证码不能再次 Redeem。
	if err := b.Redeem("plug-1", ch.Code, "tg:2002", "Eve"); !errors.Is(err, ErrCodeExpired) {
		t.Fatalf("second Redeem = %v, want ErrCodeExpired", err)
	}

	// 用户确认 → confirmed，返回待持久化的 Person。
	clk.Advance(time.Minute)
	person, err := b.Confirm("plug-1", ch.Code)
	if err != nil {
		t.Fatalf("Confirm failed: %v", err)
	}
	if person.ExternalID != "tg:1001" || person.Name != "Bob" || person.BoundAt != clk.Now().UnixMilli() {
		t.Fatalf("confirmed person = %+v", person)
	}
	if st := b.Status("plug-1", ch.Code); st.State != BindStateConfirmed {
		t.Fatalf("confirmed status = %+v, want confirmed", st)
	}

	// 确认后不能重复 Confirm。
	if _, err := b.Confirm("plug-1", ch.Code); !errors.Is(err, ErrCodeExpired) {
		t.Fatalf("second Confirm = %v, want ErrCodeExpired", err)
	}
}

func TestBindings_FiveWrongAttemptsInvalidate(t *testing.T) {
	clk := newFakeClock()
	b := NewBindings(clk.Now)

	ch, err := b.BindStart("plug-1")
	if err != nil {
		t.Fatalf("BindStart failed: %v", err)
	}
	wrong := "000000"
	if ch.Code == wrong {
		wrong = "111111"
	}

	// 连续输错 5 次，每次返回 ErrCodeInvalid，第 5 次后绑定码作废。
	for i := range BindMaxAttempts {
		err := b.Redeem("plug-1", wrong, "tg:1", "User")
		if !errors.Is(err, ErrCodeInvalid) || CodeOf(err) != "code_invalid" {
			t.Fatalf("attempt %d: err = %v, want ErrCodeInvalid", i+1, err)
		}
	}

	if st := b.Status("plug-1", ch.Code); st.State != BindStateExpired {
		t.Fatalf("status after 5 wrong attempts = %+v, want expired", st)
	}
	if err := b.Redeem("plug-1", ch.Code, "tg:1", "User"); !errors.Is(err, ErrCodeExpired) || CodeOf(err) != "code_expired" {
		t.Fatalf("Redeem with right code after 5 wrong = %v, want ErrCodeExpired", err)
	}

	// 边界：输错 4 次后第 5 次输对仍可成功兑换。
	ch2, err := b.BindStart("plug-1")
	if err != nil {
		t.Fatalf("BindStart 2 failed: %v", err)
	}
	wrong2 := "000000"
	if ch2.Code == wrong2 {
		wrong2 = "111111"
	}
	for i := range BindMaxAttempts - 1 {
		if err := b.Redeem("plug-1", wrong2, "tg:2", "User2"); !errors.Is(err, ErrCodeInvalid) {
			t.Fatalf("attempt %d: err = %v, want ErrCodeInvalid", i+1, err)
		}
	}
	if err := b.Redeem("plug-1", ch2.Code, "tg:2", "User2"); err != nil {
		t.Fatalf("Redeem with right code after 4 wrong attempts failed: %v", err)
	}
}

func TestBindings_ExpiryReplaceAndCancel(t *testing.T) {
	clk := newFakeClock()
	b := NewBindings(clk.Now)

	// 1. 超过 5 分钟过期。
	ch1, err := b.BindStart("plug-1")
	if err != nil {
		t.Fatalf("BindStart 1 failed: %v", err)
	}
	clk.Advance(BindCodeTTL)
	if st := b.Status("plug-1", ch1.Code); st.State != BindStateExpired {
		t.Fatalf("status at 5m = %+v, want expired", st)
	}
	if err := b.Redeem("plug-1", ch1.Code, "tg:1", "User"); !errors.Is(err, ErrCodeExpired) {
		t.Fatalf("Redeem expired = %v, want ErrCodeExpired", err)
	}

	// 2. 新一次 BindStart 立即覆盖旧码。
	ch2, err := b.BindStart("plug-1")
	if err != nil {
		t.Fatalf("BindStart 2 failed: %v", err)
	}
	ch3, err := b.BindStart("plug-1")
	if err != nil {
		t.Fatalf("BindStart 3 failed: %v", err)
	}
	if ch2.Code != ch3.Code {
		if st := b.Status("plug-1", ch2.Code); st.State != BindStateExpired {
			t.Fatalf("replaced code status = %+v, want expired", st)
		}
	}

	// 3. Cancel 使当前绑定码立即作废。
	if !b.Cancel("plug-1", ch3.Code) {
		t.Fatalf("Cancel active code returned false")
	}
	if st := b.Status("plug-1", ch3.Code); st.State != BindStateExpired {
		t.Fatalf("canceled code status = %+v, want expired", st)
	}
	if err := b.Redeem("plug-1", ch3.Code, "tg:1", "User"); !errors.Is(err, ErrCodeExpired) {
		t.Fatalf("Redeem canceled = %v, want ErrCodeExpired", err)
	}
}
