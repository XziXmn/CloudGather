//go:build !no_pan123

package pan123

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
)

const defaultLoginAPIBase = "https://login.123pan.com"

type authProvider struct{}

func loginPasswordHTTP(ctx context.Context, hc *http.Client, loginBase, username, password string) (*storage.LoginResult, error) {
	u := strings.TrimSpace(username)
	if u == "" || password == "" {
		return nil, errors.New("账号与密码不能为空")
	}
	base := strings.TrimRight(strings.TrimSpace(loginBase), "/")
	if base == "" {
		base = defaultLoginAPIBase
	}
	var payload map[string]any
	if strings.Contains(u, "@") {
		payload = map[string]any{
			"mail":     u,
			"password": password,
			"type":     2,
		}
	} else {
		payload = map[string]any{
			"passport": u,
			"password": password,
			"remember": true,
		}
	}
	raw, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/user/sign_in", bytes.NewReader(raw))
	if err != nil {
		return nil, storage.SanitizeNetErr(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://yun.123pan.com")
	req.Header.Set("Referer", "https://yun.123pan.com/")
	req.Header.Set("User-Agent", "Dart/2.19(dart:io)-openlist")
	req.Header.Set("Platform", "web")
	req.Header.Set("App-Version", "3")

	resp, err := hc.Do(req)
	if err != nil {
		return nil, storage.SanitizeNetErr(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	var out struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Data    struct {
			Token string `json:"token"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("123 云盘登录响应解析失败（HTTP %d）", resp.StatusCode)
	}
	if out.Code != 200 || strings.TrimSpace(out.Data.Token) == "" {
		msg := strings.TrimSpace(out.Message)
		if msg == "" {
			msg = fmt.Sprintf("code=%d", out.Code)
		}
		return nil, fmt.Errorf("123 云盘账号密码登录失败：%s", msg)
	}
	tok := strings.TrimSpace(out.Data.Token)
	return &storage.LoginResult{
		Token: tok,
		Extra: map[string]any{
			"auth_mode":      "web",
			"web_auth_token": tok,
		},
		Message: "123 云盘账号密码登录成功",
	}, nil
}

func (a *authProvider) LoginPassword(ctx context.Context, username, password string, extra map[string]string) (*storage.LoginResult, error) {
	loginBase := defaultLoginAPIBase
	if extra != nil && strings.TrimSpace(extra["login_api_base"]) != "" {
		loginBase = extra["login_api_base"]
	}
	return loginPasswordHTTP(ctx, storage.NewHTTPClient(20), loginBase, username, password)
}

func (a *authProvider) StartQRLogin(ctx context.Context, cfg map[string]string) (*storage.QRStartResult, error) {
	loginBase := defaultLoginAPIBase
	if cfg != nil && strings.TrimSpace(cfg["login_api_base"]) != "" {
		loginBase = strings.TrimRight(strings.TrimSpace(cfg["login_api_base"]), "/")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, loginBase+"/api/user/qr-code/generate", nil)
	if err != nil {
		return nil, storage.SanitizeNetErr(err)
	}
	req.Header.Set("Origin", "https://yun.123pan.com")
	req.Header.Set("Referer", "https://yun.123pan.com/")
	req.Header.Set("Platform", "web")
	req.Header.Set("App-Version", "3")
	req.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) Cirro/2.0")

	resp, err := storage.NewHTTPClient(15).Do(req)
	if err != nil {
		return nil, storage.SanitizeNetErr(err)
	}
	defer resp.Body.Close()
	var out struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Data    struct {
			UniID string `json:"uniID"`
			URL   string `json:"url"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil {
		return nil, err
	}
	if (out.Code != 0 && out.Code != 200) || strings.TrimSpace(out.Data.UniID) == "" {
		return nil, fmt.Errorf("123 云盘生成二维码失败：%s (code=%d)", out.Message, out.Code)
	}
	baseQR := strings.TrimSpace(out.Data.URL)
	if baseQR == "" {
		baseQR = "https://www.123pan.com/qr-login"
	}
	qrURL := fmt.Sprintf("%s?env=production&uniID=%s&source=123pan&type=login", baseQR, url.QueryEscape(out.Data.UniID))
	return &storage.QRStartResult{
		SessionData: map[string]string{
			"uniID":          out.Data.UniID,
			"login_api_base": loginBase,
		},
		QRContent:    qrURL,
		ExpiresInSec: 180,
		Message:      "请使用 123 云盘 App 扫描二维码",
	}, nil
}

func (a *authProvider) PollQRLogin(ctx context.Context, state map[string]string) (*storage.QRPollResult, error) {
	uniID := strings.TrimSpace(state["uniID"])
	if uniID == "" {
		return nil, errors.New("缺少二维码 uniID")
	}
	loginBase := defaultLoginAPIBase
	if v := strings.TrimSpace(state["login_api_base"]); v != "" {
		loginBase = strings.TrimRight(v, "/")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, loginBase+"/api/user/qr-code/result?uniID="+url.QueryEscape(uniID), nil)
	if err != nil {
		return nil, storage.SanitizeNetErr(err)
	}
	req.Header.Set("Origin", "https://yun.123pan.com")
	req.Header.Set("Referer", "https://yun.123pan.com/")
	req.Header.Set("Platform", "web")
	req.Header.Set("App-Version", "3")
	req.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) Cirro/2.0")

	resp, err := storage.NewHTTPClient(15).Do(req)
	if err != nil {
		return nil, storage.SanitizeNetErr(err)
	}
	defer resp.Body.Close()
	var out struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Data    struct {
			LoginStatus int    `json:"loginStatus"`
			Token       string `json:"token"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil {
		return nil, err
	}
	if (out.Code == 200 || out.Data.LoginStatus == 3) && strings.TrimSpace(out.Data.Token) != "" {
		tok := strings.TrimSpace(out.Data.Token)
		return &storage.QRPollResult{
			Status:  "authorized",
			Message: "扫码登录成功",
			Token:   tok,
			Extra: map[string]any{
				"auth_mode":      "web",
				"web_auth_token": tok,
			},
		}, nil
	}
	switch out.Data.LoginStatus {
	case 0:
		return &storage.QRPollResult{Status: "pending", Message: "等待手机扫码..."}, nil
	case 1:
		return &storage.QRPollResult{Status: "scanned", Message: "已扫码，请在手机端确认登录"}, nil
	case 2:
		return &storage.QRPollResult{Status: "cancelled", Message: "手机端已取消登录"}, nil
	case 3:
		return &storage.QRPollResult{Status: "pending", Message: "正在完成登录确认..."}, nil
	case 4:
		return &storage.QRPollResult{Status: "expired", Message: "二维码已过期，请重新生成"}, nil
	default:
		msg := strings.TrimSpace(out.Message)
		if msg == "" {
			msg = fmt.Sprintf("扫码状态异常（status=%d code=%d）", out.Data.LoginStatus, out.Code)
		}
		return &storage.QRPollResult{Status: "failed", Message: msg}, nil
	}
}

func (a *authProvider) SendSMSCode(_ context.Context, _ string, _ map[string]string) (*storage.SMSSendResult, error) {
	return nil, storage.ErrNotSupported
}

func (a *authProvider) VerifySMSLogin(_ context.Context, _, _ string, _ map[string]string) (*storage.LoginResult, error) {
	return nil, storage.ErrNotSupported
}

// webLoginPassword refreshes the driver's Web token using stored username/password and persists it.
func (p *Driver) webLoginPassword(ctx context.Context) (string, error) {
	if p.username == "" || p.password == "" {
		return "", errors.New("未配置 123 云盘账号或密码")
	}
	res, err := loginPasswordHTTP(ctx, p.client, p.loginBase, p.username, p.password)
	if err != nil {
		return "", err
	}
	p.mu.Lock()
	p.webAuthToken = res.Token
	p.token = res.Token
	p.tokExp = time.Now().Add(25 * 24 * time.Hour)
	p.mu.Unlock()
	if p.onPersist != nil {
		_ = p.onPersist(res.Token, "", map[string]any{
			"auth_mode":      "web",
			"web_auth_token": res.Token,
		})
	}
	return res.Token, nil
}
