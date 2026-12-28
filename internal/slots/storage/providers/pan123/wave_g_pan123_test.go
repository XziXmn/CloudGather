//go:build !no_pan123

package pan123

import (
	"context"
	"strings"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
)

func TestWaveGPan123WebRapidMD5Validation(t *testing.T) {
	d := New(storage.DriverConfig{
		DriverType: "pan123",
		Token:      "tok",
		Extra:      map[string]any{"auth_mode": "web"},
	})
	if _, err := d.CheckRapidUpload(context.Background(), storage.RapidUploadProbe{
		Name:     "ep1.mkv",
		SizeByte: 1024,
		MD5:      "not-a-valid-md5",
	}); err == nil || !strings.Contains(err.Error(), "MD5") {
		t.Fatalf("expected 32-hex MD5 error before web mode call, got %v", err)
	}
	if _, err := d.CheckRapidUpload(context.Background(), storage.RapidUploadProbe{
		Name:     "ep1.mkv",
		SizeByte: 1024,
		MD5:      "zzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzz",
	}); err == nil || !strings.Contains(err.Error(), "十六进制") {
		t.Fatalf("expected hex MD5 validation error before web mode call, got %v", err)
	}
}
