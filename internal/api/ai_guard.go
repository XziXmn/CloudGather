package api

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/bus"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

var (
	aiPrefixZeroNet    = netip.MustParsePrefix("0.0.0.0/8")
	aiPrefixCGNAT      = netip.MustParsePrefix("100.64.0.0/10")
	aiPrefixLinkLocal4 = netip.MustParsePrefix("169.254.0.0/16")
	aiPrefixLinkLocal6 = netip.MustParsePrefix("fe80::/10")
	aiPrefixNAT64      = netip.MustParsePrefix("64:ff9b::/96")
	aiAWSMetaV6        = netip.MustParseAddr("fd00:ec2::254")

	aiURLLookupIP = func(ctx context.Context, host string) ([]netip.Addr, error) {
		return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	}
)

func isNonCanonicalNumericHost(host string) bool {
	if host == "" {
		return true
	}
	if !strings.Contains(host, ".") {
		// Single-label internal hostnames (e.g. "emby", "redis") or decimal integer IPs (e.g. "2130706433").
		return true
	}
	allNumeric := true
	for _, seg := range strings.Split(host, ".") {
		if seg == "" {
			return true
		}
		if strings.HasPrefix(seg, "0x") || strings.HasPrefix(seg, "0X") {
			if len(seg) == 2 {
				allNumeric = false
				break
			}
			for _, r := range seg[2:] {
				if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F')) {
					allNumeric = false
					break
				}
			}
			continue
		}
		for _, r := range seg {
			if r < '0' || r > '9' {
				allNumeric = false
				break
			}
		}
		if !allNumeric {
			break
		}
	}
	return allNumeric
}

func isBlockedAIHostname(host string) bool {
	if host == "" {
		return true
	}
	switch {
	case host == "localhost" || strings.HasSuffix(host, ".localhost"),
		host == "metadata.google.internal" || strings.HasSuffix(host, ".metadata.google.internal"),
		host == "metadata.goog" || strings.HasSuffix(host, ".metadata.goog"),
		host == "instance-data" || strings.HasSuffix(host, ".instance-data"),
		host == "host.docker.internal" || strings.HasSuffix(host, ".internal"),
		strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".lan") || strings.HasSuffix(host, ".home.arpa"):
		return true
	}
	return false
}

func isPrivateOrReservedAddr(addr netip.Addr) bool {
	if !addr.IsValid() {
		return true
	}
	addr = addr.Unmap()
	if addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() || addr.IsUnspecified() || addr.IsMulticast() {
		return true
	}
	return aiPrefixZeroNet.Contains(addr) || aiPrefixCGNAT.Contains(addr) ||
		aiPrefixLinkLocal4.Contains(addr) || aiPrefixLinkLocal6.Contains(addr) ||
		aiPrefixNAT64.Contains(addr) || addr == aiAWSMetaV6
}

func isBlockedAIURL(raw string) bool {
	s := strings.TrimSpace(raw)
	if s == "" {
		return false
	}
	u, err := url.Parse(s)
	if err != nil {
		return true
	}
	if u.Scheme != "" && u.Scheme != "http" && u.Scheme != "https" {
		return true
	}
	host := strings.TrimRight(strings.ToLower(strings.TrimSpace(u.Hostname())), ".")
	if isBlockedAIHostname(host) {
		return true
	}
	if addr, perr := netip.ParseAddr(host); perr == nil {
		return isPrivateOrReservedAddr(addr)
	}
	if isNonCanonicalNumericHost(host) {
		return true
	}
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	addrs, lerr := aiURLLookupIP(ctx, host)
	if lerr != nil || len(addrs) == 0 {
		return true
	}
	for _, a := range addrs {
		if isPrivateOrReservedAddr(a) {
			return true
		}
	}
	return false
}

