package extidentity

import (
	"encoding/base64"
	"strings"
	"sync"
	"testing"
)

func TestIssuer_IssueVerifyReplaceRevoke(t *testing.T) {
	issuer := NewIssuer()
	appSub := Subject{Kind: KindApp, ID: "app-1"}

	// 签发 256-bit 带 agx_ 前缀的随机令牌，且能校验回原主体。
	tok1, err := issuer.Issue(appSub)
	if err != nil {
		t.Fatalf("Issue(app-1) unexpected error: %v", err)
	}
	if !strings.HasPrefix(tok1, TokenPrefix) {
		t.Fatalf("token prefix = %q, want %q", tok1, TokenPrefix)
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(tok1, TokenPrefix))
	if err != nil {
		t.Fatalf("token payload is not base64url: %v", err)
	}
	if len(raw) != 32 {
		t.Fatalf("token entropy = %d bytes, want 32 (256 bits)", len(raw))
	}

	got, ok := issuer.Verify(tok1)
	if !ok || got != appSub {
		t.Fatalf("Verify(tok1) = (%+v, %v), want (%+v, true)", got, ok, appSub)
	}

	// 同主体再次签发会替换旧令牌，旧令牌立即失效。
	tok2, err := issuer.Issue(appSub)
	if err != nil {
		t.Fatalf("second Issue(app-1) unexpected error: %v", err)
	}
	if tok2 == tok1 {
		t.Fatalf("re-issued token must be distinct from previous token")
	}
	if _, ok := issuer.Verify(tok1); ok {
		t.Fatalf("old token must be invalid after re-issue")
	}
	if got, ok := issuer.Verify(tok2); !ok || got != appSub {
		t.Fatalf("Verify(tok2) = (%+v, %v), want (%+v, true)", got, ok, appSub)
	}

	// 不同主体（同 ID 但不同 Kind）互不覆盖。
	pluginSub := Subject{Kind: KindPlugin, ID: "app-1"}
	ptok, err := issuer.Issue(pluginSub)
	if err != nil {
		t.Fatalf("Issue(plugin) unexpected error: %v", err)
	}
	if got, ok := issuer.Verify(tok2); !ok || got != appSub {
		t.Fatalf("app token affected by plugin issue: (%+v, %v)", got, ok)
	}
	if got, ok := issuer.Verify(ptok); !ok || got != pluginSub {
		t.Fatalf("Verify(ptok) = (%+v, %v), want (%+v, true)", got, ok, pluginSub)
	}

	// 收回后立即失效，不影响其他主体。
	issuer.Revoke(appSub)
	if _, ok := issuer.Verify(tok2); ok {
		t.Fatalf("revoked token must fail verification")
	}
	if got, ok := issuer.Verify(ptok); !ok || got != pluginSub {
		t.Fatalf("unrelated plugin token affected by app revoke: (%+v, %v)", got, ok)
	}
}

func TestIssuer_InvalidInputs(t *testing.T) {
	issuer := NewIssuer()

	for _, bad := range []Subject{
		{},
		{Kind: KindApp, ID: ""},
		{Kind: KindPlugin, ID: ""},
		{Kind: SubjectKind("user"), ID: "u1"},
	} {
		if _, err := issuer.Issue(bad); err == nil {
			t.Fatalf("Issue(%+v) expected error, got nil", bad)
		}
	}

	for _, badTok := range []string{"", "not-prefixed", "agx_", "agx_unknown"} {
		if _, ok := issuer.Verify(badTok); ok {
			t.Fatalf("Verify(%q) expected false, got true", badTok)
		}
	}
}

func TestIssuer_ConcurrentSafety(t *testing.T) {
	issuer := NewIssuer()
	sub := Subject{Kind: KindPlugin, ID: "p-concurrent"}

	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 50 {
				tok, err := issuer.Issue(sub)
				if err != nil {
					t.Errorf("Issue error: %v", err)
					return
				}
				issuer.Verify(tok)
				issuer.Revoke(sub)
			}
		}()
	}
	wg.Wait()
}
