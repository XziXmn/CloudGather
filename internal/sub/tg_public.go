// Public Telegram channel scraper modeled after fish2018/pansou (service/search_service.go,
// util/parser_util.go) and jiangrui1994/CloudSaver (backend/src/services/Searcher.ts).
package sub

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/html"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

// TGPublicMessage represents one parsed post from https://t.me/s/<channel>.
type TGPublicMessage struct {
	ChatRef string `json:"chatRef"`
	MsgID   string `json:"msgId"`
	Text    string `json:"text"`
	DateISO string `json:"date"`
}

func tgChannelSharerLabel(title, chatRef string) string {
	if t := cleanSharerName(title); t != "" {
		return t
	}
	if slug := NormalizeTGChannelSlug(chatRef); slug != "" {
		return cleanSharerName("@" + slug)
	}
	return ""
}

// NormalizeTGChannelSlug strips leading @ and t.me URL prefixes (case-insensitive) to return a clean channel username.
func NormalizeTGChannelSlug(chatRef string) string {
	s := strings.TrimSpace(chatRef)
	if s == "" {
		return ""
	}
	low := strings.ToLower(s)
	for _, pfx := range []string{
		"https://www.t.me/s/", "http://www.t.me/s/",
		"https://t.me/s/", "http://t.me/s/",
		"https://www.t.me/", "http://www.t.me/",
		"https://t.me/", "http://t.me/",
		"www.t.me/s/", "t.me/s/",
		"www.t.me/", "t.me/",
	} {
		if strings.HasPrefix(low, pfx) {
			s = s[len(pfx):]
			break
		}
	}
	s = strings.TrimPrefix(s, "@")
	if idx := strings.IndexAny(s, "?/#"); idx >= 0 {
		s = s[:idx]
	}
	return strings.TrimSpace(s)
}

func buildPublicChannelURL(baseURL, chatRef, keyword, beforeID string) (string, error) {
	base := strings.TrimRight(normalizeHTTPBase(baseURL), "/")
	if base == "" {
		base = "https://t.me/s"
	}
	slug := NormalizeTGChannelSlug(chatRef)
	if slug == "" {
		return "", fmt.Errorf("无效的频道 ID：%s", chatRef)
	}
	q := url.Values{}
	if kw := strings.TrimSpace(keyword); kw != "" {
		q.Set("q", kw)
	}
	if b := strings.TrimSpace(beforeID); b != "" {
		q.Set("before", b)
	}
	target := base + "/" + url.PathEscape(slug)
	if enc := q.Encode(); enc != "" {
		target += "?" + enc
	}
	return target, nil
}