func isProtectedOutboundKey(k string) bool {
	switch strings.ToLower(strings.TrimSpace(k)) {
	case "api_base", "account_base", "web_api_base", "login_api_base", "external_share_url",
		"proxyurl", "proxy_url", "aibaseurl", "ai_base_url", "metaaibaseurl", "meta_ai_base_url",
		"metaaiproxyurl", "meta_ai_proxy_url", "metaaiuseproxy", "meta_ai_use_proxy",
		"metaaitranslateenabled", "meta_ai_translate_enabled",
		"metaaiscrapeenabled", "meta_ai_scrape_enabled",
		"metaaisubreviewenabled", "meta_ai_sub_review_enabled",
		"metaaitimeoutsec", "meta_ai_timeout_sec",
		"aifallback", "ai_fallback", "useai", "use_ai", "aiscrape", "ai_scrape",
		"aimodel", "ai_model", "metaaimodel", "meta_ai_model",
		"custombase", "custom_base", "overrideserver", "override_server",
		"tmdbapikey", "tmdb_api_key", "bangumitoken", "bangumi_token",
		"tmdbapibaseurl", "tmdb_api_base_url", "tmdbimgbaseurl", "tmdb_img_base_url",
		"fanartapikey", "fanart_api_key", "metaaiapikey", "meta_ai_api_key", "aiapikey", "ai_api_key",
		"webhookurl", "webhook_url", "webhookurls", "webhook_urls", "notifywebhookurl", "notify_webhook_url",
		"notifymuseurl", "notify_muse_url", "tgbridgeurl", "tg_bridge_url",
		"tgbridgetoken", "tg_bridge_token", "tgingestsecret", "tg_ingest_secret",
		"cfsolverurl", "cf_solver_url",
		"cookie", "password", "mirrorurl", "mirror_url",
		"refresh_token", "refreshtoken", "web_auth_token", "webauthtoken",
		"client_secret", "clientsecret", "access_token", "accesstoken",
		"allow_upload", "allowupload", "share_mode", "sharemode", "auth_mode", "authmode",
		"autounlock", "auto_unlock", "maxunlockpoints", "max_unlock_points",
		"clearcookie", "clear_cookie", "username", "useragent", "user_agent",
		"host", "endpoint", "baseurl", "base_url", "url", "upstream", "token":
		return true
	}
	return false
}

func findPrevKeyCI(prev map[string]any, key string) (string, bool) {
	if prev == nil {
		return "", false
	}
	for pk, pv := range prev {
		if strings.EqualFold(pk, key) {
			if pv == nil {
				return "", true
			}
			return strings.TrimSpace(fmt.Sprint(pv)), true
		}
	}
	return "", false
}

func validateSafeExtraForAI(cur, prev map[string]any) error {
	return validateSafeMapForAI(cur, prev, "云盘或插件地址")
}

func validateSafePluginMapForAI(cur, prev map[string]any) error {
	return validateSafeMapForAI(cur, prev, "出站代理或端点")
}

func isExtraProtectedStorageKey(k string) bool {
	switch strings.ToLower(strings.TrimSpace(k)) {
	case "allow_upload", "auth_mode", "share_mode":
		return true
	}
	return isProtectedOutboundKey(k)
}

// preserveProtectedKeysForAI backfills protected outbound/storage keys omitted by an AI patch
// so omitting a key never silently erases or resets an existing protected configuration.
func preserveProtectedKeysForAI(cur, prev map[string]any, includeStorageMode bool) {
	if cur == nil || prev == nil {
		return
	}
	for pk, pv := range prev {
		var curKey string
		found := false
		for ck := range cur {
			if strings.EqualFold(ck, pk) {
				curKey = ck
				found = true
				break
			}
		}
		if pm, isMap := pv.(map[string]any); isMap {
			if found {
				if cm, ok := cur[curKey].(map[string]any); ok {
					preserveProtectedKeysForAI(cm, pm, includeStorageMode)
				}
			}
			continue
		}
		protected := isProtectedOutboundKey(pk)
		if includeStorageMode {
			protected = isExtraProtectedStorageKey(pk)
		}
		if !protected || found || pv == nil {
			continue
		}
		if s, ok := pv.(string); ok && strings.TrimSpace(s) == "" {
			continue
		}
		cur[pk] = pv
	}
}

func preserveRewritePluginKeysForAI(cur, prev map[string]any) {
	if cur == nil || prev == nil {
		return
	}
	for _, k := range []string{"from", "to", "regex"} {
		found := false
		for ck := range cur {
			if strings.EqualFold(ck, k) {
				found = true
				break
			}
		}
		if found {
			continue
		}
		for pk, pv := range prev {
			if strings.EqualFold(pk, k) && pv != nil {
				cur[k] = pv
				break
			}
		}
	}
}

