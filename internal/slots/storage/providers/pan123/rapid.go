//go:build !no_pan123

package pan123

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
)

// CheckRapidUpload checks instant-upload reuse via V2 /upload/v2/file/create ONLY.
// When reuse is false, returns Matched=false without ever uploading file bytes.
func (p *Driver) CheckRapidUpload(ctx context.Context, probe storage.RapidUploadProbe) (storage.RapidUploadResult, error) {
	if strings.TrimSpace(probe.Name) == "" || probe.SizeByte < 0 {
		return storage.RapidUploadResult{}, errors.New("秒传探测需要有效的文件名与体积")
	}
	etag := strings.ToLower(strings.TrimSpace(probe.MD5))
	if etag == "" {
		return storage.RapidUploadResult{Matched: false}, nil
	}
	if len(etag) != 32 {
		return storage.RapidUploadResult{}, errors.New("秒传探测需要 32 位十六进制 MD5")
	}
	for _, c := range etag {
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return storage.RapidUploadResult{}, errors.New("秒传探测需要合法的十六进制 MD5")
		}
	}
	if p.authMode == "web" {
		return p.webCheckRapidUpload(ctx, probe)
	}
	parentIDStr, err := p.EnsureDir(ctx, probe.DstDirRel)
	if err != nil {
		return storage.RapidUploadResult{}, err
	}
	parentID, _ := strconv.ParseInt(parentIDStr, 10, 64)
	var resp struct {
		Data struct {
			FileID int64 `json:"fileID"`
			Reuse  bool  `json:"reuse"`
		} `json:"data"`
	}
	dup := 1
	if probe.Overwrite {
		dup = 2
	}
	if err := p.call(ctx, http.MethodPost, "/upload/v2/file/create", map[string]any{
		"parentFileID": parentID,
		"filename":     probe.Name,
		"etag":         etag,
		"size":         probe.SizeByte,
		"duplicate":    dup,
	}, &resp); err != nil {
		return storage.RapidUploadResult{}, err
	}
	if !resp.Data.Reuse {
		return storage.RapidUploadResult{Matched: false}, nil
	}
	return storage.RapidUploadResult{
		Matched: true,
		FileID:  strconv.FormatInt(resp.Data.FileID, 10),
	}, nil
}
