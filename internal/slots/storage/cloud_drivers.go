package storage

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	qrcode "github.com/skip2/go-qrcode"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func cfgExtraStr(cfg store.StorageConfig, key, def string) string {
	return ExtraStr(cfg.Extra, key, def)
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
	ID           string         `json:"id"`
	DriverType   string         `json:"driverType"`
	Name         string         `json:"name"`
	Status       string         `json:"status"` // pending | scanned | authorized | cancelled | expired | failed
	Message      string         `json:"message"`
	QRContent    string         `json:"qrContent"`
	QRImage      string         `json:"qrImage,omitempty"`
	Token        string         `json:"token,omitempty"`
	RefreshToken string         `json:"refreshToken,omitempty"`
	Extra        map[string]any `json:"extra,omitempty"`
	ExpiresAt    time.Time      `json:"expiresAt"`
	state        map[string]string
	useProvider  bool
	failCount    int
}

type AuthSessionManager struct {
	mu       sync.Mutex
	sessions map[string]*AuthSession
	inFlight map[string]bool
}

func NewAuthSessionManager() *AuthSessionManager {
	return &AuthSessionManager{
		sessions: make(map[string]*AuthSession),
		inFlight: make(map[string]bool),
	}
}

// Reset clears all pending QR/auth sessions (e.g. after backup restore).
func (m *AuthSessionManager) Reset() {
	m.mu.Lock()
	m.sessions = make(map[string]*AuthSession)
	m.inFlight = make(map[string]bool)
	m.mu.Unlock()
}