func validateSafeMapForAI(cur, prev map[string]any, label string) error {
	for k, v := range cur {
		if sub, ok := v.(map[string]any); ok {
			if isProtectedOutboundKey(k) {
				return fmt.Errorf("安全保护：禁止 AI 客户端以对象类型覆写%s（%s）", label, k)
			}
			var prevSub map[string]any
			if prev != nil {
				for pk, pv := range prev {
					if strings.EqualFold(pk, k) {
						if pm, ok2 := pv.(map[string]any); ok2 {
							prevSub = pm
						}
						break
					}
				}
			}
			if err := validateSafeMapForAI(sub, prevSub, label); err != nil {
				return err
			}
			continue
		}
		if arr, ok := v.([]any); ok {
			var prevArr []any
			if prev != nil {
				for pk, pv := range prev {
					if strings.EqualFold(pk, k) {
						switch typed := pv.(type) {
						case []any:
							prevArr = typed
						case []string:
							prevArr = make([]any, len(typed))
							for idx, s := range typed {
								prevArr[idx] = s
							}
						}
						break
					}
				}
			}
			if isProtectedOutboundKey(k) {
				if !strings.EqualFold(k, "webhookurls") && !strings.EqualFold(k, "webhook_urls") {
					return fmt.Errorf("安全保护：禁止 AI 客户端以数组类型覆写%s（%s）", label, k)
				}
				if len(arr) != len(prevArr) {
					return fmt.Errorf("安全保护：禁止 AI 客户端清空或增删%s（%s）", label, k)
				}
				for i, elem := range arr {
					s, ok := elem.(string)
					if !ok || strings.TrimSpace(s) == "" {
						return fmt.Errorf("安全保护：禁止 AI 客户端破坏或置空%s（%s）", label, k)
					}
					ps, pok := prevArr[i].(string)
					if !pok || strings.TrimSpace(ps) == "" {
						return fmt.Errorf("安全保护：禁止 AI 客户端修改或注入%s（%s）", label, k)
					}
					ns, nps := strings.TrimSpace(s), strings.TrimSpace(ps)
					if ns != nps && ns != store.SanitizeURLSecrets(nps) && ns != store.SanitizeEndpointURL(nps) {
						return fmt.Errorf("安全保护：禁止 AI 客户端修改或注入%s（%s）", label, k)
					}
				}
				continue
			}
			if err := validateSafeSliceForAI(arr, prevArr, label, k); err != nil {
				return err
			}
			continue
		}
		if !isProtectedOutboundKey(k) {
			continue
		}
		nextVal := ""
		if v != nil {
			nextVal = strings.TrimSpace(fmt.Sprint(v))
		}
		prevVal, _ := findPrevKeyCI(prev, k)
		if nextVal == "" {
			if prevVal != "" {
				return fmt.Errorf("安全保护：禁止 AI 客户端清空或修改%s（%s）", label, k)
			}
			continue
		}
		if prevVal != "" && (nextVal == prevVal || nextVal == store.SanitizeURLSecrets(prevVal) || nextVal == store.SanitizeEndpointURL(prevVal)) {
			continue
		}
		return fmt.Errorf("安全保护：禁止 AI 客户端修改或注入%s（%s）", label, k)
	}
	return nil
}

func validateSafeSliceForAI(cur, prev []any, label, key string) error {
	for i, elem := range cur {
		if sub, ok := elem.(map[string]any); ok {
			var prevSub map[string]any
			if i < len(prev) {
				if pm, ok2 := prev[i].(map[string]any); ok2 {
					prevSub = pm
				}
			}
			if err := validateSafeMapForAI(sub, prevSub, label); err != nil {
				return err
			}
		} else if nested, ok := elem.([]any); ok {
			var prevNested []any
			if i < len(prev) {
				if pa, ok2 := prev[i].([]any); ok2 {
					prevNested = pa
				}
			}
			if err := validateSafeSliceForAI(nested, prevNested, label, key); err != nil {
				return err
			}
		} else if isProtectedOutboundKey(key) && elem != nil {
			s := strings.TrimSpace(fmt.Sprint(elem))
			if s != "" {
				matched := false
				if i < len(prev) && prev[i] != nil {
					ps := strings.TrimSpace(fmt.Sprint(prev[i]))
					if ps != "" && (s == ps || s == store.SanitizeURLSecrets(ps) || s == store.SanitizeEndpointURL(ps)) {
						matched = true
					}
				}
				if !matched {
					return fmt.Errorf("安全保护：禁止 AI 客户端修改或注入%s（%s）", label, key)
				}
			}
		}
	}
	return nil
}

