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
			"remember": true,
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
	defer storage.DrainAndClose(resp.Body)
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
	return loginPasswordHTTP(ctx, storage.NewHTTPClientForOrigin(loginBase, 20), loginBase, username, password)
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

	resp, err := storage.NewHTTPClientForOrigin(loginBase, 20).Do(req)
	if err != nil {
		return nil, storage.SanitizeNetErr(err)
	}
	defer storage.DrainAndClose(resp.Body)
	rawQR, rerr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if rerr != nil {
		return nil, rerr
	}
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("123 云盘生成二维码失败（HTTP %d）", resp.StatusCode)
	}
	var out struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Data    struct {
			UniID string `json:"uniID"`
			URL   string `json:"url"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rawQR, &out); err != nil {
		return nil, err
	}
	if (out.Code != 0 && out.Code != 200) || strings.TrimSpace(out.Data.UniID) == "" {
		return nil, fmt.Errorf("123 云盘生成二维码失败：%s (code=%d)", out.Message, out.Code)
	}
	baseQR := strings.TrimSpace(out.Data.URL)
	if baseQR == "" {
		baseQR = "https://www.123pan.com/qr-login"
	}
	qrURL := baseQR
	if pu, perr := url.Parse(baseQR); perr == nil {
		q := pu.Query()
		q.Set("env", "production")
		q.Set("uniID", out.Data.UniID)
		q.Set("source", "123pan")
		q.Set("type", "login")
		pu.RawQuery = q.Encode()
		qrURL = pu.String()
	}
	return &storage.QRStartResult{
		SessionData: map[string]string{
			"uniID":          out.Data.UniID,
			"login_api_base": loginBase,
		},
		QRContent:    qrURL,
		ExpiresInSec: 180,
		Message:      "请使用 123 云盘 App 或微信扫一扫",
	}, nil
}

func exchangeWechatQRToken(ctx context.Context, hc *http.Client, loginBase, uniID string) (tok string, notBound bool, emptyCode bool, err error) {
	wxReqBody, _ := json.Marshal(map[string]string{"uniID": uniID})
	req1, err := http.NewRequestWithContext(ctx, http.MethodPost, loginBase+"/api/user/qr-code/wx_code", bytes.NewReader(wxReqBody))
	if err != nil {
		return "", false, false, storage.SanitizeNetErr(err)
	}
	req1.Header.Set("Content-Type", "application/json")
	req1.Header.Set("Origin", "https://user.123pan.cn")
	req1.Header.Set("Referer", "https://user.123pan.cn/")
	req1.Header.Set("Platform", "web")
	req1.Header.Set("App-Version", "3")
	req1.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) Cirro/2.0")

	resp1, err := hc.Do(req1)
	if err != nil {
		return "", false, false, storage.SanitizeNetErr(err)
	}
	defer storage.DrainAndClose(resp1.Body)
	rawWX, rerr := io.ReadAll(io.LimitReader(resp1.Body, 1<<20))
	if rerr != nil {
		return "", false, false, rerr
	}
	if resp1.StatusCode >= 400 {
		return "", false, false, fmt.Errorf("获取微信扫码凭证失败（HTTP %d）", resp1.StatusCode)
	}
	var wxOut struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Data    struct {
			WxCode string `json:"wxCode"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rawWX, &wxOut); err != nil {
		return "", false, false, err
	}
	if wxOut.Code != 0 && wxOut.Code != 200 {
		return "", false, false, fmt.Errorf("获取微信扫码凭证失败：%s (code=%d)", wxOut.Message, wxOut.Code)
	}
	wxCode := strings.TrimSpace(wxOut.Data.WxCode)
	if wxCode == "" {
		return "", false, true, nil
	}

	signReqBody, _ := json.Marshal(map[string]any{
		"from":        "web",
		"wechat_code": wxCode,
		"type":        4,
		"remember":    true,
	})
	req2, err := http.NewRequestWithContext(ctx, http.MethodPost, loginBase+"/api/user/sign_in", bytes.NewReader(signReqBody))
	if err != nil {
		return "", false, false, storage.SanitizeNetErr(err)
	}
	req2.Header.Set("Content-Type", "application/json")
	req2.Header.Set("Origin", "https://user.123pan.cn")
	req2.Header.Set("Referer", "https://user.123pan.cn/")
	req2.Header.Set("Platform", "web")
	req2.Header.Set("App-Version", "3")
	req2.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) Cirro/2.0")

	resp2, err := hc.Do(req2)
	if err != nil {
		return "", false, false, storage.SanitizeNetErr(err)
	}
	defer storage.DrainAndClose(resp2.Body)
	rawSign, rerr := io.ReadAll(io.LimitReader(resp2.Body, 1<<20))
	if rerr != nil {
		return "", false, false, rerr
	}
	if resp2.StatusCode >= 400 {
		return "", false, false, fmt.Errorf("微信扫码换取登录令牌失败（HTTP %d）", resp2.StatusCode)
	}
	var signOut struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Data    struct {
			Token string `json:"token"`
			Bind  *bool  `json:"bind"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rawSign, &signOut); err != nil {
		return "", false, false, err
	}
	if signOut.Data.Bind != nil && !*signOut.Data.Bind {
		return "", true, false, nil
	}
	if signOut.Code != 200 || strings.TrimSpace(signOut.Data.Token) == "" {
		msg := strings.TrimSpace(signOut.Message)
		if msg == "" {
			msg = fmt.Sprintf("code=%d", signOut.Code)
		}
		return "", false, false, fmt.Errorf("微信扫码换取登录令牌失败：%s", msg)
	}
	return strings.TrimSpace(signOut.Data.Token), false, false, nil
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
	hc := storage.NewHTTPClientForOrigin(loginBase, 20)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, loginBase+"/api/user/qr-code/result?uniID="+url.QueryEscape(uniID)+"&remember=true", nil)
	if err != nil {
		return nil, storage.SanitizeNetErr(err)
	}
	req.Header.Set("Origin", "https://user.123pan.cn")
	req.Header.Set("Referer", "https://user.123pan.cn/")
	req.Header.Set("Platform", "web")
	req.Header.Set("App-Version", "3")
	req.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) Cirro/2.0")

	resp, err := hc.Do(req)
	if err != nil {
		return nil, storage.SanitizeNetErr(err)
	}
	defer storage.DrainAndClose(resp.Body)
	rawPoll, rerr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if rerr != nil {
		return nil, rerr
	}
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("123 云盘扫码状态查询失败（HTTP %d）", resp.StatusCode)
	}
	var out struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Data    struct {
			LoginStatus  int    `json:"loginStatus"`
			ScanPlatform int    `json:"scanPlatform"`
			LoginType    int    `json:"login_type"`
			Token        string `json:"token"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rawPoll, &out); err != nil {
		return nil, err
	}
	if out.Code != 0 && out.Code != 200 {
		msg := strings.TrimSpace(out.Message)
		if msg == "" {
			msg = fmt.Sprintf("code=%d", out.Code)
		}
		return &storage.QRPollResult{Status: "failed", Message: fmt.Sprintf("扫码状态查询失败：%s", msg)}, nil
	}
	// Branch 1: 123 App QR login directly returns token.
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
	// Branch 2: WeChat QR login confirmed (loginStatus=3 without direct token) -> two-step wx_code + sign_in.
	if out.Data.LoginStatus == 3 {
		tok, notBound, emptyCode, err := exchangeWechatQRToken(ctx, hc, loginBase, uniID)
		if err != nil {
			return nil, err
		}
		if notBound {
			return &storage.QRPollResult{
				Status:  "failed",
				Message: "该微信尚未绑定 123 云盘手机号，请改用 123 云盘 App 扫码或账号密码登录",
			}, nil
		}
		if !emptyCode && tok != "" {
			return &storage.QRPollResult{
				Status:  "authorized",
				Message: "微信扫码登录成功",
				Token:   tok,
				Extra: map[string]any{
					"auth_mode":      "web",
					"web_auth_token": tok,
				},
			}, nil
		}
		if out.Data.ScanPlatform == 4 || out.Data.LoginType == 4 {
			return &storage.QRPollResult{Status: "pending", Message: "正在完成微信登录授权..."}, nil
		}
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
// Uses singleflight refreshCall double-check against failedTok with an independent 15s context
// so callers can cancel independently via ctx.Done() without aborting the shared login.
func (p *Driver) webLoginPassword(ctx context.Context, failedTok string) (string, error) {
	if p.username == "" || p.password == "" {
		return "", errors.New("未配置 123 云盘账号或密码")
	}
	p.refreshMu.Lock()
	p.mu.RLock()
	cur := strings.TrimSpace(p.webAuthToken)
	if cur == "" && p.authMode == "web" {
		cur = strings.TrimSpace(p.token)
	}
	dirty := p.persistDirty
	p.mu.RUnlock()
	if cur != "" && cur != failedTok {
		p.refreshMu.Unlock()
		if dirty {
			p.tokenMu.Lock()
			perr := p.flushPendingPersistLocked()
			p.tokenMu.Unlock()
			if perr != nil {
				return "", perr
			}
		}
		return cur, nil
	}
	if call := p.webRefresh; call != nil {
		p.refreshMu.Unlock()
		select {
		case <-ctx.Done():
			return "", storage.SanitizeNetErr(ctx.Err())
		case <-call.done:
			if call.err != nil {
				return "", call.err
			}
			return call.token, nil
		}
	}
	call := &pan123RefreshCall{done: make(chan struct{})}
	p.webRefresh = call
	p.refreshMu.Unlock()

	bgCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	newTok, err := p.doWebLoginPassword(bgCtx, failedTok)
	cancel()
	call.token = newTok
	call.err = err

	p.refreshMu.Lock()
	p.webRefresh = nil
	close(call.done)
	p.refreshMu.Unlock()
	return newTok, err
}

func (p *Driver) doWebLoginPassword(ctx context.Context, failedTok string) (string, error) {
	p.tokenMu.Lock()
	defer p.tokenMu.Unlock()
	p.mu.RLock()
	cur := strings.TrimSpace(p.webAuthToken)
	if cur == "" && p.authMode == "web" {
		cur = strings.TrimSpace(p.token)
	}
	dirty := p.persistDirty
	p.mu.RUnlock()
	if cur != "" && cur != failedTok {
		if dirty {
			if perr := p.flushPendingPersistLocked(); perr != nil {
				return "", perr
			}
		}
		return cur, nil
	}

	res, err := loginPasswordHTTP(ctx, p.client, p.loginBase, p.username, p.password)
	if err != nil {
		return "", err
	}
	p.mu.Lock()
	p.webAuthToken = res.Token
	isWeb := p.authMode == "web"
	extra := map[string]any{"web_auth_token": res.Token}
	persistTok := ""
	if isWeb {
		p.token = res.Token
		p.tokExp = time.Now().Add(25 * 24 * time.Hour)
		extra["auth_mode"] = "web"
		persistTok = res.Token
	}
	gen := p.persistGen
	callTok := persistTok
	callExtra := extra
	if p.onPersist != nil {
		p.recordPendingPersistLocked(persistTok, extra)
		gen = p.persistGen
		if p.pendingPersistTok != "" {
			callTok = p.pendingPersistTok
		}
		if len(p.pendingPersistExtra) > 0 {
			callExtra = make(map[string]any, len(p.pendingPersistExtra))
			for k, v := range p.pendingPersistExtra {
				callExtra[k] = v
			}
		}
	}
	p.mu.Unlock()
	if p.onPersist != nil {
		if perr := p.onPersist(callTok, "", callExtra); perr == nil {
			p.mu.Lock()
			if p.persistGen == gen {
				p.persistDirty = false
				p.pendingPersistTok = ""
				p.pendingPersistExtra = nil
			}
			p.mu.Unlock()
		}
	}
	return res.Token, nil
}
