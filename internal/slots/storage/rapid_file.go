package storage

import (
	"context"
	"crypto/md5"
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// RapidFileEntry describes one file entry in a rapid-upload manifest (.cas / 123FastLink / text lines).
type RapidFileEntry struct {
	Path string `json:"path,omitempty"`
	Name string `json:"name"`
	Size int64  `json:"size"`
	MD5  string `json:"md5,omitempty"`
	GCID string `json:"gcid,omitempty"`
	SHA1 string `json:"sha1,omitempty"`
}

// RapidCASManifest is the canonical Cirro / SmartStrm .cas JSON format.
type RapidCASManifest struct {
	Format     string           `json:"format"`
	Version    int              `json:"version"`
	Source     string           `json:"source,omitempty"`
	ExportedAt string           `json:"exportedAt"`
	Files      []RapidFileEntry `json:"files"`
}

// GCIDBlockSize matches guangyaclient/tools.py calculate_gcid chunk sizing exactly.
func GCIDBlockSize(fileSize int64) int64 {
	switch {
	case fileSize <= 0x8000000: // 128 MiB
		return 262144 // 256 KiB
	case fileSize <= 0x10000000: // 256 MiB
		return 524288 // 512 KiB
	case fileSize <= 0x20000000: // 512 MiB
		return 1048576 // 1 MiB
	default:
		return 2097152 // 2 MiB
	}
}

// CalculateFileHashes computes lowercase MD5 and uppercase GCID in a single streaming pass.
func CalculateFileHashes(r io.Reader, size int64) (md5Hex, gcidHex string, err error) {
	return CalculateFileHashesContext(context.Background(), r, size)
}

// CalculateFileHashesContext computes lowercase MD5 and uppercase GCID while honoring context cancellation.
func CalculateFileHashesContext(ctx context.Context, r io.Reader, size int64) (md5Hex, gcidHex string, err error) {
	chunkSize := GCIDBlockSize(size)
	md5Hasher := md5.New()
	gcidOuter := sha1.New()
	chunkHasher := sha1.New()
	buf := make([]byte, 256*1024)
	var inChunk int64

	for {
		if err := ctx.Err(); err != nil {
			return "", "", err
		}
		n, rerr := r.Read(buf)
		if n > 0 {
			data := buf[:n]
			_, _ = md5Hasher.Write(data)
			pos := 0
			for pos < len(data) {
				remain := int(chunkSize - inChunk)
				take := len(data) - pos
				if take > remain {
					take = remain
				}
				_, _ = chunkHasher.Write(data[pos : pos+take])
				inChunk += int64(take)
				pos += take
				if inChunk == chunkSize {
					_, _ = gcidOuter.Write(chunkHasher.Sum(nil))
					chunkHasher.Reset()
					inChunk = 0
				}
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return "", "", rerr
		}
	}
	if inChunk > 0 {
		_, _ = gcidOuter.Write(chunkHasher.Sum(nil))
	}
	return hex.EncodeToString(md5Hasher.Sum(nil)), strings.ToUpper(hex.EncodeToString(gcidOuter.Sum(nil))), nil
}

var (
	reMD5Hex  = regexp.MustCompile(`^[0-9a-fA-F]{32}$`)
	reSHA1Hex = regexp.MustCompile(`^[0-9a-fA-F]{40}$`)
)

func normalizeRapidEntry(e RapidFileEntry) RapidFileEntry {
	e.MD5 = strings.ToLower(strings.TrimSpace(e.MD5))
	e.GCID = strings.ToUpper(strings.TrimSpace(e.GCID))
	e.SHA1 = strings.ToLower(strings.TrimSpace(e.SHA1))
	e.Path = strings.TrimSpace(strings.ReplaceAll(e.Path, "\\", "/"))
	rawName := strings.TrimSpace(strings.ReplaceAll(e.Name, "\\", "/"))
	if e.Path == "" && rawName != "" {
		e.Path = rawName
	}
	if rawName != "" {
		e.Name = path.Base(rawName)
	} else if e.Path != "" {
		e.Name = path.Base(e.Path)
	}
	if e.Name == "." || e.Name == "/" {
		e.Name = ""
	}
	return e
}

func mapJSONObjToRapid(m map[string]any) (RapidFileEntry, bool) {
	strOf := func(keys ...string) string {
		for _, k := range keys {
			if v, ok := m[k]; ok && v != nil {
				if s := strings.TrimSpace(fmt.Sprint(v)); s != "" && s != "<nil>" {
					return s
				}
			}
		}
		return ""
	}
	int64Of := func(keys ...string) int64 {
		for _, k := range keys {
			if v, ok := m[k]; ok && v != nil {
				switch tv := v.(type) {
				case float64:
					return int64(tv)
				case int64:
					return tv
				case string:
					if n, err := strconv.ParseInt(strings.TrimSpace(tv), 10, 64); err == nil {
						return n
					}
				}
			}
		}
		return 0
	}
	e := normalizeRapidEntry(RapidFileEntry{
		Path: strOf("path", "relPath", "relative_path"),
		Name: strOf("name", "fileName", "filename", "FileName"),
		Size: int64Of("size", "fileSize", "sizeBytes", "Size"),
		MD5:  strOf("md5", "etag", "Etag", "hash"),
		GCID: strOf("gcid", "GCID"),
		SHA1: strOf("sha1", "SHA1"),
	})
	if e.Size <= 0 || e.Name == "" || (e.MD5 == "" && e.GCID == "" && e.SHA1 == "") {
		return RapidFileEntry{}, false
	}
	return e, true
}

func tryParseRapidJSON(raw string) ([]RapidFileEntry, bool) {
	trimmed := strings.TrimSpace(raw)
	if !strings.HasPrefix(trimmed, "{") && !strings.HasPrefix(trimmed, "[") {
		return nil, false
	}
	if strings.HasPrefix(trimmed, "[") {
		var arr []map[string]any
		if err := json.Unmarshal([]byte(trimmed), &arr); err != nil {
			return nil, false
		}
		out := make([]RapidFileEntry, 0, len(arr))
		for _, obj := range arr {
			if e, ok := mapJSONObjToRapid(obj); ok {
				out = append(out, e)
			}
		}
		return out, len(out) > 0
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(trimmed), &obj); err != nil {
		return nil, false
	}
	if filesAny, ok := obj["files"].([]any); ok {
		commonPath := strings.Trim(strings.ReplaceAll(fmt.Sprint(obj["commonPath"]), "\\", "/"), "/")
		if obj["commonPath"] == nil || commonPath == "<nil>" {
			commonPath = ""
		}
		out := make([]RapidFileEntry, 0, len(filesAny))
		for _, it := range filesAny {
			if fm, ok := it.(map[string]any); ok {
				if e, ok := mapJSONObjToRapid(fm); ok {
					if commonPath != "" && !strings.HasPrefix(strings.TrimPrefix(e.Path, "/"), commonPath+"/") {
						e.Path = path.Clean(commonPath + "/" + strings.TrimPrefix(e.Path, "/"))
					}
					out = append(out, e)
				}
			}
		}
		return out, len(out) > 0
	}
	if e, ok := mapJSONObjToRapid(obj); ok {
		return []RapidFileEntry{e}, true
	}
	return nil, false
}

// ParseRapidManifest parses .cas JSON, 123FastLink, 123://name|size|md5, Base64 manifests, or multi-line rapid hash links.
func ParseRapidManifest(raw string) ([]RapidFileEntry, error) {
	return parseRapidManifestDepth(raw, 0)
}

func parseRapidManifestDepth(raw string, depth int) ([]RapidFileEntry, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, errors.New("秒传内容不能为空")
	}
	if strings.HasPrefix(strings.ToLower(trimmed), "123fastlink://") {
		trimmed = strings.TrimSpace(trimmed[len("123fastlink://"):])
	}
	if entries, ok := tryParseRapidJSON(trimmed); ok {
		return entries, nil
	}
	// Try base64 decoding if single compact token (supports both JSON and text-line manifests).
	if depth == 0 && !strings.ContainsAny(trimmed, "\r\n#|$ ") && len(trimmed) >= 16 {
		for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
			if dec, err := enc.DecodeString(trimmed); err == nil && len(dec) > 0 {
				if entries, err := parseRapidManifestDepth(string(dec), depth+1); err == nil && len(entries) > 0 {
					return entries, nil
				}
			}
		}
	}

	var out []RapidFileEntry
	lines := strings.Split(trimmed, "\n")
	for _, line := range lines {
		ln := strings.TrimSpace(line)
		if ln == "" || strings.HasPrefix(ln, "#") {
			continue
		}
		lowLn := strings.ToLower(ln)
		is123Scheme := false
		if strings.HasPrefix(lowLn, "123://") {
			ln = ln[len("123://"):]
			is123Scheme = true
		} else if strings.HasPrefix(lowLn, "pan123://") {
			ln = ln[len("pan123://"):]
			is123Scheme = true
		} else if strings.HasPrefix(lowLn, "123fastlink://") {
			ln = ln[len("123fastlink://"):]
			is123Scheme = true
		}
		// Strip trailing ?s3_key_flag query on 123://name|size|md5?flag links ONLY after the last '|' segment.
		if is123Scheme {
			if lastPipe := strings.LastIndexByte(ln, '|'); lastPipe > 0 {
				if qidx := strings.IndexByte(ln[lastPipe:], '?'); qidx > 0 {
					ln = ln[:lastPipe+qidx]
				}
			} else if qidx := strings.IndexByte(ln, '?'); qidx > 0 {
				ln = ln[:qidx]
			}
		}
		// Handle p123client standard 123://{name}|{size}|{md5} (supports '|' inside filename).
		if strings.Contains(ln, "|") {
			if i2 := strings.LastIndexByte(ln, '|'); i2 > 0 {
				candHash := strings.TrimSpace(ln[i2+1:])
				left := ln[:i2]
				if i1 := strings.LastIndexByte(left, '|'); i1 > 0 {
					candSize := strings.TrimSpace(left[i1+1:])
					candName := strings.TrimSpace(left[:i1])
					if reMD5Hex.MatchString(candHash) && candName != "" {
						if sz, err := strconv.ParseInt(candSize, 10, 64); err == nil && sz >= 0 {
							out = append(out, normalizeRapidEntry(RapidFileEntry{
								Name: candName,
								Path: candName,
								Size: sz,
								MD5:  candHash,
							}))
							continue
						}
					}
				}
			}
		}

		sep := "#"
		if !strings.Contains(ln, "#") && strings.Contains(ln, "|") {
			sep = "|"
		}
		// First check 3-part format: hash<sep>size<sep>name (protects filenames containing '#' or '|').
		if p3 := strings.SplitN(ln, sep, 3); len(p3) == 3 {
			h := strings.TrimSpace(p3[0])
			if sz, err := strconv.ParseInt(strings.TrimSpace(p3[1]), 10, 64); err == nil && sz > 0 {
				nm := strings.TrimSpace(p3[2])
				if nm != "" {
					e := RapidFileEntry{Name: nm, Path: nm, Size: sz}
					if reMD5Hex.MatchString(h) {
						e.MD5 = h
						out = append(out, normalizeRapidEntry(e))
						continue
					}
					if reSHA1Hex.MatchString(h) {
						e.GCID = h
						out = append(out, normalizeRapidEntry(e))
						continue
					}
				}
			}
		}
		// Fallback to 4-part format: md5<sep>gcid<sep>size<sep>name
		parts := strings.SplitN(ln, sep, 4)
		if len(parts) == 4 {
			h1 := strings.TrimSpace(parts[0])
			h2 := strings.TrimSpace(parts[1])
			sz, err := strconv.ParseInt(strings.TrimSpace(parts[2]), 10, 64)
			nm := strings.TrimSpace(parts[3])
			if err != nil || sz <= 0 || nm == "" {
				continue
			}
			e := RapidFileEntry{Name: nm, Path: nm, Size: sz}
			if reMD5Hex.MatchString(h1) {
				e.MD5 = h1
			}
			if reSHA1Hex.MatchString(h2) {
				e.GCID = h2
			}
			if e.MD5 == "" && e.GCID == "" {
				continue
			}
			out = append(out, normalizeRapidEntry(e))
		}
	}
	if len(out) == 0 {
		return nil, errors.New("未识别出有效的秒传条目（支持 .cas JSON、123://name|size|md5、md5#size#name 或 gcid#size#name 格式）")
	}
	return out, nil
}