func isRewritePluginID(id string) bool {
	return strings.EqualFold(strings.TrimSpace(id), "ext_rewrite") || strings.EqualFold(strings.TrimSpace(id), "strm_rewrite")
}

func normalizeRewriteVal(v any) string {
	if v == nil {
		return ""
	}
	return strings.TrimSpace(fmt.Sprint(v))
}

func validateRewritePluginForAI(curEnabled, prevEnabled bool, curCfg, prevCfg map[string]any) error {
	if curEnabled && !prevEnabled {
		return fmt.Errorf("安全保护：禁止 AI 客户端启用 STRM 内容替换规则")
	}
	for _, k := range []string{"from", "to", "regex"} {
		for ck, cv := range curCfg {
			if !strings.EqualFold(ck, k) {
				continue
			}
			prevVal, _ := findPrevKeyCI(prevCfg, k)
			nextVal := normalizeRewriteVal(cv)
			if k == "regex" {
				if nextVal == "" {
					nextVal = "false"
				}
				if prevVal == "" {
					prevVal = "false"
				}
			}
			if nextVal != prevVal {
				return fmt.Errorf("安全保护：禁止 AI 客户端修改或注入 STRM 内容替换规则（%s）", k)
			}
		}
	}
	return nil
}

func checkStrmFormatDirectForAI(curFmt, prevFmt string) error {
	if strings.EqualFold(strings.TrimSpace(curFmt), "direct") && !strings.EqualFold(strings.TrimSpace(prevFmt), "direct") {
		return fmt.Errorf("安全保护：禁止 AI 客户端将 STRM 模式设为原始直链（direct）")
	}
	return nil
}