// ParsePublicTGHTML extracts messages and the pagination "before" cursor from a t.me/s/ HTML page.
func ParsePublicTGHTML(body []byte, fallbackChat string) ([]TGPublicMessage, string, error) {
	doc, err := parseHTMLDoc(body)
	if err != nil {
		return nil, "", err
	}
	slug := NormalizeTGChannelSlug(fallbackChat)
	msgNodes := findNodes(doc, func(n *html.Node) bool {
		return n.Type == html.ElementNode && hasClass(n, "tgme_widget_message")
	})
	var out []TGPublicMessage
	seen := make(map[string]bool)
	for _, node := range msgNodes {
		postAttr := strings.TrimSpace(attrVal(node, "data-post"))
		if postAttr == "" {
			continue
		}
		chatRef := slug
		msgID := postAttr
		if parts := strings.SplitN(postAttr, "/", 2); len(parts) == 2 {
			chatRef = strings.TrimSpace(parts[0])
			msgID = strings.TrimSpace(parts[1])
		}
		if msgID == "" || seen[chatRef+"/"+msgID] {
			continue
		}
		seen[chatRef+"/"+msgID] = true

		textNode := findFirstNode(node, func(n *html.Node) bool {
			return n.Type == html.ElementNode && hasClass(n, "tgme_widget_message_text")
		})
		text := ""
		var links []string
		if textNode != nil {
			text = innerText(textNode, true)
			links = extractAnchors(textNode)
		}
		// Also scan the whole message widget for button / preview links that hold share URLs.
		for _, lnk := range extractAnchors(node) {
			links = append(links, lnk)
		}
		var sb strings.Builder
		sb.WriteString(text)
		seenLink := make(map[string]bool)
		for _, lnk := range links {
			low := strings.ToLower(lnk)
			if strings.Contains(low, "://t.me/") || strings.HasPrefix(low, "tg://") {
				continue
			}
			if seenLink[lnk] || strings.Contains(text, lnk) {
				continue
			}
			seenLink[lnk] = true
			if sb.Len() > 0 {
				sb.WriteByte('\n')
			}
			sb.WriteString(lnk)
		}
		finalText := strings.TrimSpace(sb.String())
		if finalText == "" {
			continue
		}
		dateISO := ""
		if timeNode := findFirstNode(node, func(n *html.Node) bool {
			return n.Type == html.ElementNode && strings.EqualFold(n.Data, "time") && attrVal(n, "datetime") != ""
		}); timeNode != nil {
			dateISO = strings.TrimSpace(attrVal(timeNode, "datetime"))
		}
		ref := chatRef
		if !strings.HasPrefix(ref, "@") && ref != "" {
			ref = "@" + ref
		}
		out = append(out, TGPublicMessage{
			ChatRef: ref,
			MsgID:   msgID,
			Text:    finalText,
			DateISO: dateISO,
		})
	}
	nextBefore := ""
	if moreNode := findFirstNode(doc, func(n *html.Node) bool {
		return n.Type == html.ElementNode && hasClass(n, "tme_messages_more") && attrVal(n, "data-before") != ""
	}); moreNode != nil {
		nextBefore = strings.TrimSpace(attrVal(moreNode, "data-before"))
	} else {
		for _, a := range findNodes(doc, func(n *html.Node) bool {
			return n.Type == html.ElementNode && strings.EqualFold(n.Data, "a") && strings.Contains(attrVal(n, "href"), "before=")
		}) {
			if u, perr := url.Parse(attrVal(a, "href")); perr == nil {
				if b := strings.TrimSpace(u.Query().Get("before")); b != "" {
					nextBefore = b
					break
				}
			}
		}
	}
	return out, nextBefore, nil
}

// FetchPublicChannelMessages retrieves one page of public messages from t.me/s/<channel>.
func FetchPublicChannelMessages(ctx context.Context, client *http.Client, baseURL, chatRef, keyword, beforeID string) ([]TGPublicMessage, string, error) {
	target, err := buildPublicChannelURL(baseURL, chatRef, keyword, beforeID)
	if err != nil {
		return nil, "", err
	}
	body, status, err := siteGET(ctx, client, target, normalizeHTTPBase(baseURL)+"/", defaultSiteMaxBodySize)
	if err != nil {
		return nil, "", err
	}
	if status != http.StatusOK {
		return nil, "", fmt.Errorf("TG 公开页返回 HTTP %d", status)
	}
	return ParsePublicTGHTML(body, chatRef)
}

func parseMsgCursorID(cursor string) int64 {
	s := strings.TrimSpace(cursor)
	s = strings.TrimPrefix(s, "msg:")
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n < 0 {
		return 0
	}
	return n
}

