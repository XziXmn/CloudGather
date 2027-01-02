//go:build !no_guangya

package guangya

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
)

type authProvider struct{}

func normalizePhoneE164(phone string) string {
	p := strings.TrimSpace(phone)
	if p == "" {
		return ""
	}
	var b strings.Builder
	for _, r := range p {
		if unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	digits := b.String()
	if strings.HasPrefix(p, "+") {
		if strings.HasPrefix(digits, "86") && len(digits) > 2 {
			return "+86 " + digits[2:]
		}
		if digits != "" {
			return "+" + digits
		}
		return p
	}
	if strings.HasPrefix(digits, "0086") && len(digits) > 4 {
		digits = digits[4:]
	} else if strings.HasPrefix(digits, "86") && len(digits) > 11 {
		digits = digits[2:]
	}
	if len(digits) == 11 {
		return "+86 " + digits
	}
	return p
}

func newTempAccountDriver(extra map[string]string) *Driver {
	cfgExtra := make(map[string]any, len(extra))
	for k, v := range extra {
		cfgExtra[k] = v
	}
	accOrigin := defaultAccountBase
	if extra != nil && strings.TrimSpace(extra["account_base"]) != "" {
		accOrigin = strings.TrimRight(strings.TrimSpace(extra["account_base"]), "/")
	}
	hc := storage.NewHTTPClientForOrigin(accOrigin, 20)
	return New(storage.DriverConfig{
		DriverType:   "guangya",
		HTTPClient:   hc,
		StreamClient: hc,
		Extra:        cfgExtra,
	})
}

func (a *authProvider) postAccount(ctx context.Context, d *Driver, endpoint string, extraHeaders map[string]string, body any, out any) (int, []byte, error) {
	raw, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.accountBase+endpoint, bytes.NewReader(raw))
	if err != nil {
		return 0, nil, storage.SanitizeNetErr(err)
	}
	req.Header = d.accountHeaders()
	for k, v := range extraHeaders {
		if strings.TrimSpace(v) != "" {
			req.Header.Set(k, v)
		}
	}
	resp, err := d.client.Do(req)
	if err != nil {
		return 0, nil, storage.SanitizeNetErr(err)
	}
	defer storage.DrainAndClose(resp.Body)
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return resp.StatusCode, nil, err
	}
	if out != nil {
		_ = json.Unmarshal(data, out)
	}
	return resp.StatusCode, data, nil
}

func (a *authProvider) StartQRLogin(ctx context.Context, cfg map[string]string) (*storage.QRStartResult, error) {
	d := newTempAccountDriver(cfg)
	var out struct {
		DeviceCode              string `json:"device_code"`
		UserCode                string `json:"user_code"`
		VerificationURI         string `json:"verification_uri"`
		VerificationURIComplete string `json:"verification_uri_complete"`
		ExpiresIn               int    `json:"expires_in"`
		Error                   string `json:"error"`
		ErrorDesc               string `json:"error_description"`
	}
	code, _, err := a.postAccount(ctx, d, "/v1/auth/device/code", nil, map[string]any{
		"client_id": d.clientID,
		"scope":     "user",
	}, &out)
	if err != nil {
		return nil, err
	}
	if code >= 400 || out.Error != "" || strings.TrimSpace(out.DeviceCode) == "" {
		msg := strings.TrimSpace(out.ErrorDesc)
		if msg == "" {
			msg = strings.TrimSpace(out.Error)
		}
		return nil, fmt.Errorf("光鸭生成二维码失败：%s (HTTP %d)", msg, code)
	}
	qrURL := strings.TrimSpace(out.VerificationURIComplete)
	if qrURL == "" {
		qrURL = strings.TrimSpace(out.VerificationURI)
	}
	if qrURL == "" {
		qrURL = out.DeviceCode
	}
	exp := out.ExpiresIn
	if exp <= 0 {
		exp = 180
	}
	return &storage.QRStartResult{
		SessionData: map[string]string{
			"device_code":  out.DeviceCode,
			"account_base": d.accountBase,
			"client_id":    d.clientID,
			"device_id":    d.deviceID,
		},
		QRContent:    qrURL,
		ExpiresInSec: exp,
		Message:      "请使用光鸭云盘 App 扫描二维码",
	}, nil
}

func tokenExpiresAtRFC3339(expiresIn int64) string {
	if expiresIn <= 0 {
		return ""
	}
	var ttl time.Duration
	if expiresIn <= 120 {
		ttl = time.Duration(expiresIn*4/5) * time.Second
	} else {
		ttl = time.Duration(expiresIn)*time.Second - 2*time.Minute
	}
	if ttl < 10*time.Second {
		ttl = 10 * time.Second
	}
	return time.Now().Add(ttl).Format(time.RFC3339)
}