func encodeQRDataURL(content string) string {
	if strings.TrimSpace(content) == "" {
		return ""
	}
	png, err := qrcode.Encode(content, qrcode.Medium, 256)
	if err != nil {
		return ""
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(png)
}

func isTerminalSessionStatus(st string) bool {
	return st == "authorized" || st == "cancelled" || st == "expired" || st == "failed"
}

func (m *AuthSessionManager) storeSession(sess *AuthSession) {
	m.mu.Lock()
	now := time.Now()
	for k, v := range m.sessions {
		if now.After(v.ExpiresAt.Add(time.Minute)) && !m.inFlight[k] {
			delete(m.sessions, k)
		}
	}
	if len(m.sessions) >= 200 {
		type cand struct {
			id       string
			terminal bool
			exp      time.Time
		}
		cands := make([]cand, 0, len(m.sessions))
		for k, v := range m.sessions {
			if m.inFlight[k] {
				continue
			}
			cands = append(cands, cand{id: k, terminal: isTerminalSessionStatus(v.Status), exp: v.ExpiresAt})
		}
		sort.Slice(cands, func(i, j int) bool {
			if cands[i].terminal != cands[j].terminal {
				return cands[i].terminal
			}
			return cands[i].exp.Before(cands[j].exp)
		})
		for _, c := range cands {
			if len(m.sessions) < 150 {
				break
			}
			delete(m.sessions, c.id)
		}
	}
	m.sessions[sess.ID] = sess
	m.mu.Unlock()
}

func consumeAuthorizedClone(s *AuthSession) *AuthSession {
	cp := cloneAuthSession(s)
	if s.Status == "authorized" && (s.Token != "" || s.RefreshToken != "" || len(s.Extra) > 0) {
		s.Token = ""
		s.RefreshToken = ""
		s.Extra = nil
	}
	return cp
}

func cloneAuthSession(s *AuthSession) *AuthSession {
	cp := *s
	if s.Extra != nil {
		cp.Extra = make(map[string]any, len(s.Extra))
		for k, v := range s.Extra {
			cp.Extra[k] = v
		}
	}
	return &cp
}

func (m *AuthSessionManager) Start(driverType, storageName string) *AuthSession {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	id := "qr_" + hex.EncodeToString(b)
	qrContent := fmt.Sprintf("cirro-auth://%s/%s", driverType, id)
	sess := &AuthSession{
		ID:         id,
		DriverType: driverType,
		Name:       storageName,
		Status:     "pending",
		Message:    "等待扫码授权...",
		QRContent:  qrContent,
		QRImage:    encodeQRDataURL(qrContent),
		ExpiresAt:  time.Now().Add(3 * time.Minute),
	}
	m.storeSession(sess)
	return cloneAuthSession(sess)
}

// StartContext initiates a real upstream QR login session when the driver registers a CloudAuthProvider.
func (m *AuthSessionManager) StartContext(ctx context.Context, driverType, storageName string, cfg map[string]string) (*AuthSession, error) {
	prov, ok := GetAuthProvider(driverType)
	if !ok {
		return m.Start(driverType, storageName), nil
	}
	res, err := prov.StartQRLogin(ctx, cfg)
	if err != nil {
		return nil, err
	}
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	id := "qr_" + hex.EncodeToString(b)
	expSec := res.ExpiresInSec
	if expSec <= 0 {
		expSec = 180
	}
	msg := res.Message
	if msg == "" {
		msg = "请使用对应云盘 App 扫描二维码"
	}
	stateCopy := make(map[string]string, len(res.SessionData))
	for k, v := range res.SessionData {
		stateCopy[k] = v
	}
	sess := &AuthSession{
		ID:          id,
		DriverType:  driverType,
		Name:        storageName,
		Status:      "pending",
		Message:     msg,
		QRContent:   res.QRContent,
		QRImage:     encodeQRDataURL(res.QRContent),
		ExpiresAt:   time.Now().Add(time.Duration(expSec) * time.Second),
		state:       stateCopy,
		useProvider: true,
	}
	m.storeSession(sess)
	return cloneAuthSession(sess), nil
}

func (m *AuthSessionManager) Poll(id string) (*AuthSession, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[id]
	if !ok {
		return nil, false
	}
	if time.Now().After(s.ExpiresAt) && (s.Status == "pending" || s.Status == "scanned") {
		s.Status = "expired"
		s.Message = "授权会话已过期，请重新生成"
	}
	return consumeAuthorizedClone(s), true
}

// PollContext polls the upstream CloudAuthProvider when the session uses real QR auth.
func (m *AuthSessionManager) PollContext(ctx context.Context, id string) (*AuthSession, bool) {
	m.mu.Lock()
	s, ok := m.sessions[id]
	if !ok {
		m.mu.Unlock()
		return nil, false
	}
	if time.Now().After(s.ExpiresAt) && (s.Status == "pending" || s.Status == "scanned") {
		s.Status = "expired"
		s.Message = "二维码已过期，请重新生成"
		cp := cloneAuthSession(s)
		m.mu.Unlock()
		return cp, true
	}
	if !s.useProvider || s.Status == "authorized" || s.Status == "cancelled" || s.Status == "expired" || s.Status == "failed" {
		cp := consumeAuthorizedClone(s)
		m.mu.Unlock()
		return cp, true
	}
	if m.inFlight == nil {
		m.inFlight = make(map[string]bool)
	}
	if m.inFlight[id] {
		cp := cloneAuthSession(s)
		m.mu.Unlock()
		return cp, true
	}
	m.inFlight[id] = true
	dt := s.DriverType
	stateCopy := make(map[string]string, len(s.state))
	for k, v := range s.state {
		stateCopy[k] = v
	}
	m.mu.Unlock()

	prov, ok := GetAuthProvider(dt)
	if !ok {
		m.mu.Lock()
		delete(m.inFlight, id)
		m.mu.Unlock()
		return m.Poll(id)
	}
	var (
		res *QRPollResult
		err error
	)
	func() {
		defer func() {
			if r := recover(); r != nil {
				err = fmt.Errorf("扫码轮询异常：%v", r)
			}
		}()
		res, err = prov.PollQRLogin(ctx, stateCopy)
	}()
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.inFlight, id)
	s, ok = m.sessions[id]
	if !ok {
		return nil, false
	}
	// Never overwrite a terminal state reached concurrently while PollQRLogin was in flight.
	if s.Status == "authorized" || s.Status == "cancelled" || s.Status == "expired" {
		return consumeAuthorizedClone(s), true
	}
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return cloneAuthSession(s), true
		}
		s.failCount++
		if s.failCount < 5 {
			s.Message = "网络波动，正在自动重试轮询..."
			return cloneAuthSession(s), true
		}
		s.Status = "failed"
		s.Message = err.Error()
		return cloneAuthSession(s), true
	}
	s.failCount = 0
	if res != nil {
		if res.Status != "" {
			s.Status = res.Status
		}
		if res.Message != "" {
			s.Message = res.Message
		}
		if res.Token != "" {
			s.Token = res.Token
		}
		if res.RefreshToken != "" {
			s.RefreshToken = res.RefreshToken
		}
		if len(res.Extra) > 0 {
			if s.Extra == nil {
				s.Extra = make(map[string]any, len(res.Extra))
			}
			for k, v := range res.Extra {
				s.Extra[k] = v
			}
		}
	}
	return consumeAuthorizedClone(s), true
}
