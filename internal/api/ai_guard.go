package api

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"strings"
	"time"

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

func isPrivateOrReservedIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return true
	}
	return isPrivateOrReservedAddr(addr)
}

func isProtectedOutboundKey(k string) bool {
	switch strings.ToLower(strings.TrimSpace(k)) {
	case "api_base", "account_base", "web_api_base", "login_api_base", "external_share_url",
		"proxyurl", "proxy_url", "aibaseurl", "ai_base_url",
		"custombase", "custom_base", "overrideserver", "override_server",
		"tmdbapikey", "tmdb_api_key", "bangumitoken", "bangumi_token",
		"fanartapikey", "fanart_api_key", "metaaiapikey", "meta_ai_api_key", "aiapikey", "ai_api_key",
		"webhookurl", "webhook_url", "webhookurls", "notifywebhookurl", "notify_webhook_url",
		"notifymuseurl", "notify_muse_url", "tgbridgeurl", "tg_bridge_url",
		"host", "endpoint", "baseurl", "base_url", "url", "upstream":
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

func validateSafeMapForAI(cur, prev map[string]any, label string) error {
	for k, v := range cur {
		if sub, ok := v.(map[string]any); ok {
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
						if pa, ok2 := pv.([]any); ok2 {
							prevArr = pa
						}
						break
					}
				}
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

func (s *Server) validatePipelineOutboundForAI(in store.Pipeline, prev *store.Pipeline, sys store.SystemSettings) error {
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
		if strings.EqualFold(plugID, "ext_scrape") && out["proxyUrl"] == nil && sys.ProxyURL != "" {
			out["proxyUrl"] = sys.ProxyURL
		}
		if strings.EqualFold(plugID, "ext_zh") && out["aiBaseUrl"] == nil && sys.MetaAIBaseURL != "" {
			out["aiBaseUrl"] = sys.MetaAIBaseURL
		}
		return out
	}

	for plugID, cfg := range in.PluginOverrides {
		if err := validateSafePluginMapForAI(cfg, defaultPrev(plugID)); err != nil {
			return err
		}
	}
	prevModByID := make(map[string]map[string]any)
	if prev != nil {
		for _, m := range prev.Modules {
			if m.ID != "" {
				prevModByID[m.ID] = m.Config
			}
		}
	}
	for _, m := range in.Modules {
		if len(m.Config) > 0 {
			if err := validateSafePluginMapForAI(m.Config, prevModByID[m.ID]); err != nil {
				return err
			}
		}
	}
	if in.Workflow != nil {
		prevNodeByID := make(map[string]map[string]any)
		prevModifierByID := make(map[string]map[string]any)
		if prev != nil && prev.Workflow != nil {
			for _, pn := range prev.Workflow.Nodes {
				if pn.ID != "" {
					prevNodeByID[pn.ID] = pn.Config
				}
				for _, pm := range pn.Modifiers {
					if pm.ID != "" {
						prevModifierByID[pm.ID] = pm.Config
					}
				}
			}
		}
		for _, n := range in.Workflow.Nodes {
			base := map[string]any{}
			for k, v := range prevNodeByID[n.ID] {
				base[k] = v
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
			for _, md := range n.Modifiers {
				if len(md.Config) > 0 {
					if err := validateSafePluginMapForAI(md.Config, prevModifierByID[md.ID]); err != nil {
						return err
					}
				}
			}
		}
	}
	return nil
}