func (a *authProvider) PollQRLogin(ctx context.Context, state map[string]string) (*storage.QRPollResult, error) {
	devCode := strings.TrimSpace(state["device_code"])
	if devCode == "" {
		return nil, errors.New("缺少光鸭 device_code")
	}
	d := newTempAccountDriver(state)
	var out struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		ExpiresIn    int64  `json:"expires_in"`
		Error        string `json:"error"`
		ErrorDesc    string `json:"error_description"`
	}
	code, _, err := a.postAccount(ctx, d, "/v1/auth/token", nil, map[string]any{
		"grant_type":  "urn:ietf:params:oauth:grant-type:device_code",
		"device_code": devCode,
		"client_id":   d.clientID,
	}, &out)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(out.AccessToken) != "" {
		extraOut := map[string]any{
			"auth_mode":     modeFull,
			"device_id":     d.deviceID,
			"client_id":     d.clientID,
			"refresh_token": strings.TrimSpace(out.RefreshToken),
		}
		if expStr := tokenExpiresAtRFC3339(out.ExpiresIn); expStr != "" {
			extraOut["token_expires_at"] = expStr
		}
		return &storage.QRPollResult{
			Status:       "authorized",
			Message:      "光鸭扫码登录成功",
			Token:        strings.TrimSpace(out.AccessToken),
			RefreshToken: strings.TrimSpace(out.RefreshToken),
			Extra:        extraOut,
		}, nil
	}
	switch out.Error {
	case "authorization_pending", "slow_down":
		return &storage.QRPollResult{Status: "pending", Message: "等待手机扫码确认..."}, nil
	case "expired_token":
		return &storage.QRPollResult{Status: "expired", Message: "二维码已过期，请重新生成"}, nil
	case "access_denied":
		return &storage.QRPollResult{Status: "cancelled", Message: "已取消登录授权"}, nil
	default:
		if strings.TrimSpace(out.Error) == "" && (code == http.StatusTooManyRequests || code >= 500) {
			return nil, fmt.Errorf("光鸭扫码轮询暂时失败（HTTP %d）", code)
		}
		msg := strings.TrimSpace(out.ErrorDesc)
		if msg == "" {
			msg = strings.TrimSpace(out.Error)
		}
		if msg == "" {
			msg = fmt.Sprintf("HTTP %d", code)
		}
		return &storage.QRPollResult{Status: "failed", Message: msg}, nil
	}
}

func (a *authProvider) LoginPassword(_ context.Context, _, _ string, _ map[string]string) (*storage.LoginResult, error) {
	return nil, storage.ErrNotSupported
}

func (a *authProvider) SendSMSCode(ctx context.Context, phone string, extra map[string]string) (*storage.SMSSendResult, error) {
	normPhone := normalizePhoneE164(phone)
	if normPhone == "" {
		return nil, errors.New("手机号不能为空")
	}
	d := newTempAccountDriver(extra)
	captchaTok := strings.TrimSpace(extra["captcha_token"])
	usedExisting := captchaTok != ""
	for attempt := 0; attempt < 2; attempt++ {
		if captchaTok == "" {
			var capOut struct {
				CaptchaToken string `json:"captcha_token"`
				URL          string `json:"url"`
				Error        string `json:"error"`
				ErrorDesc    string `json:"error_description"`
			}
			code, _, err := a.postAccount(ctx, d, "/v1/shield/captcha/init", nil, map[string]any{
				"client_id": d.clientID,
				"action":    "POST:/v1/auth/verification",
				"device_id": d.deviceID,
				"meta": map[string]any{
					"username":           normPhone,
					"phone_number":       normPhone,
					"VERIFICATION_PHONE": normPhone,
				},
			}, &capOut)
			if err != nil {
				return nil, err
			}
			if capOut.URL != "" && capOut.CaptchaToken == "" {
				return &storage.SMSSendResult{
					DeviceID:   d.deviceID,
					CaptchaURL: capOut.URL,
					Message:    "需要完成人机校验后获取 captcha_token",
				}, nil
			}
			if code >= 400 || capOut.Error != "" || strings.TrimSpace(capOut.CaptchaToken) == "" {
				msg := strings.TrimSpace(capOut.ErrorDesc)
				if msg == "" {
					msg = strings.TrimSpace(capOut.Error)
				}
				return nil, fmt.Errorf("光鸭初始化验证码失败：%s (HTTP %d)", msg, code)
			}
			captchaTok = strings.TrimSpace(capOut.CaptchaToken)
		}
		var step1 struct {
			VerificationID string `json:"verification_id"`
			Error          string `json:"error"`
			ErrorDesc      string `json:"error_description"`
		}
		code, _, err := a.postAccount(ctx, d, "/v1/auth/verification", map[string]string{
			"X-Captcha-Token": captchaTok,
		}, map[string]any{
			"phone_number": normPhone,
			"target":       "ANY",
			"client_id":    d.clientID,
		}, &step1)
		if err != nil {
			return nil, err
		}
		if code >= 400 || step1.Error != "" || strings.TrimSpace(step1.VerificationID) == "" {
			low := strings.ToLower(step1.Error + " " + step1.ErrorDesc)
			if usedExisting && attempt == 0 && (strings.Contains(low, "captcha") || strings.Contains(low, "expired")) {
				captchaTok = ""
				usedExisting = false
				continue
			}
			msg := strings.TrimSpace(step1.ErrorDesc)
			if msg == "" {
				msg = strings.TrimSpace(step1.Error)
			}
			return nil, fmt.Errorf("光鸭发送短信验证码失败：%s (HTTP %d)", msg, code)
		}
		return &storage.SMSSendResult{
			VerificationID: strings.TrimSpace(step1.VerificationID),
			CaptchaToken:   captchaTok,
			DeviceID:       d.deviceID,
			Message:        "短信验证码已发送，请查收并填写",
		}, nil
	}
	return nil, errors.New("光鸭发送短信验证码失败：人机校验重试耗尽")
}