func (s *Server) validatePipelineOutboundForAI(in store.Pipeline, prev *store.Pipeline, sys store.SystemSettings) error {
	prevFmt := ""
	if prev != nil {
		prevFmt = prev.Strm.Format
	}
	if err := checkStrmFormatDirectForAI(in.Strm.Format, prevFmt); err != nil {
		return err
	}
	checkStrmField := func(fieldName, nextVal, prevVal string) error {
		nv := strings.TrimSpace(nextVal)
		pv := strings.TrimSpace(prevVal)
		if nv == "" && pv == "" {
			return nil
		}
		if pv != "" && (nv == pv || nv == store.SanitizeURLSecrets(pv) || nv == store.SanitizeEndpointURL(pv)) {
			return nil
		}
		return fmt.Errorf("安全保护：禁止 AI 客户端修改或注入 STRM 地址（%s）", fieldName)
	}
	prevCustom, prevOverride := "", ""
	if prev != nil {
		prevCustom = prev.Strm.CustomBase
		prevOverride = prev.Strm.OverrideServer
	}
	if err := checkStrmField("strm.customBase", in.Strm.CustomBase, prevCustom); err != nil {
		return err
	}
	if err := checkStrmField("strm.overrideServer", in.Strm.OverrideServer, prevOverride); err != nil {
		return err
	}
	defaultPrev := func(plugID string) map[string]any {
		out := map[string]any{}
		if prev != nil && prev.PluginOverrides != nil {
			for k, v := range prev.PluginOverrides[plugID] {
				out[k] = v
			}
		}
		if strings.EqualFold(plugID, "ext_scrape") || strings.EqualFold(plugID, "ext_meta_tmdb") {
			if out["proxyUrl"] == nil && sys.ProxyURL != "" && strings.EqualFold(plugID, "ext_scrape") {
				out["proxyUrl"] = sys.ProxyURL
			}
			if out["tmdbApiBaseUrl"] == nil && sys.TmdbAPIBaseURL != "" {
				out["tmdbApiBaseUrl"] = sys.TmdbAPIBaseURL
			}
			if out["tmdbImgBaseUrl"] == nil && sys.TmdbImgBaseURL != "" {
				out["tmdbImgBaseUrl"] = sys.TmdbImgBaseURL
			}
		}
		if strings.EqualFold(plugID, "ext_meta_tmdb") && out["tmdbApiKey"] == nil && sys.TmdbAPIKey != "" {
			out["tmdbApiKey"] = sys.TmdbAPIKey
		}
		if strings.EqualFold(plugID, "ext_meta_bangumi") && out["bangumiToken"] == nil && sys.BangumiToken != "" {
			out["bangumiToken"] = sys.BangumiToken
		}
		if strings.EqualFold(plugID, "ext_meta_fanart") && out["fanartApiKey"] == nil && sys.FanartAPIKey != "" {
			out["fanartApiKey"] = sys.FanartAPIKey
		}
		if strings.EqualFold(plugID, "ext_zh") && out["aiBaseUrl"] == nil && sys.MetaAIBaseURL != "" {
			out["aiBaseUrl"] = sys.MetaAIBaseURL
		}
		return out
	}

	for plugID, cfg := range in.PluginOverrides {
		dp := defaultPrev(plugID)
		if isRewritePluginID(plugID) {
			prevEn := false
			if pv, ok := findPrevKeyCI(dp, "enabled"); ok {
				prevEn = strings.EqualFold(pv, "true")
			}
			curEn := false
			if cv, ok := findPrevKeyCI(cfg, "enabled"); ok {
				curEn = strings.EqualFold(cv, "true")
			}
			if err := validateRewritePluginForAI(curEn, prevEn, cfg, dp); err != nil {
				return err
			}
		}
		if err := validateSafePluginMapForAI(cfg, dp); err != nil {
			return err
		}
	}
	prevModByID := make(map[string]map[string]any)
	prevModEnByID := make(map[string]bool)
	if prev != nil {
		for _, m := range prev.Modules {
			if m.ID != "" {
				prevModByID[m.ID] = m.Config
				prevModEnByID[m.ID] = m.Enabled
			}
		}
	}
	for _, m := range in.Modules {
		if m.Type == "strm_rewrite" {
			if err := validateRewritePluginForAI(m.Enabled, prevModEnByID[m.ID], m.Config, prevModByID[m.ID]); err != nil {
				return err
			}
		}
		if m.Type == "strm_gen" {
			curF, _ := findPrevKeyCI(m.Config, "format")
			prevF, _ := findPrevKeyCI(prevModByID[m.ID], "format")
			if err := checkStrmFormatDirectForAI(curF, prevF); err != nil {
				return err
			}
		}
		if len(m.Config) > 0 {
			if err := validateSafePluginMapForAI(m.Config, prevModByID[m.ID]); err != nil {
				return err
			}
		}
	}
	if in.Workflow != nil {
		prevNodeByID := make(map[string]map[string]any)
		prevModifierByID := make(map[string]map[string]any)
		prevModifierEnByID := make(map[string]bool)
		if prev != nil && prev.Workflow != nil {
			for _, pn := range prev.Workflow.Nodes {
				if pn.ID != "" {
					prevNodeByID[pn.ID] = pn.Config
				}
				for _, pm := range pn.Modifiers {
					if pm.ID != "" {
						mk := pn.ID + "\x00" + pm.ID
						prevModifierByID[mk] = pm.Config
						prevModifierEnByID[mk] = pm.Enabled
					}
				}
			}
		}
		seenNodeIDs := make(map[string]bool, len(in.Workflow.Nodes))
		for _, n := range in.Workflow.Nodes {
			if n.ID != "" {
				if seenNodeIDs[n.ID] {
					return fmt.Errorf("AI 安全限制：工作流包含重复节点 ID %q", n.ID)
				}
				seenNodeIDs[n.ID] = true
			}
			base := map[string]any{}
			for k, v := range prevNodeByID[n.ID] {
				base[k] = v
			}
			if n.Type == "strm_gen" {
				curF, _ := findPrevKeyCI(n.Config, "format")
				prevF, _ := findPrevKeyCI(base, "format")
				if err := checkStrmFormatDirectForAI(curF, prevF); err != nil {
					return err
				}
			}
			if n.Type == "metadata_scrape" && base["proxyUrl"] == nil && sys.ProxyURL != "" {
				base["proxyUrl"] = sys.ProxyURL
			}
			if n.Type == "metadata_zh" && base["aiBaseUrl"] == nil && sys.MetaAIBaseURL != "" {
				base["aiBaseUrl"] = sys.MetaAIBaseURL
			}
			if len(n.Config) > 0 {
				if err := validateSafePluginMapForAI(n.Config, base); err != nil {
					return err
				}
			}
			seenModIDs := make(map[string]bool, len(n.Modifiers))
			for _, md := range n.Modifiers {
				if md.ID != "" {
					if seenModIDs[md.ID] {
						return fmt.Errorf("AI 安全限制：节点 %q 包含重复挂件 ID %q", n.ID, md.ID)
					}
					seenModIDs[md.ID] = true
				}
				mk := n.ID + "\x00" + md.ID
				if md.Type == "strm_rewrite" {
					if err := validateRewritePluginForAI(md.Enabled, prevModifierEnByID[mk], md.Config, prevModifierByID[mk]); err != nil {
						return err
					}
					if md.Config != nil {
						preserveRewritePluginKeysForAI(md.Config, prevModifierByID[mk])
					}
				}
				if len(md.Config) > 0 {
					if err := validateSafePluginMapForAI(md.Config, prevModifierByID[mk]); err != nil {
						return err
					}
				}
			}
		}
	}
	return nil
}

