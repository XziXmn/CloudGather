package storage

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func cfgExtraStr(cfg store.StorageConfig, key, def string) string {
	if cfg.Extra == nil {
		return def
	}
	if s, ok := cfg.Extra[key].(string); ok && strings.TrimSpace(s) != "" {
		return strings.TrimSpace(s)
	}
	return def
}

func parseAnyTimeNs(raw string) int64 {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	layouts := []string{
		time.RFC3339Nano,
		time.RFC3339,
		time.RFC1123,
		time.RFC1123Z,
		"2006-01-02 15:04:05",
		"2006-01-02T15:04:05",
		"01/02/2006 15:04:05",
	}
	for _, layout := range layouts {
		if layout == "2006-01-02 15:04:05" || layout == "2006-01-02T15:04:05" || layout == "01/02/2006 15:04:05" {
			if t, err := time.ParseInLocation(layout, raw, time.Local); err == nil {
				return t.UnixNano()
			}
		} else if t, err := time.Parse(layout, raw); err == nil {
			return t.UnixNano()
		}
	}
	return 0
}

// newTraceparent generates a valid W3C traceparent header required by Guangya OpenAPI.
func newTraceparent() string {
	t := make([]byte, 16)
	s := make([]byte, 8)
	_, _ = rand.Read(t)
	_, _ = rand.Read(s)
	return fmt.Sprintf("00-%s-%s-01", hex.EncodeToString(t), hex.EncodeToString(s))
}

/* ---------------- QR / OAuth Session Manager ---------------- */

type AuthSession struct {
	ID         string    `json:"id"`
	DriverType string    `json:"driverType"`
	Name       string    `json:"name"`
	Status     string    `json:"status"` // pending | scanned | authorized | expired | failed
	Message    string    `json:"message"`
	QRContent  string    `json:"qrContent"`
	ExpiresAt  time.Time `json:"expiresAt"`
}

type AuthSessionManager struct {
	mu       sync.Mutex
	sessions map[string]*AuthSession
}

func NewAuthSessionManager() *AuthSessionManager {
	return &AuthSessionManager{sessions: make(map[string]*AuthSession)}
}

func (m *AuthSessionManager) Start(driverType, storageName string) *AuthSession {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	id := "qr_" + hex.EncodeToString(b)
	sess := &AuthSession{
		ID:         id,
		DriverType: driverType,
		Name:       storageName,
		Status:     "pending",
		Message:    "等待开放平台授权（也可直接填入 AccessToken / ClientID）",
		QRContent:  fmt.Sprintf("cirro-auth://%s/%s", driverType, id),
		ExpiresAt:  time.Now().Add(3 * time.Minute),
	}
	m.mu.Lock()
	now := time.Now()
	for k, v := range m.sessions {
		if now.After(v.ExpiresAt.Add(time.Minute)) {
			delete(m.sessions, k)
		}
	}
	if len(m.sessions) >= 200 {
		for k := range m.sessions {
			delete(m.sessions, k)
			if len(m.sessions) < 150 {
				break
			}
		}
	}
	m.sessions[id] = sess
	m.mu.Unlock()
	return sess
}

func (m *AuthSessionManager) Poll(id string) (*AuthSession, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[id]
	if !ok {
		return nil, false
	}
	if time.Now().After(s.ExpiresAt) && s.Status == "pending" {
		s.Status = "expired"
		s.Message = "授权会话已过期，请重新生成"
	}
	cp := *s
	return &cp, true
}