func (a *authProvider) VerifySMSLogin(ctx context.Context, phone, verifyCode string, extra map[string]string) (*storage.LoginResult, error) {
	normPhone := normalizePhoneE164(phone)
	vCode := strings.TrimSpace(verifyCode)
	verID := strings.TrimSpace(extra["verification_id"])
	if normPhone == "" || vCode == "" || verID == "" {
		return nil, errors.New("手机号、验证码与 verification_id 均不能为空")
	}
	d := newTempAccountDriver(extra)
	var step2 struct {
		VerificationToken string `json:"verification_token"`
		Error             string `json:"error"`
		ErrorDesc         string `json:"error_description"`
	}
	code, _, err := a.postAccount(ctx, d, "/v1/auth/verification/verify", nil, map[string]any{
		"verification_id":   verID,
		"verification_code": vCode,
		"client_id":         d.clientID,
	}, &step2)
	if err != nil {
		return nil, err
	}
	if code >= 400 || step2.Error != "" || strings.TrimSpace(step2.VerificationToken) == "" {
		msg := strings.TrimSpace(step2.ErrorDesc)
		if msg == "" {
			msg = strings.TrimSpace(step2.Error)
		}
		return nil, fmt.Errorf("光鸭短信校验失败：%s (HTTP %d)", msg, code)
	}
	var out struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		ExpiresIn    int64  `json:"expires_in"`
		Error        string `json:"error"`
		ErrorDesc    string `json:"error_description"`
	}
	headers := map[string]string{}
	if ct := strings.TrimSpace(extra["captcha_token"]); ct != "" {
		headers["X-Captcha-Token"] = ct
	}
	code, _, err = a.postAccount(ctx, d, "/v1/auth/signin", headers, map[string]any{
		"verification_code":  vCode,
		"verification_token": step2.VerificationToken,
		"username":           normPhone,
		"client_id":          d.clientID,
	}, &out)
	if err != nil {
		return nil, err
	}
	if code >= 400 || out.Error != "" || strings.TrimSpace(out.AccessToken) == "" {
		msg := strings.TrimSpace(out.ErrorDesc)
		if msg == "" {
			msg = strings.TrimSpace(out.Error)
		}
		return nil, fmt.Errorf("光鸭短信登录失败：%s (HTTP %d)", msg, code)
	}
	extraOut := map[string]any{
		"auth_mode":     modeFull,
		"device_id":     d.deviceID,
		"client_id":     d.clientID,
		"refresh_token": strings.TrimSpace(out.RefreshToken),
	}
	if expStr := tokenExpiresAtRFC3339(out.ExpiresIn); expStr != "" {
		extraOut["token_expires_at"] = expStr
	}
	return &storage.LoginResult{
		Token:        strings.TrimSpace(out.AccessToken),
		RefreshToken: strings.TrimSpace(out.RefreshToken),
		Extra:        extraOut,
		Message:      "光鸭验证码登录成功",
	}, nil
}
