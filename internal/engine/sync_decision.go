package engine

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
)

type syncAction int

const (
	syncSkip syncAction = iota
	syncWriteNew
	syncOverwrite
)

type syncDecisionOpts struct {
	ifMissing      bool
	ifSizeDiff     bool
	ifNewer        bool
	forceOverwrite bool
}

// decideSyncAction checks the real-time destination entry as the single source of truth
// to prevent blind overwrites on first runs or when historical state is absent.
// It also returns the observed dstEntry so conditional overwrites can bind to its exact version.
func decideSyncAction(ctx context.Context, dstDrv storage.Driver, dstRel string, srcEntry storage.Entry, opts syncDecisionOpts) (syncAction, storage.Entry, string, error) {
	dstEntry, serr := dstDrv.Stat(ctx, dstRel)
	if serr != nil && !errors.Is(serr, os.ErrNotExist) {
		return syncSkip, storage.Entry{}, "", fmt.Errorf("检查目标文件状态失败：%w", serr)
	}
	if errors.Is(serr, os.ErrNotExist) {
		if opts.forceOverwrite {
			return syncOverwrite, storage.Entry{}, "", nil
		}
		if opts.ifMissing {
			return syncWriteNew, storage.Entry{}, "", nil
		}
		return syncSkip, storage.Entry{}, "", nil
	}
	if dstEntry.IsDir {
		return syncSkip, dstEntry, "", fmt.Errorf("目标路径是目录，拒绝覆盖写入：%s", dstRel)
	}
	if opts.forceOverwrite {
		return syncOverwrite, dstEntry, "", nil
	}
	if opts.ifSizeDiff && srcEntry.SizeByte >= 0 && dstEntry.SizeByte >= 0 && srcEntry.SizeByte != dstEntry.SizeByte {
		return syncOverwrite, dstEntry, "", nil
	}
	if opts.ifNewer {
		if srcEntry.MtimeNs > 0 && dstEntry.MtimeNs > 0 {
			if srcEntry.MtimeNs > dstEntry.MtimeNs {
				return syncOverwrite, dstEntry, "", nil
			}
		} else {
			return syncSkip, dstEntry, "目标或源文件缺少可靠修改时间，已保守跳过覆盖", nil
		}
	}
	return syncSkip, dstEntry, "", nil
}
