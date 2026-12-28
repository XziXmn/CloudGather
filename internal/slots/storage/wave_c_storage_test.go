package storage

import (
	"context"
	"testing"
)

type cancelAuthProvider struct {
	err error
}

func (c *cancelAuthProvider) DriverType() string { return "mock_wave_c" }
func (c *cancelAuthProvider) LoginPassword(context.Context, string, string, map[string]string) (*LoginResult, error) {
	return nil, ErrNotSupported
}
func (c *cancelAuthProvider) StartQRLogin(context.Context, map[string]string) (*QRStartResult, error) {
	return &QRStartResult{QRContent: "qr://ok", ExpiresInSec: 60, SessionData: map[string]string{"k": "v"}}, nil
}
func (c *cancelAuthProvider) PollQRLogin(context.Context, map[string]string) (*QRPollResult, error) {
	return nil, c.err
}
func (c *cancelAuthProvider) SendSMSCode(context.Context, string, map[string]string) (*SMSSendResult, error) {
	return nil, ErrNotSupported
}
func (c *cancelAuthProvider) VerifySMSLogin(context.Context, string, string, map[string]string) (*LoginResult, error) {
	return nil, ErrNotSupported
}

func TestWaveCRapidParseAndAuthCancel(t *testing.T) {
	// 1. 123:// keeps '?' inside filename and only strips trailing ?flag after hash
	entries, err := ParseRapidManifest("123://Why?.mkv|1024|0123456789abcdef0123456789abcdef?s3=1")
	if err != nil || len(entries) != 1 || entries[0].Name != "Why?.mkv" || entries[0].MD5 != "0123456789abcdef0123456789abcdef" {
		t.Fatalf("expected filename '?' preserved, got %+v err=%v", entries, err)
	}

	// 2. 40-char GCID must NOT populate SHA1 field
	gcid := "0123456789abcdef0123456789abcdef01234567"
	entries2, err := ParseRapidManifest(gcid + "#2048#movie.mkv")
	if err != nil || len(entries2) != 1 || entries2[0].GCID != "0123456789ABCDEF0123456789ABCDEF01234567" || entries2[0].SHA1 != "" {
		t.Fatalf("expected GCID set and SHA1 empty, got %+v err=%v", entries2, err)
	}

	// 3. AuthSessionManager.PollContext does not count context.Canceled as failure
	RegisterAuthProvider("mock_wave_c", &cancelAuthProvider{err: context.Canceled})
	mgr := NewAuthSessionManager()
	sess, err := mgr.StartContext(context.Background(), "mock_wave_c", "mock", nil)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 6; i++ {
		got, ok := mgr.PollContext(context.Background(), sess.ID)
		if !ok || got.Status == "failed" {
			t.Fatalf("context.Canceled must not fail QR session, iteration=%d got=%+v", i, got)
		}
	}
}