// PollPublicChannels fetches latest posts from enabled public TG channels and forwards new items
// (strictly newer than each channel's stored watermark) to onMessage (typically Engine.IngestTGMessage).
func PollPublicChannels(ctx context.Context, db *store.DB, onMessage func(ctx context.Context, chatRef, msgID, text string) error) (int, int, error) {
	cfg := resolveSiteConfig(db, "ext_src_tg", "https://t.me/s", true, 1, 20)
	if !cfg.Enabled {
		return 0, 0, nil
	}
	mode := resolveTGMode(cfg, db)
	if mode != "public_web" {
		return 0, 0, nil
	}
	channels, err := db.ListTGSourceChannels(true)
	if err != nil || len(channels) == 0 {
		return 0, 0, err
	}
	client, err := newSiteHTTPClient(cfg.effectiveProxy(), time.Duration(cfg.TimeoutSec)*time.Second, false)
	if err != nil {
		return 0, 0, err
	}
	polled := 0
	newPosts := 0
	for _, ch := range channels {
		if ctx.Err() != nil {
			break
		}
		polled++
		lastID := parseMsgCursorID(ch.LastCursorISO)
		nowISO := time.Now().UTC().Format(time.RFC3339)
		resuming := strings.TrimSpace(ch.BackfillBeforeID) != "" && lastID > 0
		startBefore := ""
		pendingHigh := ch.BackfillHighID
		if resuming {
			startBefore = strings.TrimSpace(ch.BackfillBeforeID)
		}
		chCtx, cancel := context.WithTimeout(ctx, time.Duration(cfg.TimeoutSec)*time.Second)
		msgs, nextBefore, ferr := FetchPublicChannelMessages(chCtx, client, cfg.BaseURL, ch.ChatRef, "", startBefore)
		cancel()
		if ferr != nil {
			_ = db.UpdateTGChannelBackfillState(ch.ID, ch.BackfillBeforeID, ch.BackfillHighID, "", nowISO, store.SanitizeURLSecrets(ferr.Error()))
			continue
		}
		seenMsgID := make(map[string]bool, len(msgs))
		minPageID := int64(0)
		var maxID int64
		for _, m := range msgs {
			seenMsgID[m.MsgID] = true
			if id := parseMsgCursorID(m.MsgID); id > 0 {
				if minPageID == 0 || id < minPageID {
					minPageID = id
				}
				if id > maxID {
					maxID = id
				}
			}
		}
		if maxID > pendingHigh {
			pendingHigh = maxID
		}
		backfillIncomplete := false
		pageFetchErr := false
		curBefore := nextBefore
		// Backfill burst posts (up to 5 pages total per poll round) using persistent cursor continuation.
		if lastID > 0 && len(msgs) > 0 && curBefore != "" && minPageID > lastID {
			pagesFetched := 0
			for page := 0; page < 4 && curBefore != "" && minPageID > lastID; page++ {
				pCtx, pCancel := context.WithTimeout(ctx, time.Duration(cfg.TimeoutSec)*time.Second)
				more, nb, merr := FetchPublicChannelMessages(pCtx, client, cfg.BaseURL, ch.ChatRef, "", curBefore)
				pCancel()
				if merr != nil {
					pageFetchErr = true
					backfillIncomplete = true
					break
				}
				if len(more) == 0 {
					curBefore = ""
					break
				}
				pagesFetched++
				added := 0
				for _, m := range more {
					if seenMsgID[m.MsgID] {
						continue
					}
					seenMsgID[m.MsgID] = true
					msgs = append(msgs, m)
					added++
					if id := parseMsgCursorID(m.MsgID); id > 0 {
						if minPageID == 0 || id < minPageID {
							minPageID = id
						}
						if id > maxID {
							maxID = id
						}
					}
				}
				if maxID > pendingHigh {
					pendingHigh = maxID
				}
				if added == 0 || nb == curBefore {
					curBefore = ""
					break
				}
				curBefore = nb
			}
			if pagesFetched == 4 && curBefore != "" && minPageID > lastID {
				backfillIncomplete = true
			}
		} else if resuming && minPageID > lastID && curBefore == "" {
			// Reached oldest available page while resuming.
			backfillIncomplete = false
		}
		directCandCount := 0
		botRedirectCount := 0
		for _, m := range msgs {
			if len(ParseTGMessage(m.ChatRef, m.MsgID, m.Text)) > 0 {
				directCandCount++
			} else if strings.Contains(strings.ToLower(m.Text), "bot?start=") {
				botRedirectCount++
			}
		}
		const botRedirectHint = "该频道使用 Bot 跳转隐藏链接，暂不支持自动提取直链"
		if lastID == 0 {
			// First scan: only establish watermark so old history does not flood subscriptions.
			cursor := ""
			if maxID > 0 {
				cursor = fmt.Sprintf("msg:%d", maxID)
			}
			hint := ""
			if directCandCount == 0 && botRedirectCount > 0 {
				hint = botRedirectHint
			} else if directCandCount == 0 && ch.LastError == botRedirectHint {
				hint = ch.LastError
			}
			_ = db.UpdateTGChannelBackfillState(ch.ID, "", 0, cursor, nowISO, hint)
			continue
		}
		// Sort ascending so callbacks execute in chronological order.
		sort.SliceStable(msgs, func(i, j int) bool {
			return parseMsgCursorID(msgs[i].MsgID) < parseMsgCursorID(msgs[j].MsgID)
		})
		advancedCursor := lastID
		firstErrMsg := ""
		callbackFailed := false
		for _, m := range msgs {
			id := parseMsgCursorID(m.MsgID)
			if id <= lastID {
				continue
			}
			if len(ch.DriveTags) > 0 {
				cands := ParseTGMessage(m.ChatRef, m.MsgID, m.Text)
				hasAllowed := false
				for _, c := range cands {
					if matchDriveTags(c.Kind, ch.DriveTags) {
						hasAllowed = true
						break
					}
				}
				if !hasAllowed {
					if !backfillIncomplete && !resuming && firstErrMsg == "" && id > advancedCursor {
						advancedCursor = id
					}
					continue
				}
			}
			if onMessage != nil {
				if merr := onMessage(ctx, m.ChatRef, m.MsgID, m.Text); merr != nil {
					if firstErrMsg == "" {
						firstErrMsg = store.SanitizeURLSecrets(merr.Error())
					}
					callbackFailed = true
					break
				}
			}
			newPosts++
			if !backfillIncomplete && !resuming && id > advancedCursor {
				advancedCursor = id
			}
		}
		nextBackfillBefore := ""
		nextBackfillHigh := int64(0)
		cursor := ""
		if callbackFailed || pageFetchErr {
			// Callback failures and mid-batch fetch errors strictly take priority over backfillIncomplete:
			// never advance backfill_before_id past unprocessed messages on the first round,
			// and keep the existing continuation cursor intact while resuming.
			if resuming {
				nextBackfillBefore = ch.BackfillBeforeID
				nextBackfillHigh = pendingHigh
			} else if !pageFetchErr && !backfillIncomplete && advancedCursor > lastID {
				cursor = fmt.Sprintf("msg:%d", advancedCursor)
			}
			if firstErrMsg == "" && pageFetchErr {
				firstErrMsg = "突发翻页拉取失败，已保留原游标待下轮重试"
			}
		} else if backfillIncomplete {
			nextBackfillBefore = curBefore
			nextBackfillHigh = pendingHigh
			if firstErrMsg == "" {
				firstErrMsg = "突发翻页未达上次水位，已保存续翻游标待下轮自动补齐"
			}
		} else if resuming {
			// Finished bridging back to lastID and all callbacks succeeded: commit high watermark atomically.
			if pendingHigh > lastID {
				cursor = fmt.Sprintf("msg:%d", pendingHigh)
			}
		} else if advancedCursor > lastID {
			cursor = fmt.Sprintf("msg:%d", advancedCursor)
		}
		if firstErrMsg == "" {
			if directCandCount == 0 && botRedirectCount > 0 {
				firstErrMsg = botRedirectHint
			} else if directCandCount == 0 && ch.LastError == botRedirectHint {
				firstErrMsg = ch.LastError
			}
		}
		_ = db.UpdateTGChannelBackfillState(ch.ID, nextBackfillBefore, nextBackfillHigh, cursor, nowISO, firstErrMsg)
	}
	return polled, newPosts, nil
}