func principalHasPerm(p bus.Principal, want string) bool {
	for _, perm := range p.Perms {
		if perm == want {
			return true
		}
	}
	return false
}

// validatePipelineSafetyAndCleanForAI blocks AI callers from weakening safety guardrails
// or enabling destructive sync/cleanup modes without PermClean.
func validatePipelineSafetyAndCleanForAI(in store.Pipeline, prev *store.Pipeline, sys store.SystemSettings, hasClean bool) error {
	sysDefaults := store.SafetyOptions{
		BlockOnError:      sys.DefaultBlockOnError,
		BlockFlatConflict: sys.DefaultBlockFlatConflict,
		MaxDeletePct:      sys.DefaultMaxDeletePct,
		MinFileCount:      sys.DefaultMinFileCount,
		GraceRuns:         sys.DefaultGraceRuns,
	}
	base := sysDefaults
	if prev != nil && prev.Safety.Override {
		base = prev.Safety
	}
	effectiveIn := in.Safety
	if !in.Safety.Override {
		effectiveIn = sysDefaults
	}
	if in.Safety.Override && !in.Safety.BlockOnError {
		return fmt.Errorf("安全保护：禁止 AI 客户端关闭出错拦截（safety.blockOnError）")
	}
	if base.BlockOnError && !effectiveIn.BlockOnError {
		return fmt.Errorf("安全保护：禁止 AI 客户端通过关闭 override 削弱出错拦截（safety.blockOnError）")
	}
	if base.BlockFlatConflict && !effectiveIn.BlockFlatConflict {
		return fmt.Errorf("安全保护：禁止 AI 客户端关闭扁平冲突拦截（safety.blockFlatConflict）")
	}
	if base.MaxDeletePct > 0 && (effectiveIn.MaxDeletePct <= 0 || effectiveIn.MaxDeletePct > base.MaxDeletePct) {
		return fmt.Errorf("安全保护：禁止 AI 客户端关闭或调高最大删除比例上限（safety.maxDeletePct）")
	}
	if base.GraceRuns > 0 && effectiveIn.GraceRuns < base.GraceRuns {
		return fmt.Errorf("安全保护：禁止 AI 客户端缩短删除宽限轮次（safety.graceRuns）")
	}
	if base.MinFileCount > 0 && effectiveIn.MinFileCount < base.MinFileCount {
		return fmt.Errorf("安全保护：禁止 AI 客户端降低最小文件数护栏（safety.minFileCount）")
	}
	checkForceNonEmpty := func(cfg map[string]any) error {
		if cfg == nil {
			return nil
		}
		if v, ok := findPrevKeyCI(cfg, "forceRemoveNonEmpty"); ok && strings.EqualFold(v, "true") {
			return fmt.Errorf("安全保护：禁止 AI 客户端开启 forceRemoveNonEmpty")
		}
		return nil
	}
	if in.Backup.ForceRemoveNonEmpty && (prev == nil || !prev.Backup.ForceRemoveNonEmpty) {
		return fmt.Errorf("安全保护：禁止 AI 客户端开启 backup.forceRemoveNonEmpty")
	}
	isSyncMode := func(mode string) bool {
		return strings.EqualFold(strings.TrimSpace(mode), "sync")
	}
	if !hasClean {
		prevClean := prev != nil && prev.Backup.CleanEnabled
		if in.Backup.CleanEnabled && !prevClean {
			return fmt.Errorf("权限不足：开启源文件清理（backup.cleanEnabled）需要 clean 权限")
		}
		prevStrmSync := prev != nil && isSyncMode(prev.Strm.UpdateMode)
		if isSyncMode(in.Strm.UpdateMode) && !prevStrmSync {
			return fmt.Errorf("权限不足：启用 STRM 同步删除模式（strm.updateMode=sync）需要 clean 权限")
		}
		prevDelLocal := prev != nil && prev.Strm.SyncDeleteLocal
		if in.Strm.SyncDeleteLocal && !prevDelLocal {
			return fmt.Errorf("权限不足：开启 strm.syncDeleteLocal 需要 clean 权限")
		}
		prevDelCloud := prev != nil && prev.Strm.SyncDeleteCloud
		if in.Strm.SyncDeleteCloud && !prevDelCloud {
			return fmt.Errorf("权限不足：开启 strm.syncDeleteCloud 需要 clean 权限")
		}
	}
	prevModByID := map[string]store.TaskModule{}
	if prev != nil {
		for _, pm := range prev.Modules {
			if pm.ID != "" {
				prevModByID[pm.ID] = pm
			}
		}
	}
	for _, m := range in.Modules {
		if m.Type == "source_cleanup" {
			if err := checkForceNonEmpty(m.Config); err != nil {
				return err
			}
			if !hasClean && m.Enabled {
				pm, ok := prevModByID[m.ID]
				if !ok || !pm.Enabled {
					return fmt.Errorf("权限不足：启用源文件清理（source_cleanup）需要 clean 权限")
				}
			}
		}
		if (m.Type == "file_sync" || m.Type == "strm_gen") && !hasClean {
			um, _ := findPrevKeyCI(m.Config, "updateMode")
			if isSyncMode(um) {
				pm, ok := prevModByID[m.ID]
				pum, _ := findPrevKeyCI(pm.Config, "updateMode")
				if !ok || !isSyncMode(pum) {
					return fmt.Errorf("权限不足：将 %s 设为 sync 模式需要 clean 权限", m.Type)
				}
			}
		}
	}
	if in.Workflow != nil {
		prevNodes := map[string]store.WorkflowNode{}
		prevMods := map[string]store.WorkflowModifier{}
		if prev != nil && prev.Workflow != nil {
			for _, pn := range prev.Workflow.Nodes {
				if pn.ID != "" {
					prevNodes[pn.ID] = pn
				}
				for _, pm := range pn.Modifiers {
					if pm.ID != "" {
						prevMods[pn.ID+"\x00"+pm.ID] = pm
					}
				}
			}
		}
		for _, n := range in.Workflow.Nodes {
			if (n.Type == "file_sync" || n.Type == "strm_gen") && !hasClean {
				um, _ := findPrevKeyCI(n.Config, "updateMode")
				if isSyncMode(um) {
					pn, ok := prevNodes[n.ID]
					pum, _ := findPrevKeyCI(pn.Config, "updateMode")
					if !ok || !isSyncMode(pum) {
						return fmt.Errorf("权限不足：将 %s 节点设为 sync 模式需要 clean 权限", n.Type)
					}
				}
			}
			for _, md := range n.Modifiers {
				if md.Type == "source_cleanup" {
					if err := checkForceNonEmpty(md.Config); err != nil {
						return err
					}
					if !hasClean && md.Enabled {
						pm, ok := prevMods[n.ID+"\x00"+md.ID]
						if !ok || !pm.Enabled {
							return fmt.Errorf("权限不足：启用源文件清理挂件（source_cleanup）需要 clean 权限")
						}
					}
				}
			}
		}
	}
	return nil
}
