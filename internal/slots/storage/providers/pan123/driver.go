//go:build !no_pan123

package pan123

import (
	"encoding/json"
	"strings"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
)

func computeCaps(cfg storage.DriverConfig) storage.Capabilities {
	authMode := resolveAuthMode(cfg)
	if authMode == "web" {
		hasCred := strings.TrimSpace(cfg.Token) != "" ||
			storage.ExtraStr(cfg.Extra, "web_auth_token", "") != "" ||
			(strings.TrimSpace(cfg.Username) != "" && strings.TrimSpace(cfg.Password) != "")
		return storage.Capabilities{
			CanWrite:       hasCred,
			CanShare:       hasCred,
			CanOffline:     hasCred,
			CanQuota:       hasCred,
			CanRapidUpload: hasCred,
			Mode:           "web_full",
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
		CanWrite:       true,
		CanShare:       canShare,
		CanOffline:     true,
		CanQuota:       true,
		CanRapidUpload: true,
		Mode:           capMode,
	}
}

func init() {
	schemaOAuth := json.RawMessage(`[{"k":"auth_mode","label":"认证模式（web / openapi）","type":"text"},{"k":"username","label":"账号（手机号或邮箱）","type":"text"},{"k":"password","label":"密码","type":"password"},{"k":"host","label":"接口地址","type":"text"},{"k":"token","label":"AccessToken / Web Token","type":"password"},{"k":"root_path","label":"根路径","type":"text"},{"k":"share_mode","label":"分享转存通道（web_token / external_adapter / disabled）","type":"text"},{"k":"web_auth_token","label":"Web 分享授权令牌（可选）","type":"password"},{"k":"web_api_base","label":"Web 分享接口地址（可选）","type":"text"},{"k":"external_share_url","label":"外部分享转存适配器地址（可选）","type":"text"}]`)
	schemaDev := json.RawMessage(`[{"k":"auth_mode","label":"认证模式（web / openapi）","type":"text"},{"k":"username","label":"账号（手机号或邮箱）","type":"text"},{"k":"password","label":"密码","type":"password"},{"k":"host","label":"接口地址","type":"text"},{"k":"client_id","label":"Client ID（可选）","type":"text"},{"k":"client_secret","label":"Client Secret（可选）","type":"password"},{"k":"token","label":"AccessToken（可选）","type":"password"},{"k":"root_path","label":"根路径","type":"text"},{"k":"share_mode","label":"分享转存通道（web_token / external_adapter / disabled）","type":"text"},{"k":"web_auth_token","label":"Web 分享授权令牌（可选）","type":"password"},{"k":"web_api_base","label":"Web 分享接口地址（可选）","type":"text"},{"k":"external_share_url","label":"外部分享转存适配器地址（可选）","type":"text"}]`)

	storage.RegisterDriverFactory("pan123_oauth", 40, storage.DriverDescriptor{
		ID:     "pan123_oauth",
		Name:   "123 云盘第三方挂载",
		Sub:    "支持账密/扫码/OAuth，离线下载、秒传与 302 播放",
		Auth:   "qr",
		Schema: schemaOAuth,
	}, func(cfg storage.DriverConfig) (storage.Driver, error) {
		return New(cfg), nil
	}, computeCaps)

	storage.RegisterDriverFactory("pan123", 50, storage.DriverDescriptor{
		ID:     "pan123",
		Name:   "123 云盘",
		Sub:    "账密/扫码/开发者三模合一，离线、秒传、转存与 302",
		Auth:   "qr",
		Schema: schemaDev,
	}, func(cfg storage.DriverConfig) (storage.Driver, error) {
		return New(cfg), nil
	}, computeCaps)

	ap := &authProvider{}
	storage.RegisterAuthProvider("pan123", ap)
	storage.RegisterAuthProvider("pan123_oauth", ap)
}

func (p *Driver) Type() string { return "pan123" }

func (p *Driver) Capabilities() storage.Capabilities {
	extra := map[string]any{
		"auth_mode":          p.authMode,
		"share_mode":         p.shareMode,
		"web_auth_token":     p.webAuthToken,
		"external_share_url": p.externalURL,
	}
	return computeCaps(storage.DriverConfig{
		DriverType: p.driverType,
		Token:      p.token,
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