// EncodeRapidCAS serializes rapid entries into the canonical .cas JSON format.
func EncodeRapidCAS(entries []RapidFileEntry, sourceName string) (string, error) {
	norm := make([]RapidFileEntry, 0, len(entries))
	for _, e := range entries {
		ne := normalizeRapidEntry(e)
		if ne.Size > 0 && ne.Name != "" && (ne.MD5 != "" || ne.GCID != "" || ne.SHA1 != "") {
			norm = append(norm, ne)
		}
	}
	m := RapidCASManifest{
		Format:     "cirro-cas",
		Version:    1,
		Source:     sourceName,
		ExportedAt: time.Now().Format(time.RFC3339),
		Files:      norm,
	}
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// EncodeRapidLines serializes rapid entries as portable md5#size#name / gcid#size#name text lines.
func EncodeRapidLines(entries []RapidFileEntry) string {
	var b strings.Builder
	for _, e := range entries {
		ne := normalizeRapidEntry(e)
		if ne.Size <= 0 || ne.Name == "" {
			continue
		}
		target := ne.Name
		if ne.Path != "" {
			target = ne.Path
		}
		switch {
		case ne.MD5 != "" && ne.GCID != "":
			fmt.Fprintf(&b, "%s#%s#%d#%s\n", ne.MD5, ne.GCID, ne.Size, target)
		case ne.MD5 != "":
			fmt.Fprintf(&b, "%s#%d#%s\n", ne.MD5, ne.Size, target)
		case ne.GCID != "":
			fmt.Fprintf(&b, "%s#%d#%s\n", ne.GCID, ne.Size, target)
		}
	}
	return strings.TrimRight(b.String(), "\n")
}
