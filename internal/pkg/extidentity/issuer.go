package extidentity

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"strings"
	"sync"
)

// TokenPrefix 标识专用身份令牌，便于网关与其他凭据区分。
const TokenPrefix = "agx_"

const tokenEntropyBytes = 32

// Issuer 负责在本机内存中签发、校验与收回专用身份令牌。
// 内存中仅保存令牌的 SHA-256 摘要，不保存明文。
type Issuer struct {
	mu        sync.RWMutex
	byHash    map[[32]byte]Subject
	bySubject map[Subject][32]byte
}

// NewIssuer 创建一个新的专用身份签发器。
func NewIssuer() *Issuer {
	return &Issuer{
		byHash:    make(map[[32]byte]Subject),
		bySubject: make(map[Subject][32]byte),
	}
}

// Issue 为指定主体签发一个 256-bit 随机令牌；同一主体再次签发会立即替换旧令牌。
func (i *Issuer) Issue(sub Subject) (string, error) {
	if !sub.Valid() {
		return "", ErrNotAllowed
	}

	var raw [tokenEntropyBytes]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	token := TokenPrefix + base64.RawURLEncoding.EncodeToString(raw[:])
	sum := sha256.Sum256([]byte(token))

	i.mu.Lock()
	if prev, ok := i.bySubject[sub]; ok {
		delete(i.byHash, prev)
	}
	i.byHash[sum] = sub
	i.bySubject[sub] = sum
	i.mu.Unlock()

	return token, nil
}

// Verify 校验令牌并返回对应主体；未签发、已替换或已收回的令牌返回 false。
func (i *Issuer) Verify(token string) (Subject, bool) {
	if !strings.HasPrefix(token, TokenPrefix) || len(token) <= len(TokenPrefix) {
		return Subject{}, false
	}
	sum := sha256.Sum256([]byte(token))

	i.mu.RLock()
	sub, ok := i.byHash[sum]
	i.mu.RUnlock()
	return sub, ok
}

// Revoke 立即作废指定主体当前有效的令牌。
func (i *Issuer) Revoke(sub Subject) {
	i.mu.Lock()
	if prev, ok := i.bySubject[sub]; ok {
		delete(i.byHash, prev)
		delete(i.bySubject, sub)
	}
	i.mu.Unlock()
}