func (p *TGSearchProvider) searchPublicWeb(ctx context.Context, cfg SitePluginConfig, channels []store.TGSourceChannel, q SearchQuery) ([]Candidate, error) {
	kws := []string{strings.TrimSpace(q.Keyword)}
	for _, al := range q.Aliases {
		t := strings.TrimSpace(al)
		if t != "" && !strings.EqualFold(t, kws[0]) {
			kws = append(kws, t)
		}
	}
	maxPages := cfgInt(cfg.Raw["maxPages"], 1)
	if maxPages < 1 {
		maxPages = 1
	} else if maxPages > 3 {
		maxPages = 3
	}
	client, err := newSiteHTTPClient(cfg.effectiveProxy(), time.Duration(cfg.TimeoutSec)*time.Second, false)
	if err != nil {
		return nil, err
	}
	chParts := make([]string, 0, len(channels))
	for _, ch := range channels {
		tags := append([]string(nil), ch.DriveTags...)
		sort.Strings(tags)
		chParts = append(chParts, ch.ID+":"+ch.ChatRef+":"+strings.Join(tags, ","))
	}
	sort.Strings(chParts)
	chSig := ShortHash8(strings.Join(chParts, "|"))

	var out []Candidate
	seenFP := make(map[string]bool)
	for _, kw := range kws {
		if kw == "" {
			continue
		}
		cacheKey := fmt.Sprintf("tg_pub|%s|%s|%d|%s", cfg.BaseURL, kw, maxPages, chSig)
		if !q.DirectTest {
			if cached, ok := p.cache.get(cacheKey); ok {
				for _, c := range cached {
					c.SubscriptionID = q.SubscriptionID
					if !seenFP[c.Fingerprint] {
						seenFP[c.Fingerprint] = true
						out = append(out, c)
					}
				}
				if len(out) > 0 {
					break
				}
				continue
			}
		}

		batchCtx, cancel := context.WithTimeout(ctx, 18*time.Second)
		type chResult struct {
			cands []Candidate
			err   error
		}
		resCh := make(chan chResult, len(channels))
		sem := make(chan struct{}, 4)
		var wg sync.WaitGroup
		for _, ch := range channels {
			chCopy := ch
			wg.Add(1)
			go func() {
				defer wg.Done()
				select {
				case sem <- struct{}{}:
					defer func() { <-sem }()
				case <-batchCtx.Done():
					resCh <- chResult{err: batchCtx.Err()}
					return
				}
				var chCands []Candidate
				before := ""
				for page := 0; page < maxPages; page++ {
					pCtx, pCancel := context.WithTimeout(batchCtx, time.Duration(cfg.TimeoutSec)*time.Second)
					msgs, nextBefore, ferr := FetchPublicChannelMessages(pCtx, client, cfg.BaseURL, chCopy.ChatRef, kw, before)
					pCancel()
					if ferr != nil {
						resCh <- chResult{cands: chCands, err: ferr}
						return
					}
					sharerLabel := tgChannelSharerLabel(chCopy.Title, chCopy.ChatRef)
					for _, m := range msgs {
						for _, c := range ParseTGMessage(m.ChatRef, m.MsgID, m.Text) {
							if !matchDriveTags(c.Kind, chCopy.DriveTags) {
								continue
							}
							setCandidateSharer(&c, sharerLabel)
							chCands = append(chCands, c)
						}
					}
					if nextBefore == "" || len(msgs) == 0 {
						break
					}
					before = nextBefore
				}
				resCh <- chResult{cands: chCands}
			}()
		}
		wg.Wait()
		cancel()
		close(resCh)

		var kwCands []Candidate
		var lastErr error
		successCnt := 0
		failedCnt := 0
		for r := range resCh {
			if r.err != nil {
				lastErr = r.err
				failedCnt++
				if len(r.cands) == 0 {
					continue
				}
			} else {
				successCnt++
			}
			for _, c := range r.cands {
				kwCands = append(kwCands, c)
			}
		}
		kwCands = dedupeCandidates(kwCands)
		if len(kwCands) > 0 {
			if successCnt > 0 {
				p.cache.set(cacheKey, kwCands)
			}
			for _, c := range kwCands {
				c.SubscriptionID = q.SubscriptionID
				if !seenFP[c.Fingerprint] {
					seenFP[c.Fingerprint] = true
					out = append(out, c)
				}
			}
			break
		}
		if successCnt == 0 && lastErr != nil {
			return out, lastErr
		}
	}
	return out, nil
}
