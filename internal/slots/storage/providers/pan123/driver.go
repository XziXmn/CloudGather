//go:build !no_pan123

package pan123

import (
	"encoding/json"
	"strings"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
)

func computeCaps(cfg storage.DriverConfig) storage.Capabilities {
	allowUp := extraBool(cfg.Extra, "allow_upload", false)
	uploadNote := "默认仅允许零流量秒传，需实传请在存储配置中开启 allow_upload"
	if allowUp {
		uploadNote = "已开启未命中秒传时实传（受 123 云盘账号上传流量限制）"
	}
	authMode := resolveAuthMode(cfg)
	if authMode == "web" {
		hasCred := strings.TrimSpace(cfg.Token) != "" ||
			storage.ExtraStr(cfg.Extra, "web_auth_token", "") != "" ||
			(strings.TrimSpace(cfg.Username) != "" && strings.TrimSpace(cfg.Password) != "")
		return storage.Capabilities{
			CanWrite:          hasCred,
			CanShare:          hasCred,
			CanOffline:        hasCred,
			CanQuota:          hasCred,
			CanRapidUpload:    hasCred,
			RealUploadEnabled: &allowUp,
			UploadLimitNote:   uploadNote,
			Mode:              "web_full",
		}
	}
	mode := strings.ToLower(storage.ExtraStr(cfg.Extra, "share_mode", "web_token"))
	webTok := storage.ExtraStr(cfg.Extra, "web_auth_token", "")
	extURL := storage.ExtraStr(cfg.Extra, "external_share_url", "")
	canShare := false
	capMode := "openapi_only"
	switch mode {
	case "web_token":
		if webTok != "" {
			canShare = true
			capMode = "openapi_plus_web_share"
		}
	case "external_adapter":
		if extURL != "" {
			canShare = true
			capMode = "openapi_plus_external_share"
		}
	case "disabled":
		canShare = false
		capMode = "openapi_only"
	}
	return storage.Capabilities{
		CanWrite:          true,
		CanShare:          canShare,
		CanOffline:        true,
		CanQuota:          true,
		CanRapidUpload:    true,
		RealUploadEnabled: &allowUp,
		UploadLimitNote:   uploadNote,
		Mode:              capMode,
	}
}

func init() {
	schema := json.RawMessage(`[{"k":"username","label":"账号（手机号或邮箱）","type":"text"},{"k":"password","label":"密码","type":"password"},{"k":"token","label":"Web Token（可选）","type":"password"},{"k":"allow_upload","label":"未命中秒传时允许实际上传","type":"bool"},{"k":"root_path","label":"根路径","type":"text"}]`)

	storage.RegisterDriverFactory("pan123", 50, storage.DriverDescriptor{
		ID:     "pan123",
		Name:   "123 云盘",
		Sub:    "账号密码 / 扫码登录，支持离线、秒传与 302 播放",
		Auth:   "qr",
		Schema: schema,
	}, func(cfg storage.DriverConfig) (storage.Driver, error) {
		return New(cfg), nil
	}, computeCaps)
	storage.RegisterDriverAlias("pan123_oauth", "pan123")

	ap := &authProvider{}
	storage.RegisterAuthProvider("pan123", ap)
	storage.RegisterAuthProvider("pan123_oauth", ap)
}

func (p *Driver) Type() string { return "pan123" }

func (p *Driver) Capabilities() storage.Capabilities {
	p.mu.RLock()
	webTok := p.webAuthToken
	tok := p.token
	p.mu.RUnlock()
	extra := map[string]any{
		"auth_mode":          p.authMode,
		"share_mode":         p.shareMode,
		"web_auth_token":     webTok,
		"external_share_url": p.externalURL,
		"allow_upload":       p.allowUpload,
	}
	return computeCaps(storage.DriverConfig{
		DriverType: p.driverType,
		Token:      tok,
		Username:   p.username,
		Password:   p.password,
		Extra:      extra,
	})
}

var (
	_ storage.Driver             = (*Driver)(nil)
	_ storage.CapabilityReporter = (*Driver)(nil)
	_ storage.ShareDriver        = (*Driver)(nil)
	_ storage.OfflineDriver      = (*Driver)(nil)
	_ storage.QuotaDriver        = (*Driver)(nil)
	_ storage.RapidUploadDriver  = (*Driver)(nil)
)
