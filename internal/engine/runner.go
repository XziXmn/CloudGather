package engine

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	_ "modernc.org/sqlite"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func tryAtomicLocalLink(ctx context.Context, dstSt store.Storage, dstDrv storage.Driver, resolvedSrc, dstRel, writeMode string, allowOverwrite bool) (done bool, skippedExisting bool, blockedErr error, warnMsg string) {
	if _, pingErr := dstDrv.Ping(ctx); pingErr != nil {
		return false, false, nil, "目标存储挂载校验失败，跳过硬链/软链写入"
	}
	srcLinfo, slErr := os.Lstat(resolvedSrc)
	if slErr != nil {
		return false, false, fmt.Errorf("读取源文件状态失败：%w", slErr), ""
	}
	if srcLinfo.IsDir() || srcLinfo.Mode()&os.ModeSymlink != 0 {
		return false, false, fmt.Errorf("源文件为目录或软链接，拒绝创建链接：%s", filepath.Base(resolvedSrc)), ""
	}
	resolvedDst, derr := storage.SafeJoin(dstSt.Config.RootPath, dstRel)
	if derr != nil {
		return false, false, derr, ""
	}
	unlockDst := storage.LockLocalPath(resolvedDst)
	defer unlockDst()
	absRoot, rerr := filepath.Abs(dstSt.Config.RootPath)
	if rerr != nil {
		return false, false, rerr, ""
	}
	if filepath.Clean(resolvedDst) == filepath.Clean(absRoot) {
		return false, false, fmt.Errorf("拒绝写入存储根目录"), ""
	}
	if dstSt.MountGuard && strings.TrimSpace(dstSt.Config.MountFile) != "" {
		if marker, merr := storage.SafeJoin(dstSt.Config.RootPath, dstSt.Config.MountFile); merr == nil {
			cleanDst := storage.ResolvePathWithExistingAncestor(filepath.Clean(resolvedDst))
			cleanMarker := storage.ResolvePathWithExistingAncestor(filepath.Clean(marker))
			if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
				cleanDst = strings.ToLower(cleanDst)
				cleanMarker = strings.ToLower(cleanMarker)
			}
			if cleanDst == cleanMarker {
				return false, false, fmt.Errorf("安全保护：禁止覆写防掉盘标识文件"), ""
			}
			if rel, relErr := filepath.Rel(cleanDst, cleanMarker); relErr == nil && (rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))) {
				return false, false, fmt.Errorf("安全保护：禁止覆写防掉盘标识文件"), ""
			}
		}
	}
	if dstInfo, serr := os.Lstat(resolvedDst); serr == nil {
		if dstInfo.IsDir() {
			return false, false, fmt.Errorf("目标路径是目录，拒绝覆盖写入：%s", dstRel), ""
		}
		if !allowOverwrite {
			return true, true, nil, ""
		}
		if writeMode == "hardlink" && os.SameFile(srcLinfo, dstInfo) {
			return true, false, nil, ""
		}
	}
	if err := os.MkdirAll(filepath.Dir(resolvedDst), 0o755); err != nil {
		return false, false, nil, "链接写入降级为复制"
	}
	tmpDst := fmt.Sprintf("%s.cirro_%d.tmp", resolvedDst, time.Now().UnixNano())
	_ = os.Remove(tmpDst)
	var linkErr error
	if writeMode == "hardlink" {
		linkErr = os.Link(resolvedSrc, tmpDst)
	} else {
		linkErr = os.Symlink(resolvedSrc, tmpDst)
	}
	if linkErr != nil {
		return false, false, nil, "链接写入降级为复制"
	}
	if err := os.Rename(tmpDst, resolvedDst); err != nil {
		_ = os.Remove(tmpDst)
		return false, false, nil, "链接写入降级为复制"
	}
	if _, lerr := os.Lstat(tmpDst); lerr == nil {
		_ = os.Remove(tmpDst)
	}
	return true, false, nil, ""
}

func isCtxCancelled(ctx context.Context, err error) bool {
	if ctx != nil && ctx.Err() != nil {
		return true
	}
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

func isHexSHA256(s string) bool {
	t := strings.TrimSpace(s)
	if len(t) != 64 {
		return false
	}
	for i := 0; i < len(t); i++ {
		c := t[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

func isStrongContentAlg(alg string) bool {
	switch strings.ToLower(strings.TrimSpace(alg)) {
	case "sha256", "sha1", "md5", "gcid":
		return true
	default:
		return false
	}
}

func rpcCtx(parent context.Context) (context.Context, context.CancelFunc) {
	if parent == nil {
		parent = context.Background()
	}
	return context.WithTimeout(parent, 25*time.Second)
}

func deleteRPCCtx(parent context.Context) (context.Context, context.CancelFunc) {
	if parent == nil {
		parent = context.Background()
	}
	// Cover async cloud deletion polling windows (e.g. Guangya waitTaskDone ~58s).
	return context.WithTimeout(parent, 65*time.Second)
}

type gcidCalcWriter struct {
	chunkSize int64
	inChunk   int64
	outer     io.Writer
	chunkHash interface {
		io.Writer
		Sum([]byte) []byte
		Reset()
	}
}

func newGCIDCalcWriter(fileSize int64) *gcidCalcWriter {
	return &gcidCalcWriter{
		chunkSize: storage.GCIDBlockSize(fileSize),
		outer:     sha1.New(),
		chunkHash: sha1.New(),
	}
}

func (g *gcidCalcWriter) Write(p []byte) (int, error) {
	pos := 0
	for pos < len(p) {
		rem := int(g.chunkSize - g.inChunk)
		take := len(p) - pos
		if take > rem {
			take = rem
		}
		_, _ = g.chunkHash.Write(p[pos : pos+take])
		g.inChunk += int64(take)
		pos += take
		if g.inChunk == g.chunkSize {
			_, _ = g.outer.Write(g.chunkHash.Sum(nil))
			g.chunkHash.Reset()
			g.inChunk = 0
		}
	}
	return len(p), nil
}

func (g *gcidCalcWriter) Hex() string {
	if g.inChunk > 0 {
		_, _ = g.outer.Write(g.chunkHash.Sum(nil))
		g.inChunk = 0
	}
	type sum interface{ Sum([]byte) []byte }
	return strings.ToUpper(hex.EncodeToString(g.outer.(sum).Sum(nil)))
}

type boundHashReader struct {
	r     io.Reader
	h256  io.Writer
	h1    io.Writer
	hmd5  io.Writer
	hgcid io.Writer
	bytes int64
}

func (b *boundHashReader) Read(p []byte) (int, error) {
	n, err := b.r.Read(p)
	if n > 0 {
		b.bytes += int64(n)
		chunk := p[:n]
		_, _ = b.h256.Write(chunk)
		_, _ = b.h1.Write(chunk)
		_, _ = b.hmd5.Write(chunk)
		if b.hgcid != nil {
			_, _ = b.hgcid.Write(chunk)
		}
	}
	return n, err
}

type boundUploadResult struct {
	written         storage.Entry
	size            int64
	srcHash         string
	targetHash      string
	targetHashAlg   string
	streamOK        bool
	skippedExisting bool
	err             error
	warnMsg         string
}

// copyStreamWithBinding uploads one entry while binding content digests to the actual opened handle/stream.
// Seekable *os.File fast-path is preserved for pan123/guangya (no outer io.TeeReader wrapper).
func copyStreamWithBinding(
	ctx context.Context,
	srcSt, dstSt store.Storage,
	srcDrv, dstDrv storage.Driver,
	f storage.Entry,
	dstRel string,
	shouldOv, needHash bool,
	precond storage.WritePrecondition,
	maxRetries int,
	onAttempt func(int),
) boundUploadResult {
	var res boundUploadResult
	var firstErr error
	useSeekableFastPath := dstSt.DriverType == "pan123" || dstSt.DriverType == "guangya"
	trackDigests := needHash || shouldOv || precond.ExpectTargetVersion
	var srcFull string
	if srcSt.DriverType == "local" {
		if j, jerr := storage.SafeJoin(srcSt.Config.RootPath, f.Path); jerr == nil {
			srcFull = j
		}
	}
	for attempt := 0; attempt <= maxRetries; attempt++ {
		if ctx.Err() != nil {
			res.err = ctx.Err()
			return res
		}
		if onAttempt != nil {
			onAttempt(attempt)
		}
		var (
			rc          io.ReadCloser
			fileSize    int64
			oerr        error
			linfoBefore os.FileInfo
			h256        = sha256.New()
			h1          = sha1.New()
			hmd5        = md5.New()
			hgcid       *gcidCalcWriter
			streamBytes int64
			preHashed   bool
			bhr         *boundHashReader
			uploadBody  io.Reader
			localFile   *os.File
		)
		if srcFull != "" && (needHash || trackDigests) {
			linfoBefore, oerr = os.Lstat(srcFull)
			if oerr == nil && (linfoBefore.IsDir() || linfoBefore.Mode()&os.ModeSymlink != 0) {
				oerr = errors.New("源文件为目录或软链接，拒绝读取上传")
			}
			if oerr == nil {
				localFile, oerr = os.Open(srcFull)
				if oerr == nil {
					fi, ferr := localFile.Stat()
					if ferr != nil || fi.IsDir() || !os.SameFile(linfoBefore, fi) {
						_ = localFile.Close()
						localFile = nil
						oerr = errors.New("打开源文件前发生替换（TOCTOU）")
					} else {
						fileSize = fi.Size()
						rc = localFile
					}
				}
			}
		} else {
			rc, fileSize, oerr = srcDrv.OpenRead(ctx, f.Path)
			if oerr == nil && fileSize < 0 && f.SizeByte > 0 {
				fileSize = f.SizeByte
			}
		}
		if oerr != nil {
			if firstErr == nil {
				firstErr = oerr
			}
			res.err = oerr
		} else {
			if dstSt.DriverType == "guangya" || trackDigests {
				hgcid = newGCIDCalcWriter(fileSize)
			}
			if trackDigests && useSeekableFastPath && localFile != nil {
				// Pre-hash on the exact opened *os.File and seek back to 0 so pan123/guangya keep *os.File fast-path.
				writers := []io.Writer{h256, h1, hmd5}
				if hgcid != nil {
					writers = append(writers, hgcid)
				}
				n, herr := io.Copy(io.MultiWriter(writers...), ctxReader{ctx: ctx, r: localFile})
				if herr != nil {
					_ = rc.Close()
					res.err = herr
					goto retryWait
				}
				if _, serr := localFile.Seek(0, io.SeekStart); serr != nil {
					_ = rc.Close()
					res.err = serr
					goto retryWait
				}
				streamBytes = n
				preHashed = true
				uploadBody = localFile
			} else if trackDigests {
				var gw io.Writer
				if hgcid != nil {
					gw = hgcid
				}
				bhr = &boundHashReader{r: rc, h256: h256, h1: h1, hmd5: hmd5, hgcid: gw}
				uploadBody = bhr
			} else {
				uploadBody = rc
			}
			var (
				srcSHA256, srcSHA1, srcMD5, srcGCID string
				digestsReady                        bool
			)
			computeDigests := func() {
				if digestsReady {
					return
				}
				srcSHA256 = hex.EncodeToString(h256.Sum(nil))
				srcSHA1 = hex.EncodeToString(h1.Sum(nil))
				srcMD5 = hex.EncodeToString(hmd5.Sum(nil))
				if hgcid != nil {
					srcGCID = hgcid.Hex()
				}
				digestsReady = true
			}
			attemptPrecond := precond
			if trackDigests {
				attemptPrecond.VerifyContent = func(e storage.Entry) error {
					alg := strings.ToLower(strings.TrimSpace(e.HashAlg))
					got := strings.TrimSpace(e.Hash)
					if got == "" || alg == "" || alg == "etag" {
						return nil
					}
					computeDigests()
					switch alg {
					case "sha256":
						if !strings.EqualFold(got, srcSHA256) {
							return fmt.Errorf("%w: sha256 不一致", storage.ErrContentMismatch)
						}
					case "sha1":
						if !strings.EqualFold(got, srcSHA1) {
							return fmt.Errorf("%w: sha1 不一致", storage.ErrContentMismatch)
						}
					case "md5":
						if !strings.EqualFold(got, srcMD5) {
							return fmt.Errorf("%w: md5 不一致", storage.ErrContentMismatch)
						}
					case "gcid":
						if srcGCID == "" || !strings.EqualFold(got, srcGCID) {
							return fmt.Errorf("%w: gcid 不一致", storage.ErrContentMismatch)
						}
					}
					return nil
				}
			}
			var ent storage.Entry
			var werr error
			if cw, ok := dstDrv.(storage.ConditionalWriter); ok {
				ent, werr = cw.WriteStreamConditional(ctx, dstRel, fileSize, uploadBody, shouldOv, attemptPrecond)
			} else {
				ent, werr = dstDrv.WriteStream(ctx, dstRel, fileSize, uploadBody, shouldOv)
			}
			_ = rc.Close()
			if errors.Is(werr, storage.ErrPreconditionFailed) {
				res.skippedExisting = true
				res.err = nil
				res.warnMsg = "上传期间目标已被并发更新，已拒绝条件覆盖"
				return res
			}
			if errors.Is(werr, storage.ErrContentMismatch) {
				res.err = werr
				res.streamOK = false
				res.warnMsg = "目标内容摘要与本次上传流不一致，已判定失败并保留源/备份"
				return res
			}
			if errors.Is(werr, storage.ErrAlreadyExists) {
				if attempt == 0 {
					res.skippedExisting = true
					res.err = nil
					return res
				}
				// Never mask an earlier failed upload attempt as a successful skip.
				res.skippedExisting = false
				base := firstErr
				if base == nil {
					base = werr
				}
				res.err = fmt.Errorf("重试上传时目标已存在（前次上传已失败）：%w", base)
				return res
			}
			if werr == nil {
				res.written = ent
				res.size = fileSize
				if res.size < 0 && ent.SizeByte >= 0 {
					res.size = ent.SizeByte
				}
				if trackDigests {
					if bhr != nil {
						streamBytes = bhr.bytes
					}
					computeDigests()
					// Verify explicit returned content digest ALWAYS (even when cleanup disabled) so mismatch never records OK/SYNCED.
					if alg := strings.ToLower(strings.TrimSpace(ent.HashAlg)); alg != "" && alg != "etag" && strings.TrimSpace(ent.Hash) != "" {
						gotH := strings.TrimSpace(ent.Hash)
						mismatch := (alg == "sha256" && !strings.EqualFold(gotH, srcSHA256)) ||
							(alg == "sha1" && !strings.EqualFold(gotH, srcSHA1)) ||
							(alg == "md5" && !strings.EqualFold(gotH, srcMD5)) ||
							(alg == "gcid" && (srcGCID == "" || !strings.EqualFold(gotH, srcGCID)))
						if mismatch {
							res.err = fmt.Errorf("%w: 目标 %s 摘要与上传流不一致", storage.ErrContentMismatch, alg)
							res.streamOK = false
							res.warnMsg = "目标内容摘要与本次上传流不一致，已拒绝登记成功并保留源/备份"
							return res
						}
					}
				}
				if needHash {
					res.srcHash = srcSHA256
					sourceStable := true
					if srcFull != "" && linfoBefore != nil {
						if linfoAfter, aerr := os.Lstat(srcFull); aerr != nil || linfoAfter.IsDir() || !os.SameFile(linfoBefore, linfoAfter) || linfoAfter.Size() != linfoBefore.Size() || !linfoAfter.ModTime().Equal(linfoBefore.ModTime()) {
							sourceStable = false
							res.warnMsg = "上传期间源文件被修改或替换，已跳过延迟清源"
						}
					}
					if sourceStable && fileSize >= 0 && streamBytes != fileSize {
						sourceStable = false
						res.warnMsg = "上传流实际读取字节数与预期不符，已跳过延迟清源"
					}
					if sourceStable && preHashed && ent.SizeByte >= 0 && ent.SizeByte != streamBytes {
						sourceStable = false
						res.warnMsg = "直传目标字节数与源文件不符，已跳过延迟清源"
					}
					if sourceStable {
						alg := strings.ToLower(strings.TrimSpace(ent.HashAlg))
						gotH := strings.TrimSpace(ent.Hash)
						if dstSt.DriverType == "local" {
							if alg == "sha256" && strings.EqualFold(gotH, srcSHA256) {
								res.targetHash = gotH
								res.targetHashAlg = "sha256"
								res.streamOK = true
							} else {
								res.warnMsg = "本地目标内容摘要与上传流不一致，已跳过延迟清源"
							}
						} else {
							switch alg {
							case "sha256":
								if gotH != "" && strings.EqualFold(gotH, srcSHA256) {
									res.targetHash = gotH
									res.targetHashAlg = "sha256"
									res.streamOK = true
								} else {
									res.warnMsg = "目标内容摘要与本次上传流不一致，已拒绝入队清源"
								}
							case "sha1":
								if gotH != "" && strings.EqualFold(gotH, srcSHA1) {
									res.targetHash = gotH
									res.targetHashAlg = "sha1"
									res.streamOK = true
								} else {
									res.warnMsg = "目标内容摘要与本次上传流不一致，已拒绝入队清源"
								}
							case "md5":
								if gotH != "" && strings.EqualFold(gotH, srcMD5) {
									res.targetHash = gotH
									res.targetHashAlg = "md5"
									res.streamOK = true
								} else {
									res.warnMsg = "目标内容摘要与本次上传流不一致，已拒绝入队清源"
								}
							case "gcid":
								if srcGCID != "" && gotH != "" && strings.EqualFold(gotH, srcGCID) && strings.TrimSpace(ent.FileID) != "" && (ent.SizeByte == streamBytes || fileSize < 0) {
									res.targetHash = gotH
									res.targetHashAlg = "gcid"
									res.streamOK = true
								} else {
									res.warnMsg = "目标 GCID 与本次上传流不一致或缺少可靠 FileID 证明，已拒绝入队清源"
								}
							default:
								// Strictly reject opaque "etag" and empty HashAlg.
								res.warnMsg = "目标未提供可靠内容摘要算法，已拒绝入队清源"
							}
						}
					}
				}
				res.err = nil
				return res
			}
			if firstErr == nil {
				firstErr = werr
			}
			res.err = werr
		}
	retryWait:
		if attempt < maxRetries {
			t := time.NewTimer(time.Duration(attempt+1) * 400 * time.Millisecond)
			select {
			case <-ctx.Done():
				t.Stop()
				res.err = ctx.Err()
				return res
			case <-t.C:
			}
		}
	}
	return res
}

type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c ctxReader) Read(p []byte) (int, error) {
	if c.ctx != nil && c.ctx.Err() != nil {
		return 0, c.ctx.Err()
	}
	return c.r.Read(p)
}

var (
	testAfterQuarantineHook   func(targetPath, quarantinePath string)
	testPostDeleteCleanupHook func()
)

func quarantineAndVerifyDeleteLocal(ctx context.Context, targetPath string, expectedLinfo os.FileInfo, expectedSize int64, expectedHash string) (deleted bool, cancelled bool, reason string) {
	return quarantineAndVerifyDeleteLocalWithDigest(ctx, targetPath, expectedLinfo, expectedSize, expectedHash, "", "")
}

func quarantineAndVerifyDeleteLocalWithDigest(ctx context.Context, targetPath string, expectedLinfo os.FileInfo, expectedSize int64, expectedHash, extraAlg, extraWant string) (deleted bool, cancelled bool, reason string) {
	// Warm Windows FileIndex inside expectedLinfo before Rename invalidates its path (no-op on POSIX).
	if expectedLinfo != nil {
		_ = os.SameFile(expectedLinfo, expectedLinfo)
	}
	dir := filepath.Dir(targetPath)
	quarantinePath := filepath.Join(dir, fmt.Sprintf(".cirro-del-%d-%s.tmp", time.Now().UnixNano(), newRunID()[:8]))
	if err := os.Rename(targetPath, quarantinePath); err != nil {
		return false, false, "删除前原子隔离失败：" + SanitizeErrForLog(err)
	}
	if testAfterQuarantineHook != nil {
		testAfterQuarantineHook(targetPath, quarantinePath)
	}
	restore := func() (bool, string) {
		if runtime.GOOS != "windows" {
			if lerr := os.Link(quarantinePath, targetPath); lerr == nil {
				if rerr := os.Remove(quarantinePath); rerr != nil {
					return true, "已安全还原原文件（残留隔离硬链：" + quarantinePath + "）"
				}
				return true, "已安全还原原文件"
			} else if errors.Is(lerr, os.ErrExist) {
				return false, "原路径已被新文件占用，已保留隔离文件：" + quarantinePath
			} else {
				return false, "还原隔离文件失败：" + SanitizeErrForLog(lerr) + "；已保留隔离文件：" + quarantinePath
			}
		}
		if _, serr := os.Lstat(targetPath); errors.Is(serr, os.ErrNotExist) {
			if rerr := os.Rename(quarantinePath, targetPath); rerr == nil {
				return true, "已安全还原原文件"
			} else {
				return false, "还原隔离文件失败：" + SanitizeErrForLog(rerr) + "；已保留隔离文件：" + quarantinePath
			}
		} else if serr != nil {
			return false, "检查原路径状态失败：" + SanitizeErrForLog(serr) + "；已保留隔离文件：" + quarantinePath
		}
		return false, "原路径已被新文件占用，已保留隔离文件：" + quarantinePath
	}
	qInfo, err := os.Lstat(quarantinePath)
	if err != nil {
		return false, false, "读取隔离文件状态失败：" + SanitizeErrForLog(err)
	}
	if qInfo.IsDir() || qInfo.Mode()&os.ModeSymlink != 0 {
		_, msg := restore()
		return false, false, "隔离目标为目录或软链接，已拦截删除；" + msg
	}
	if expectedLinfo != nil && !os.SameFile(expectedLinfo, qInfo) {
		_, msg := restore()
		return false, false, "隔离文件与核验文件并非同一实体（TOCTOU 替换），已拦截删除；" + msg
	}
	if expectedSize >= 0 && qInfo.Size() != expectedSize {
		_, msg := restore()
		return false, false, "隔离文件大小与预期不符（TOCTOU 替换），已拦截删除；" + msg
	}
	gotHash, gotExtra, herr := fileDigestsVerified(ctx, quarantinePath, qInfo, extraAlg)
	if herr != nil {
		restored, msg := restore()
		if isCtxCancelled(ctx, herr) && restored {
			return false, true, "任务取消或服务停机，已还原并退回待核验队列；" + msg
		}
		if isCtxCancelled(ctx, herr) && !restored {
			return false, false, "任务取消且还原隔离文件失败，需人工核实；" + msg
		}
		return false, false, "隔离文件内容哈希读取失败，已拦截删除；" + msg
	}
	if !strings.EqualFold(gotHash, expectedHash) {
		_, msg := restore()
		return false, false, "隔离文件内容哈希不符（TOCTOU 替换），已拦截删除；" + msg
	}
	if strings.TrimSpace(extraAlg) != "" && strings.TrimSpace(extraWant) != "" && !strings.EqualFold(gotExtra, strings.TrimSpace(extraWant)) {
		_, msg := restore()
		return false, false, fmt.Sprintf("隔离文件 %s 摘要与目标不符，已拦截删除；%s", extraAlg, msg)
	}
	if err := os.Remove(quarantinePath); err != nil {
		_, msg := restore()
		return false, false, "移除隔离文件失败：" + SanitizeErrForLog(err) + "；" + msg
	}
	return true, false, ""
}

func fileDigestsVerified(ctx context.Context, p string, expectedLinfo os.FileInfo, extraAlg string) (sha256Hex, extraHex string, err error) {
	f, err := os.Open(p)
	if err != nil {
		return "", "", err
	}
	defer f.Close()
	fi, serr := f.Stat()
	if serr != nil {
		return "", "", serr
	}
	if expectedLinfo != nil && (fi.IsDir() || !os.SameFile(expectedLinfo, fi)) {
		return "", "", errors.New("file identity changed before hashing (TOCTOU)")
	}
	h256 := sha256.New()
	alg := strings.ToLower(strings.TrimSpace(extraAlg))
	var extraW io.Writer
	var h1 = sha1.New()
	var hmd5 = md5.New()
	var hgcid *gcidCalcWriter
	switch alg {
	case "sha1":
		extraW = h1
	case "md5":
		extraW = hmd5
	case "gcid":
		hgcid = newGCIDCalcWriter(fi.Size())
		extraW = hgcid
	}
	mw := io.Writer(h256)
	if extraW != nil {
		mw = io.MultiWriter(h256, extraW)
	}
	if _, cerr := io.Copy(mw, ctxReader{ctx: ctx, r: f}); cerr != nil {
		return "", "", cerr
	}
	sha256Hex = hex.EncodeToString(h256.Sum(nil))
	switch alg {
	case "sha1":
		extraHex = hex.EncodeToString(h1.Sum(nil))
	case "md5":
		extraHex = hex.EncodeToString(hmd5.Sum(nil))
	case "gcid":
		extraHex = hgcid.Hex()
	}
	return sha256Hex, extraHex, nil
}

func joinMappedServerPath(serverPrefix, suffix string) string {
	sp := strings.TrimSpace(serverPrefix)
	isWin := strings.Contains(sp, `\`) || (len(sp) >= 2 && sp[1] == ':')
	if isWin {
		base := strings.TrimRight(sp, `\/`)
		tail := strings.ReplaceAll(strings.TrimLeft(suffix, `\/`), "/", `\`)
		if tail == "" {
			if len(base) == 2 && base[1] == ':' {
				return base + `\`
			}
			return base
		}
		return base + `\` + tail
	}
	base := strings.TrimRight(sp, "/")
	tail := strings.TrimLeft(suffix, "/")
	if tail == "" {
		if base == "" {
			return "/"
		}
		return base
	}
	if base == "" {
		return "/" + tail
	}
	return base + "/" + tail
}

func (r *Runner) resolveMediaRefreshPath(storageID, relPath string) string {
	if strings.TrimSpace(relPath) == "" || strings.TrimSpace(storageID) == "" {
		return relPath
	}
	if mw, merr := r.db.GetMediaWarpSettings(); merr == nil {
		normRel := cleanSlashPath(relPath)
		bestLen := -1
		bestTarget := ""
		matched := false
		for _, pm := range mw.PathMappings {
			if pm.StorageID != storageID || strings.TrimSpace(pm.ServerPrefix) == "" {
				continue
			}
			pfx := strings.TrimSuffix(cleanSlashPath(pm.StoragePrefix), "/")
			if pfx == "" || pfx == "/" {
				if 0 > bestLen {
					bestLen = 0
					bestTarget = joinMappedServerPath(pm.ServerPrefix, normRel)
					matched = true
				}
			} else if normRel == pfx || strings.HasPrefix(normRel, pfx+"/") {
				if len(pfx) > bestLen {
					bestLen = len(pfx)
					bestTarget = joinMappedServerPath(pm.ServerPrefix, strings.TrimPrefix(normRel, pfx))
					matched = true
				}
			}
		}
		if matched {
			return bestTarget
		}
	}
	if st, serr := r.db.GetStorage(storageID, false); serr == nil && st.DriverType == "local" && strings.TrimSpace(st.Config.RootPath) != "" {
		if joined, jerr := storage.SafeJoin(st.Config.RootPath, relPath); jerr == nil {
			return joined
		}
	}
	return relPath
}

func newRunID() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return "r_" + hex.EncodeToString(b)
}

// EventFunc pushes real-time updates to SSE subscribers.
type EventFunc func(eventType string, payload any)

// RunOverrides allows Webhook (e.g. SmartStrm a_task) to override per-run task options.
type RunOverrides struct {
	DirTimeCheck   *bool                     `json:"dir_time_check,omitempty"`
	Incremental    *bool                     `json:"incremental,omitempty"`
	KeepLocalAsset *bool                     `json:"keep_local_asset,omitempty"`
	Plugins        map[string]map[string]any `json:"plugins,omitempty"`
	MediaExts      []string                  `json:"media_ext,omitempty"`
	CopyExts       []string                  `json:"copy_ext,omitempty"`
	URLEncode      *bool                     `json:"url_encode,omitempty"`
	MediaSizeMB    *int                      `json:"media_size,omitempty"`
}

type queuedRun struct {
	ctx            context.Context
	pipelineID     string
	triggerSource  string
	subpath        string
	forceOverwrite bool
	overrides      *RunOverrides
	rec            store.RunRecord
}

// Runner orchestrates composable multi-module pipelines with per-task FIFO queueing.
type Runner struct {
	db         *store.DB
	emit       EventFunc
	mu         sync.Mutex
	wg         sync.WaitGroup
	stopping   bool
	restoring  bool
	running    map[string]context.CancelFunc
	queues     map[string][]queuedRun
	execMu     sync.Mutex
	activeExec int
}

// BeginMaintenance acquires an exclusive maintenance/restore gate if no pipeline is currently running.
func (r *Runner) BeginMaintenance() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.restoring {
		return fmt.Errorf("当前正在执行备份恢复，请稍后再试")
	}
	if len(r.running) > 0 {
		return fmt.Errorf("当前有正在运行的任务，请等待完成后再恢复备份")
	}
	r.restoring = true
	return nil
}

// EndMaintenance releases the maintenance/restore gate.
func (r *Runner) EndMaintenance() {
	r.mu.Lock()
	r.restoring = false
	r.mu.Unlock()
}

func (r *Runner) acquireGlobalSlot(ctx context.Context) (func(), bool) {
	sys, _ := r.db.GetSystemSettings()
	limit := sys.MaxTasks
	if limit < 1 {
		limit = 4
	}
	if limit > 16 {
		limit = 16
	}
	for {
		r.execMu.Lock()
		if r.activeExec < limit {
			r.activeExec++
			r.execMu.Unlock()
			var once sync.Once
			return func() {
				once.Do(func() {
					r.execMu.Lock()
					if r.activeExec > 0 {
						r.activeExec--
					}
					r.execMu.Unlock()
				})
			}, true
		}
		r.execMu.Unlock()
		t := time.NewTimer(50 * time.Millisecond)
		select {
		case <-ctx.Done():
			t.Stop()
			return func() {}, false
		case <-t.C:
		}
	}
}

func NewRunner(db *store.DB, emit EventFunc) *Runner {
	if emit == nil {
		emit = func(string, any) {}
	}
	return &Runner{
		db:      db,
		emit:    emit,
		running: make(map[string]context.CancelFunc),
		queues:  make(map[string][]queuedRun),
	}
}

// IsRunning reports whether a pipeline is currently executing.
func (r *Runner) IsRunning(pipelineID string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, ok := r.running[pipelineID]
	return ok
}

// Cancel stops an active pipeline run cooperatively and marks queued DB rows cancelled.
func (r *Runner) Cancel(pipelineID string) bool {
	r.mu.Lock()
	dropped := r.queues[pipelineID]
	delete(r.queues, pipelineID)
	cancel, ok := r.running[pipelineID]
	r.mu.Unlock()

	for _, qr := range dropped {
		qr.rec.Status = "cancelled"
		qr.rec.Detail = "任务已手动取消（未开始执行）"
		_ = r.db.FinishRun(qr.rec)
		r.emitRun(qr.rec)
	}
	if ok {
		cancel()
		return true
	}
	return len(dropped) > 0
}

// Shutdown cancels all running and queued pipelines and waits until active runs persist their final state.
func (r *Runner) Shutdown(ctx context.Context) {
	r.mu.Lock()
	r.stopping = true
	var dropped []queuedRun
	for pid, q := range r.queues {
		dropped = append(dropped, q...)
		delete(r.queues, pid)
	}
	cancels := make([]context.CancelFunc, 0, len(r.running))
	for _, cancel := range r.running {
		cancels = append(cancels, cancel)
	}
	r.mu.Unlock()

	for _, qr := range dropped {
		qr.rec.Status = "cancelled"
		qr.rec.Detail = "服务停止，排队任务已取消"
		_ = r.db.FinishRun(qr.rec)
	}
	for _, cancel := range cancels {
		cancel()
	}
	done := make(chan struct{})
	go func() {
		r.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
	}
}

// HasActiveRuns returns true if any pipeline is currently executing.
func (r *Runner) HasActiveRuns() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.running) > 0
}

// Run executes a pipeline asynchronously (queueing if already busy) or synchronously depending on syncMode.
func (r *Runner) Run(ctx context.Context, pipelineID, triggerSource, subpath string, forceOverwrite, syncMode bool) (store.RunRecord, error) {
	return r.RunWithOverrides(ctx, pipelineID, triggerSource, subpath, forceOverwrite, syncMode, nil)
}

func isAutoTriggerSource(src string) bool {
	s := strings.ToLower(strings.TrimSpace(src))
	if s == "webhook" || strings.HasPrefix(s, "webhook:") {
		return true
	}
	switch s {
	case "cron", "interval", "watch", "watcher", "subscription":
		return true
	default:
		return false
	}
}

// RunWithOverrides triggers a pipeline run with optional per-run Webhook parameter overrides.
func (r *Runner) RunWithOverrides(ctx context.Context, pipelineID, triggerSource, subpath string, forceOverwrite, syncMode bool, overrides *RunOverrides) (store.RunRecord, error) {
	p, err := r.db.GetPipeline(pipelineID)
	if err != nil {
		return store.RunRecord{}, err
	}
	if !p.Enabled && isAutoTriggerSource(triggerSource) {
		msg := fmt.Sprintf("任务「%s」已暂停，已跳过自动触发（%s）", p.Name, triggerSource)
		r.log("", p.ID, p.Name, "info", msg)
		return store.RunRecord{}, errors.New(msg)
	}
	rec := store.RunRecord{
		ID:            newRunID(),
		TaskID:        p.ID,
		TaskName:      p.Name,
		TriggerSource: triggerSource,
		Subpath:       subpath,
		Status:        "running",
		Start:         time.Now().Format(time.RFC3339),
	}

	alreadyCreated := false
	r.mu.Lock()
	if r.stopping {
		r.mu.Unlock()
		return store.RunRecord{}, fmt.Errorf("服务正在停止，已拒绝启动新任务「%s」", p.Name)
	}
	if r.restoring {
		r.mu.Unlock()
		return store.RunRecord{}, fmt.Errorf("系统正在恢复备份快照，已暂停启动新任务「%s」", p.Name)
	}
	if _, busy := r.running[pipelineID]; busy {
		if syncMode {
			r.mu.Unlock()
			return store.RunRecord{}, fmt.Errorf("任务「%s」已在运行中", p.Name)
		}
		if len(r.queues[pipelineID]) >= 16 {
			r.mu.Unlock()
			return store.RunRecord{}, fmt.Errorf("任务「%s」排队已满（最多 16 项）", p.Name)
		}
		rec.Status = "queued"
		rec.Detail = "任务运行中，已自动加入串行队列"
		r.mu.Unlock()
		if err := r.db.CreateRun(rec); err != nil {
			return store.RunRecord{}, err
		}
		alreadyCreated = true
		r.mu.Lock()
		wasStopping := r.stopping
		if wasStopping || r.restoring {
			r.mu.Unlock()
			rec.Status = "cancelled"
			if wasStopping {
				rec.Detail = "服务正在停止，排队任务已取消"
				_ = r.db.FinishRun(rec)
				return store.RunRecord{}, fmt.Errorf("服务正在停止，已拒绝启动新任务「%s」", p.Name)
			}
			rec.Detail = "系统正在恢复备份快照，排队任务已取消"
			_ = r.db.FinishRun(rec)
			return store.RunRecord{}, fmt.Errorf("系统正在恢复备份快照，已暂停启动新任务「%s」", p.Name)
		}
		if _, stillBusy := r.running[pipelineID]; stillBusy {
			if len(r.queues[pipelineID]) >= 16 {
				r.mu.Unlock()
				rec.Status = "cancelled"
				rec.Detail = "任务排队已满（最多 16 项），已取消"
				_ = r.db.FinishRun(rec)
				return store.RunRecord{}, fmt.Errorf("任务「%s」排队已满（最多 16 项）", p.Name)
			}
			r.queues[pipelineID] = append(r.queues[pipelineID], queuedRun{
				ctx: ctx, pipelineID: pipelineID, triggerSource: triggerSource,
				subpath: subpath, forceOverwrite: forceOverwrite, overrides: overrides, rec: rec,
			})
			r.mu.Unlock()
			r.emitRun(rec)
			return rec, nil
		}
		rec.Status = "running"
		rec.Detail = ""
	}
	runCtx, cancel := context.WithCancel(ctx)
	r.running[pipelineID] = cancel
	// Increment wg under r.mu BEFORE releasing lock so Shutdown's wg.Wait() never races Add (both sync and async).
	r.wg.Add(1)
	r.mu.Unlock()
	if alreadyCreated {
		_ = r.db.MarkRunRunning(rec.ID)
	} else {
		_ = r.db.CreateRun(rec)
	}
	r.emitRun(rec)

	cancelQueuedLocked := func(pid string) []queuedRun {
		rem := r.queues[pid]
		delete(r.queues, pid)
		delete(r.running, pid)
		return rem
	}
	var drainNext func()
	drainNext = func() {
		r.mu.Lock()
		if r.stopping || r.restoring {
			rem := cancelQueuedLocked(pipelineID)
			r.mu.Unlock()
			for _, rq := range rem {
				rq.rec.Status = "cancelled"
				rq.rec.Detail = "服务停止或维护中，排队任务已取消"
				_ = r.db.FinishRun(rq.rec)
				r.emitRun(rq.rec)
			}
			return
		}
		q := r.queues[pipelineID]
		if len(q) == 0 {
			delete(r.running, pipelineID)
			r.mu.Unlock()
			return
		}
		next := q[0]
		r.queues[pipelineID] = q[1:]
		nextCtx, nextCancel := context.WithCancel(next.ctx)
		r.running[pipelineID] = nextCancel
		r.wg.Add(1)
		r.mu.Unlock()
		nextP, err := r.db.GetPipeline(pipelineID)
		if err != nil {
			next.rec.Status = "error"
			next.rec.Detail = "任务已不存在，排队项中止"
			_ = r.db.FinishRun(next.rec)
			r.emitRun(next.rec)
			r.mu.Lock()
			rem := cancelQueuedLocked(pipelineID)
			r.mu.Unlock()
			for _, rq := range rem {
				rq.rec.Status = "cancelled"
				rq.rec.Detail = "任务已不存在"
				_ = r.db.FinishRun(rq.rec)
				r.emitRun(rq.rec)
			}
			nextCancel()
			r.wg.Done()
			return
		}
		if !nextP.Enabled && isAutoTriggerSource(next.triggerSource) {
			next.rec.Status = "cancelled"
			next.rec.Detail = "任务已暂停，已跳过排队的自动触发"
			_ = r.db.FinishRun(next.rec)
			r.emitRun(next.rec)
			var autoCancelled []queuedRun
			var keepManual []queuedRun
			stoppedNow := false
			r.mu.Lock()
			if r.stopping || r.restoring {
				stoppedNow = true
				autoCancelled = cancelQueuedLocked(pipelineID)
			} else {
				for _, rq := range r.queues[pipelineID] {
					if isAutoTriggerSource(rq.triggerSource) {
						autoCancelled = append(autoCancelled, rq)
					} else {
						keepManual = append(keepManual, rq)
					}
				}
				if len(keepManual) > 0 {
					r.queues[pipelineID] = keepManual
				} else {
					delete(r.queues, pipelineID)
					delete(r.running, pipelineID)
				}
			}
			r.mu.Unlock()
			for _, rq := range autoCancelled {
				rq.rec.Status = "cancelled"
				if stoppedNow {
					rq.rec.Detail = "服务停止或维护中，排队任务已取消"
				} else {
					rq.rec.Detail = "任务已暂停，已跳过排队的自动触发"
				}
				_ = r.db.FinishRun(rq.rec)
				r.emitRun(rq.rec)
			}
			nextCancel()
			r.wg.Done()
			if !stoppedNow && len(keepManual) > 0 {
				drainNext()
			}
			return
		}
		r.mu.Lock()
		if r.stopping || r.restoring {
			rem := cancelQueuedLocked(pipelineID)
			r.mu.Unlock()
			next.rec.Status = "cancelled"
			next.rec.Detail = "服务停止或维护中，排队任务已取消"
			_ = r.db.FinishRun(next.rec)
			r.emitRun(next.rec)
			for _, rq := range rem {
				rq.rec.Status = "cancelled"
				rq.rec.Detail = "服务停止或维护中，排队任务已取消"
				_ = r.db.FinishRun(rq.rec)
				r.emitRun(rq.rec)
			}
			nextCancel()
			r.wg.Done()
			return
		}
		r.mu.Unlock()
		next.rec.Status = "running"
		_ = r.db.MarkRunRunning(next.rec.ID)
		r.emitRun(next.rec)
		go func() {
			defer r.wg.Done()
			r.runLoop(nextCtx, nextCancel, nextP, next.rec, next.subpath, next.forceOverwrite, next.overrides)
		}()
	}

	if syncMode {
		defer func() {
			cancel()
			drainNext()
			r.wg.Done()
		}()
		res := r.execute(runCtx, p, rec, subpath, forceOverwrite, overrides)
		return res, nil
	}
	go func() {
		defer func() {
			cancel()
			drainNext()
			r.wg.Done()
		}()
		_ = r.execute(runCtx, p, rec, subpath, forceOverwrite, overrides)
	}()
	return rec, nil
}

func (r *Runner) runLoop(ctx context.Context, cancel context.CancelFunc, p store.Pipeline, rec store.RunRecord, subpath string, forceOverwrite bool, overrides *RunOverrides) {
	defer func() {
		if rv := recover(); rv != nil {
			r.mu.Lock()
			rem := r.queues[p.ID]
			delete(r.queues, p.ID)
			delete(r.running, p.ID)
			r.mu.Unlock()
			for _, rq := range rem {
				rq.rec.Status = "cancelled"
				rq.rec.Detail = "前置运行异常中止，排队任务已取消"
				_ = r.db.FinishRun(rq.rec)
				r.emitRun(rq.rec)
			}
			r.log(rec.ID, p.ID, p.Name, "err", fmt.Sprintf("调度协程异常中止：%v", rv))
		}
	}()
	for {
		_ = r.execute(ctx, p, rec, subpath, forceOverwrite, overrides)
		cancel()
		r.mu.Lock()
		if r.stopping || r.restoring {
			rem := r.queues[p.ID]
			delete(r.queues, p.ID)
			delete(r.running, p.ID)
			r.mu.Unlock()
			for _, rq := range rem {
				rq.rec.Status = "cancelled"
				rq.rec.Detail = "服务停止或维护中，排队任务已取消"
				_ = r.db.FinishRun(rq.rec)
				r.emitRun(rq.rec)
			}
			return
		}
		q := r.queues[p.ID]
		if len(q) == 0 {
			delete(r.running, p.ID)
			r.mu.Unlock()
			return
		}
		next := q[0]
		r.queues[p.ID] = q[1:]
		ctx, cancel = context.WithCancel(next.ctx)
		r.running[p.ID] = cancel
		r.mu.Unlock()
		nextP, err := r.db.GetPipeline(p.ID)
		if err != nil {
			next.rec.Status = "error"
			next.rec.Detail = "任务已不存在，排队项中止"
			_ = r.db.FinishRun(next.rec)
			r.emitRun(next.rec)
			r.mu.Lock()
			rem := r.queues[p.ID]
			delete(r.queues, p.ID)
			delete(r.running, p.ID)
			r.mu.Unlock()
			for _, rq := range rem {
				rq.rec.Status = "cancelled"
				rq.rec.Detail = "任务已不存在"
				_ = r.db.FinishRun(rq.rec)
				r.emitRun(rq.rec)
			}
			cancel()
			return
		}
		if !nextP.Enabled && isAutoTriggerSource(next.triggerSource) {
			next.rec.Status = "cancelled"
			next.rec.Detail = "任务已暂停，已跳过排队的自动触发"
			_ = r.db.FinishRun(next.rec)
			r.emitRun(next.rec)
			var autoCancelled []queuedRun
			var promoted *queuedRun
			r.mu.Lock()
			var keepManual []queuedRun
			for _, rq := range r.queues[p.ID] {
				if isAutoTriggerSource(rq.triggerSource) {
					autoCancelled = append(autoCancelled, rq)
				} else {
					keepManual = append(keepManual, rq)
				}
			}
			if len(keepManual) > 0 {
				pr := keepManual[0]
				promoted = &pr
				if len(keepManual) > 1 {
					r.queues[p.ID] = keepManual[1:]
				} else {
					delete(r.queues, p.ID)
				}
			} else {
				delete(r.queues, p.ID)
				delete(r.running, p.ID)
			}
			r.mu.Unlock()
			for _, rq := range autoCancelled {
				rq.rec.Status = "cancelled"
				rq.rec.Detail = "任务已暂停，已跳过排队的自动触发"
				_ = r.db.FinishRun(rq.rec)
				r.emitRun(rq.rec)
			}
			cancel()
			if promoted != nil {
				nextP2, err2 := r.db.GetPipeline(p.ID)
				if err2 == nil {
					r.mu.Lock()
					if r.stopping || r.restoring {
						rem := r.queues[p.ID]
						delete(r.queues, p.ID)
						delete(r.running, p.ID)
						r.mu.Unlock()
						promoted.rec.Status = "cancelled"
						promoted.rec.Detail = "服务停止或维护中，排队任务已取消"
						_ = r.db.FinishRun(promoted.rec)
						r.emitRun(promoted.rec)
						for _, rq := range rem {
							rq.rec.Status = "cancelled"
							rq.rec.Detail = "服务停止或维护中，排队任务已取消"
							_ = r.db.FinishRun(rq.rec)
							r.emitRun(rq.rec)
						}
						return
					}
					p, rec, subpath, forceOverwrite, overrides = nextP2, promoted.rec, promoted.subpath, promoted.forceOverwrite, promoted.overrides
					ctx, cancel = context.WithCancel(promoted.ctx)
					r.running[p.ID] = cancel
					r.mu.Unlock()
					rec.Status = "running"
					_ = r.db.MarkRunRunning(rec.ID)
					r.emitRun(rec)
					continue
				}
				r.mu.Lock()
				rem := r.queues[p.ID]
				delete(r.queues, p.ID)
				delete(r.running, p.ID)
				r.mu.Unlock()
				promoted.rec.Status = "error"
				promoted.rec.Detail = "任务已不存在"
				_ = r.db.FinishRun(promoted.rec)
				r.emitRun(promoted.rec)
				for _, rq := range rem {
					rq.rec.Status = "cancelled"
					rq.rec.Detail = "任务已不存在"
					_ = r.db.FinishRun(rq.rec)
					r.emitRun(rq.rec)
				}
			}
			return
		}
		p, rec, subpath, forceOverwrite, overrides = nextP, next.rec, next.subpath, next.forceOverwrite, next.overrides
		rec.Status = "running"
		_ = r.db.MarkRunRunning(rec.ID)
		r.emitRun(rec)
	}
}

func (r *Runner) emitRun(rec store.RunRecord) {
	r.emit("run", store.FormatRunRecordForDisplay(rec))
}

func (r *Runner) log(runID, taskID, taskName, lvl, msg string) {
	line, err := r.db.AppendLog(runID, taskID, taskName, lvl, msg)
	if err == nil {
		r.emit("log", line)
	}
}

func (r *Runner) execute(ctx context.Context, p store.Pipeline, rec store.RunRecord, subpath string, forceOverwrite bool, overrides *RunOverrides) (retRec store.RunRecord) {
	start := time.Now()
	releaseSlot, slotOK := r.acquireGlobalSlot(ctx)
	if !slotOK {
		rec.Status = "cancelled"
		rec.Detail = "等待全局并发槽位时已取消"
		rec.Duration = time.Since(start).Round(time.Second).String()
		_ = r.db.FinishRun(rec)
		r.emitRun(rec)
		return rec
	}
	defer releaseSlot()
	defer func() {
		if pv := recover(); pv != nil {
			errMsg := fmt.Sprintf("任务执行发生内部异常：%v", pv)
			rec.Status = "error"
			rec.Fail++
			rec.ErrorMessage = errMsg
			rec.Detail = errMsg
			rec.Duration = time.Since(start).Round(time.Second).String()
			_ = r.db.FinishRun(rec)
			_ = r.db.UpdatePipelineStatus(p.ID, "error", "", "刚刚", "")
			r.emit("pipeline", map[string]any{"id": p.ID, "status": "error", "activeStep": ""})
			r.emitRun(rec)
			r.log(rec.ID, p.ID, p.Name, "err", errMsg)
			retRec = rec
		}
	}()

	if p.Workflow != nil && len(p.Workflow.Nodes) > 0 {
		return r.executeWorkflowV2(ctx, p, rec, subpath, forceOverwrite, overrides)
	}

	mods := NormalizePipelineModules(p)
	updateStep := func(step string) {
		_ = r.db.UpdatePipelineStatus(p.ID, "running", step, "正在运行", "")
		r.emit("pipeline", map[string]any{"id": p.ID, "status": "running", "activeStep": step})
	}

	// Only modules that read source storage require srcSt/srcDrv to be online.
	_, hasBackup := HasModule(mods, "file_sync")
	strmMod, hasStrm := HasModule(mods, "strm_gen")
	sidecarMod, hasSidecar := HasModule(mods, "sidecar_sync")
	metaMod, hasMeta := HasModule(mods, "metadata_scrape")
	metaCompleteMod, _ := HasModule(mods, "metadata_complete")
	metaZhMod, _ := HasModule(mods, "metadata_zh")
	coverMod, hasCover := HasModule(mods, "cover_extract")
	fixMod, hasFix := HasModule(mods, "filename_fix")
	renameMod, hasRename := HasModule(mods, "strm_rename")
	rewriteMod, hasRewrite := HasModule(mods, "strm_rewrite")
	isoMod, hasISO := HasModule(mods, "iso_compat")
	kwMod, hasKW := HasModule(mods, "keyword_filter")
	rateMod, hasRate := HasModule(mods, "rate_limit")
	refreshMod, _ := HasModule(mods, "media_refresh")
	cleanupMod, hasCleanup := HasModule(mods, "source_cleanup")

	needsSource := hasBackup || hasStrm || hasMeta
	var srcSt store.Storage
	var srcDrv storage.Driver
	if needsSource {
		var err error
		srcSt, err = r.db.GetStorage(p.SrcStorage, true)
		if err != nil {
			rec.Status = "error"
			rec.ErrorMessage = "来源存储不存在"
			rec.Detail = rec.ErrorMessage
			rec.Duration = time.Since(start).Round(time.Second).String()
			_ = r.db.FinishRun(rec)
			_ = r.db.UpdatePipelineStatus(p.ID, "error", "", "刚刚", "")
			r.emit("pipeline", map[string]any{"id": p.ID, "status": "error", "activeStep": ""})
			r.emitRun(rec)
			return rec
		}
		if p.MountCheck && srcSt.DriverType == "local" {
			srcSt.MountGuard = true
			if p.MountFile != "" {
				srcSt.Config.MountFile = p.MountFile
			}
		}
		srcDrv, err = storage.OpenDriverWithDB(r.db, srcSt)
		if err != nil {
			rec.Status = "offline"
			rec.ErrorMessage = SanitizeErrForLog(err)
			rec.Detail = rec.ErrorMessage
			_ = r.db.FinishRun(rec)
			_ = r.db.UpdatePipelineStatus(p.ID, "offline", "", "刚刚", "等待存储恢复")
			r.emit("pipeline", map[string]any{"id": p.ID, "status": "offline", "activeStep": ""})
			r.emitRun(rec)
			return rec
		}
		if _, err := srcDrv.Ping(ctx); err != nil {
			rec.Status = "offline"
			rec.ErrorMessage = "来源存储离线或防掉盘校验未通过，已自动暂停保护"
			rec.Detail = rec.ErrorMessage
			_ = r.db.UpdateStorageHealth(srcSt.ID, "offline", 0, SanitizeErrForLog(err))
			_ = r.db.UpdatePipelineStatus(p.ID, "offline", "", "刚刚", "等待存储恢复")
			_ = r.db.FinishRun(rec)
			r.emit("pipeline", map[string]any{"id": p.ID, "status": "offline", "activeStep": ""})
			r.emitRun(rec)
			r.log(rec.ID, p.ID, p.Name, "warn", rec.ErrorMessage)
			return rec
		}
	}

	scanRoot := p.SrcPath
	if subpath != "" {
		for _, seg := range strings.Split(strings.ReplaceAll(subpath, "\\", "/"), "/") {
			if seg == ".." {
				rec.Status = "error"
				rec.ErrorMessage = "子目录路径不合法"
				rec.Detail = rec.ErrorMessage
				_ = r.db.FinishRun(rec)
				_ = r.db.UpdatePipelineStatus(p.ID, "error", "", "刚刚", "")
				r.emit("pipeline", map[string]any{"id": p.ID, "status": "error", "activeStep": ""})
				r.emitRun(rec)
				return rec
			}
		}
		scanRoot = filepath.ToSlash(filepath.Join(p.SrcPath, subpath))
	}

	// Load and merge global plugins with task-level plugin overrides.
	globalPlugins, _ := r.db.ListPlugins()
	effPlugins := EffectivePlugins(globalPlugins, p.PluginOverrides)

	sys, _ := r.db.GetSystemSettings()
	// Inherit global default scan/filter & safety guardrails unless task explicitly enables override.
	if !p.Filter.Override {
		if sys.DefaultScanConc > 0 {
			p.Filter.ScanConc = sys.DefaultScanConc
		}
		if sys.DefaultSubConc > 0 {
			p.Filter.SubConc = sys.DefaultSubConc
		}
		if sys.DefaultDelayMs > 0 {
			p.Filter.DelayMs = sys.DefaultDelayMs
		}
		p.Filter.Jitter = sys.DefaultJitter
		if p.Filter.IgnoreRegex == "" && sys.DefaultIgnoreRegex != "" {
			p.Filter.IgnoreRegex = sys.DefaultIgnoreRegex
		}
		if strings.TrimSpace(p.Filter.MinSize) == "" && sys.MediaMinSizeMB > 0 {
			p.Filter.MinSize = strconv.Itoa(sys.MediaMinSizeMB)
			p.Filter.MinUnit = "MB"
		}
	}
	if !p.Safety.Override {
		p.Safety.BlockOnError = sys.DefaultBlockOnError
		p.Safety.BlockFlatConflict = sys.DefaultBlockFlatConflict
		if sys.DefaultMaxDeletePct > 0 {
			p.Safety.MaxDeletePct = sys.DefaultMaxDeletePct
		}
		if sys.DefaultMinFileCount > 0 {
			p.Safety.MinFileCount = sys.DefaultMinFileCount
		}
		if sys.DefaultGraceRuns > 0 {
			p.Safety.GraceRuns = sys.DefaultGraceRuns
		}
	}

	// Explicitly disabled rule modules in task override global default-enabled plugins.
	disableRuleIfExplicit := func(modType, pluginID string) {
		for _, m := range mods {
			if m.Type == modType && !m.Enabled {
				effPlugins[pluginID] = ResolvedPlugin{ID: pluginID, Enabled: false, Config: m.Config}
				return
			}
		}
	}
	disableRuleIfExplicit("filename_fix", "ext_clean")
	disableRuleIfExplicit("strm_rename", "ext_name")
	disableRuleIfExplicit("strm_rewrite", "ext_rewrite")
	disableRuleIfExplicit("iso_compat", "ext_iso")
	disableRuleIfExplicit("keyword_filter", "ext_skip")
	disableRuleIfExplicit("rate_limit", "ext_delay")

	// Apply inline module configs seamlessly onto effective options.
	fileSyncMod, hasFileSyncMod := HasModule(mods, "file_sync")
	if hasFileSyncMod && len(fileSyncMod.Config) > 0 {
		if wm := cfgStr(fileSyncMod.Config, "writeMode", ""); wm != "" {
			p.Backup.WriteMode = wm
		}
		if _, ok := fileSyncMod.Config["ifMissing"]; ok {
			p.Backup.IfMissing = cfgBool(fileSyncMod.Config, "ifMissing", p.Backup.IfMissing)
		}
		if _, ok := fileSyncMod.Config["ifSizeDiff"]; ok {
			p.Backup.IfSizeDiff = cfgBool(fileSyncMod.Config, "ifSizeDiff", p.Backup.IfSizeDiff)
		}
		if _, ok := fileSyncMod.Config["ifNewer"]; ok {
			p.Backup.IfNewer = cfgBool(fileSyncMod.Config, "ifNewer", p.Backup.IfNewer)
		}
		if _, ok := fileSyncMod.Config["forceOverwrite"]; ok {
			p.Backup.ForceOverwrite = cfgBool(fileSyncMod.Config, "forceOverwrite", p.Backup.ForceOverwrite)
		}
		if _, ok := fileSyncMod.Config["slowMode"]; ok {
			p.Backup.SlowMode = cfgBool(fileSyncMod.Config, "slowMode", p.Backup.SlowMode)
		}
		if th := cfgInt(fileSyncMod.Config, "threads", 0); th > 0 {
			p.Backup.Threads = th
		}
	}
	// Workflow rule modules directly override global plugin defaults (AI & workflow friendly).
	if hasFix {
		effPlugins["ext_clean"] = ResolvedPlugin{ID: "ext_clean", Enabled: true, Config: fixMod.Config}
	}
	if hasRename {
		effPlugins["ext_name"] = ResolvedPlugin{ID: "ext_name", Enabled: true, Config: renameMod.Config}
	}
	if hasRewrite {
		effPlugins["ext_rewrite"] = ResolvedPlugin{ID: "ext_rewrite", Enabled: true, Config: rewriteMod.Config}
	}
	if hasISO {
		effPlugins["ext_iso"] = ResolvedPlugin{ID: "ext_iso", Enabled: true, Config: isoMod.Config}
	}
	if hasKW {
		effPlugins["ext_skip"] = ResolvedPlugin{ID: "ext_skip", Enabled: true, Config: kwMod.Config}
	}
	if hasRate {
		effPlugins["ext_delay"] = ResolvedPlugin{ID: "ext_delay", Enabled: true, Config: rateMod.Config}
	}
	if hasStrm && len(strmMod.Config) > 0 {
		if f := cfgStr(strmMod.Config, "format", ""); f != "" {
			p.Strm.Format = f
		}
		if cb := cfgStr(strmMod.Config, "customBase", ""); cb != "" {
			p.Strm.CustomBase = cb
		}
		if osrv := cfgStr(strmMod.Config, "overrideServer", ""); osrv != "" {
			p.Strm.OverrideServer = osrv
		}
		if st := cfgStr(strmMod.Config, "structure", ""); st != "" {
			p.Strm.Structure = st
		}
		if um := cfgStr(strmMod.Config, "updateMode", ""); um != "" {
			p.Strm.UpdateMode = um
			p.Strm.SyncDeleteCloud = (um == "sync")
		}
		if _, ok := strmMod.Config["dirTimeCheck"]; ok {
			p.Strm.DirTimeCheck = cfgBool(strmMod.Config, "dirTimeCheck", p.Strm.DirTimeCheck)
		}
		if _, ok := strmMod.Config["urlEncode"]; ok {
			p.Strm.URLEncode = cfgBool(strmMod.Config, "urlEncode", p.Strm.URLEncode)
		} else {
			p.Strm.URLEncode = sys.URLEncode
		}
		if _, ok := strmMod.Config["bdmvMerge"]; ok {
			p.Strm.BDMVMerge = cfgBool(strmMod.Config, "bdmvMerge", p.Strm.BDMVMerge)
		}
		if _, ok := strmMod.Config["overwrite"]; ok {
			p.Strm.Overwrite = cfgBool(strmMod.Config, "overwrite", p.Strm.Overwrite)
		}
		if _, ok := strmMod.Config["compareContent"]; ok {
			p.Strm.CompareContent = cfgBool(strmMod.Config, "compareContent", p.Strm.CompareContent)
		}
		if _, ok := strmMod.Config["preserveMtime"]; ok {
			p.Strm.PreserveMtime = cfgBool(strmMod.Config, "preserveMtime", p.Strm.PreserveMtime)
		}
		if _, ok := strmMod.Config["keepLocalAsset"]; ok {
			p.Strm.KeepLocalAsset = cfgBool(strmMod.Config, "keepLocalAsset", p.Strm.KeepLocalAsset)
			p.Strm.KeepLocal = p.Strm.KeepLocalAsset
		}
	}
	if hasCleanup {
		p.Backup.CleanEnabled = true
		p.Backup.CleanDays = cfgInt(cleanupMod.Config, "cleanDays", p.Backup.CleanDays)
		if cb := cfgStr(cleanupMod.Config, "cleanBase", ""); cb != "" {
			p.Backup.CleanBase = cb
		}
		p.Backup.RemoveEmptyParent = cfgBool(cleanupMod.Config, "removeEmptyParent", p.Backup.RemoveEmptyParent)
		if _, ok := cleanupMod.Config["maxParentDepth"]; ok {
			p.Backup.MaxParentDepth = cfgInt(cleanupMod.Config, "maxParentDepth", p.Backup.MaxParentDepth)
		}
		p.Backup.ForceRemoveNonEmpty = cfgBool(cleanupMod.Config, "forceRemoveNonEmpty", p.Backup.ForceRemoveNonEmpty)
	} else {
		p.Backup.CleanEnabled = false
	}

	// Priority: global defaults < task module configs < single-run Webhook overrides < forceOverwrite.
	if overrides != nil {
		if overrides.DirTimeCheck != nil {
			p.Strm.DirTimeCheck = *overrides.DirTimeCheck
		}
		if overrides.Incremental != nil {
			if *overrides.Incremental {
				p.Strm.UpdateMode = "incremental"
				p.Strm.SyncDeleteCloud = false
			} else if p.Strm.UpdateMode != "incremental" {
				// Never let external webhook overrides downgrade an incremental task into destructive sync-delete mode.
				p.Strm.UpdateMode = "sync"
				p.Strm.SyncDeleteCloud = true
			}
		}
		if overrides.KeepLocalAsset != nil {
			// Only allow more conservative direction (false -> true), never true -> false.
			if *overrides.KeepLocalAsset {
				p.Strm.KeepLocalAsset = true
				p.Strm.KeepLocal = true
			}
		}
		if overrides.URLEncode != nil {
			p.Strm.URLEncode = *overrides.URLEncode
		}
		if len(overrides.MediaExts) > 0 {
			p.Strm.MediaExts = overrides.MediaExts
		}
		if len(overrides.CopyExts) > 0 {
			p.Strm.CopyExts = overrides.CopyExts
		}
		if overrides.MediaSizeMB != nil {
			mb := clampInt(*overrides.MediaSizeMB, 0, 102400)
			p.Filter.MinSize = strconv.Itoa(mb)
			p.Filter.MinUnit = "MB"
		}
		effPlugins = ApplyWebhookPluginOverrides(effPlugins, overrides.Plugins)
		if hasWebhookFilterOverride(overrides) {
			p.Strm.UpdateMode = "incremental"
			p.Strm.SyncDeleteCloud = false
		}
	}

	executedLabels := make([]string, 0, len(mods))
	anyUpstreamExecuted := false
	totalExtraChanged := 0

	// Preserve subpath directory hierarchy on target & intermediate storage roots.
	effectiveTargetRoot := p.DstPath
	effectiveMidRoot := p.MidPath
	if subpath != "" {
		effectiveTargetRoot = filepath.ToSlash(filepath.Join(p.DstPath, subpath))
		midBase := p.MidPath
		if midBase == "" {
			midBase = "/"
		}
		effectiveMidRoot = filepath.ToSlash(filepath.Join(midBase, subpath))
	}

	// Global settings already loaded above as sys.
	maxRetries := sys.MaxRetries
	if maxRetries < 0 {
		maxRetries = 0
	} else if maxRetries > 20 {
		maxRetries = 20
	}

	// Step 1: File backup sync module (supports copy / atomic hardlink / symlink + worker pool + retries + due_at queue).
	if hasBackup {
		updateStep("backup")
		executedLabels = append(executedLabels, "备份同步")
		targetStID := p.DstStorage
		targetRoot := effectiveTargetRoot
		if hasStrm && p.MidStorage != "" {
			targetStID = p.MidStorage
			targetRoot = effectiveMidRoot
		}
		dstSt, dstErr := r.db.GetStorage(targetStID, true)
		if dstErr == nil && p.MountCheck && dstSt.DriverType == "local" {
			dstSt.MountGuard = true
			if p.MountFile != "" && dstSt.Config.MountFile == "" {
				dstSt.Config.MountFile = p.MountFile
			}
		}
		var dstDrv storage.Driver
		if dstErr == nil {
			dstDrv, dstErr = storage.OpenDriverWithDB(r.db, dstSt)
		}
		if dstErr != nil {
			rec.Fail++
			r.log(rec.ID, p.ID, p.Name, "err", "目标存储不可用："+SanitizeErrForLog(dstErr))
		} else if _, pingErr := dstDrv.Ping(ctx); pingErr != nil {
			rec.Fail++
			_ = r.db.UpdateStorageHealth(dstSt.ID, "offline", 0, SanitizeErrForLog(pingErr))
			r.log(rec.ID, p.ID, p.Name, "err", "目标存储离线或防掉盘校验未通过，已阻断写入："+SanitizeErrForLog(pingErr))
		} else {
			files, scanErr := walkStorage(ctx, srcDrv, scanRoot)
			if scanErr != nil {
				rec.Fail++
				r.log(rec.ID, p.ID, p.Name, "err", "扫描来源目录失败："+SanitizeErrForLog(scanErr))
			} else {
				filtered := filterEntries(files, p.Filter, effPlugins["ext_skip"])
				r.log(rec.ID, p.ID, p.Name, "info", fmt.Sprintf("开始模块 [文件备份同步]：%s（共 %d 个候选文件，并发 %d）", scanRoot, len(filtered), max(1, p.Backup.Threads)))
				workers := p.Backup.Threads
				if p.Backup.SlowMode || workers <= 0 {
					workers = 1
				}
				if workers > 8 {
					workers = 8
				}
				type syncOutcome struct {
					ok    int
					skip  int
					fail  int
					bytes int64
				}
				var resMu sync.Mutex
				var total syncOutcome
				jobs := make(chan storage.Entry)
				var wg sync.WaitGroup
				for w := 0; w < workers; w++ {
					wg.Add(1)
					go func() {
						defer wg.Done()
						for f := range jobs {
							if ctx.Err() != nil {
								return
							}
							rel := relUnderRoot(f.Path, scanRoot, f.Name)
							// Keep file_states key stable relative to p.SrcPath even for subpath runs.
							stateKey := relUnderRoot(f.Path, p.SrcPath, f.Name)
							dstRel := filepath.ToSlash(filepath.Join(targetRoot, rel))
							defIfMissing := p.Backup.IfMissing
							if !p.Backup.IfMissing && !p.Backup.IfSizeDiff && !p.Backup.IfNewer && !p.Backup.ForceOverwrite && !forceOverwrite {
								defIfMissing = true
							}
							act, observedDst, warnMsg, derr := decideSyncAction(ctx, dstDrv, dstRel, f, syncDecisionOpts{
								ifMissing:      defIfMissing,
								ifSizeDiff:     p.Backup.IfSizeDiff,
								ifNewer:        p.Backup.IfNewer,
								forceOverwrite: forceOverwrite || p.Backup.ForceOverwrite,
							})
							if derr != nil {
								r.log(rec.ID, p.ID, p.Name, "err", "同步失败："+f.Name+" ("+SanitizeErrForLog(derr)+")")
								resMu.Lock()
								total.fail++
								resMu.Unlock()
								continue
							}
							if warnMsg != "" {
								r.log(rec.ID, p.ID, p.Name, "warn", warnMsg+"："+f.Name)
							}
							if act == syncSkip {
								resMu.Lock()
								total.skip++
								resMu.Unlock()
								continue
							}
							var sz int64
							var localHash, targetHash, targetHashAlg string
							var streamOK bool
							var done bool
							var lastErr error
							allowOverwrite := act == syncOverwrite
							var precond storage.WritePrecondition
							if allowOverwrite && !(forceOverwrite || p.Backup.ForceOverwrite) && (observedDst.FileID != "" || observedDst.SizeByte > 0 || observedDst.MtimeNs > 0 || observedDst.Hash != "") {
								precond = storage.WritePrecondition{
									ExpectTargetVersion: true,
									ExpectedFileID:      observedDst.FileID,
									ExpectedSize:        observedDst.SizeByte,
									ExpectedMtimeNs:     observedDst.MtimeNs,
									ExpectedHash:        observedDst.Hash,
								}
							}
							if srcSt.DriverType == "local" {
								if resolvedSrc, serr := storage.SafeJoin(srcSt.Config.RootPath, f.Path); serr == nil {
									// Atomic temp-link + rename when both sides are local (re-verify MountGuard).
									if dstSt.DriverType == "local" && (p.Backup.WriteMode == "hardlink" || p.Backup.WriteMode == "symlink") {
										linked, skippedEx, blockedErr, warnMsg := tryAtomicLocalLink(ctx, dstSt, dstDrv, resolvedSrc, dstRel, p.Backup.WriteMode, allowOverwrite)
										if blockedErr != nil {
											r.log(rec.ID, p.ID, p.Name, "err", "同步失败："+f.Name+" ("+SanitizeErrForLog(blockedErr)+")")
											resMu.Lock()
											total.fail++
											resMu.Unlock()
											continue
										}
										if warnMsg != "" {
											r.log(rec.ID, p.ID, p.Name, "warn", warnMsg+"："+f.Name)
										}
										if skippedEx {
											resMu.Lock()
											total.skip++
											resMu.Unlock()
											continue
										}
										if linked {
											sz = f.SizeByte
											done = true
										}
									}
								}
							}
							var skippedExisting bool
							var writtenEntry storage.Entry
							if !done {
								needHash := p.Backup.CleanEnabled && srcSt.DriverType == "local" && p.Backup.WriteMode != "symlink" && p.Backup.WriteMode != "hardlink"
								upRes := copyStreamWithBinding(ctx, srcSt, dstSt, srcDrv, dstDrv, f, dstRel, allowOverwrite, needHash, precond, maxRetries, func(attempt int) {
									if attempt > 0 {
										ApplyDelay(ctx, effPlugins["ext_delay"], p.Filter.DelayMs, p.Filter.Jitter)
									}
								})
								if upRes.warnMsg != "" {
									r.log(rec.ID, p.ID, p.Name, "warn", upRes.warnMsg+"："+f.Name)
								}
								if upRes.skippedExisting {
									skippedExisting = true
								} else if upRes.err == nil {
									writtenEntry = upRes.written
									sz = upRes.size
									localHash = upRes.srcHash
									targetHash = upRes.targetHash
									targetHashAlg = upRes.targetHashAlg
									streamOK = upRes.streamOK
									done = true
								} else {
									lastErr = upRes.err
								}
							}
							if skippedExisting {
								resMu.Lock()
								total.skip++
								resMu.Unlock()
								continue
							}
							if !done {
								r.log(rec.ID, p.ID, p.Name, "err", "同步失败："+f.Name+" ("+SanitizeErrForLog(lastErr)+")")
								resMu.Lock()
								total.fail++
								resMu.Unlock()
								continue
							}
							_ = r.db.UpsertFileState(p.ID, stateKey, f.FileID, f.SizeByte, f.MtimeNs, localHash, "SYNCED")
							if p.Backup.CleanEnabled && srcSt.DriverType == "local" {
								if p.Backup.WriteMode == "symlink" || p.Backup.WriteMode == "hardlink" {
									r.log(rec.ID, p.ID, p.Name, "warn", "软/硬链接模式下已跳过源盘延迟清理入队，防止生成死链或误删："+f.Name)
								} else if !streamOK || localHash == "" || targetHash == "" || targetHashAlg == "" {
									r.log(rec.ID, p.ID, p.Name, "warn", "缺少可靠内容摘要一致性证明，已拒绝入队延迟清理："+f.Name)
								} else {
									baseTime := time.Now()
									if p.Backup.CleanBase == "created" && f.MtimeNs > 0 {
										baseTime = time.Unix(0, f.MtimeNs)
									}
									dueAt := baseTime.Add(time.Duration(max(0, p.Backup.CleanDays)) * 24 * time.Hour)
									if srcFull, serr := storage.SafeJoin(srcSt.Config.RootPath, f.Path); serr == nil {
										_, _ = r.db.EnqueueCleanup(store.CleanupItem{
											TaskID:        p.ID,
											Task:          p.Name,
											File:          srcFull,
											TargetRef:     targetStID + ":" + dstRel,
											ExpectedSize:  sz,
											ExpectedHash:  localHash,
											SourceSize:    f.SizeByte,
											SourceMtimeNs: f.MtimeNs,
											SourceHash:    localHash,
											SourceHashAlg: "sha256",
											TargetFileID:  writtenEntry.FileID,
											TargetHash:    targetHash,
											TargetHashAlg: targetHashAlg,
											Due:           dueAt.Format(time.RFC3339),
											Status:        "ready",
											Reason:        "远端落盘完成，到期并双校验后安全清理",
										})
									}
								}
							}
							resMu.Lock()
							total.ok++
							total.bytes += sz
							resMu.Unlock()
						}
					}()
				}
			sendLoop:
				for _, f := range filtered {
					select {
					case <-ctx.Done():
						rec.Status = "cancelled"
						break sendLoop
					case jobs <- f:
					}
				}
				close(jobs)
				wg.Wait()
				rec.OK += total.ok
				rec.Skip += total.skip
				rec.Fail += total.fail
				rec.BytesTotal += total.bytes
				anyUpstreamExecuted = true
			}
		}
	}

	// Execute action modules respecting the exact user/AI module order.
	openVerifiedDst := func(label string) (store.Storage, storage.Driver, bool) {
		dstSt, err := r.db.GetStorage(p.DstStorage, true)
		if err != nil {
			rec.Fail++
			r.log(rec.ID, p.ID, p.Name, "err", label+"目标存储不存在")
			return store.Storage{}, nil, false
		}
		if p.MountCheck && dstSt.DriverType == "local" {
			dstSt.MountGuard = true
			if p.MountFile != "" && dstSt.Config.MountFile == "" {
				dstSt.Config.MountFile = p.MountFile
			}
		}
		dstDrv, err := storage.OpenDriverWithDB(r.db, dstSt)
		if err != nil {
			rec.Fail++
			r.log(rec.ID, p.ID, p.Name, "err", label+"打开目标存储失败："+SanitizeErrForLog(err))
			return store.Storage{}, nil, false
		}
		if _, perr := dstDrv.Ping(ctx); perr != nil {
			rec.Fail++
			_ = r.db.UpdateStorageHealth(dstSt.ID, "offline", 0, SanitizeErrForLog(perr))
			r.log(rec.ID, p.ID, p.Name, "err", label+"目标存储离线或防掉盘校验未通过："+SanitizeErrForLog(perr))
			return store.Storage{}, nil, false
		}
		return dstSt, dstDrv, true
	}

	sortedMods := make([]store.TaskModule, len(mods))
	copy(sortedMods, mods)
	sort.SliceStable(sortedMods, func(i, j int) bool { return sortedMods[i].Order < sortedMods[j].Order })
	strmExecuted := false
	scanIncomplete := false

	for _, mod := range sortedMods {
		if !mod.Enabled || ctx.Err() != nil {
			continue
		}
		switch mod.Type {
		case "strm_gen":
			updateStep("strm")
			executedLabels = append(executedLabels, "STRM 生成")
			strmSrcID := p.SrcStorage
			strmSrcDrv := srcDrv
			strmScanRoot := scanRoot
			if hasBackup && p.MidStorage != "" {
				midSt, merr := r.db.GetStorage(p.MidStorage, true)
				if merr != nil {
					rec.Fail++
					r.log(rec.ID, p.ID, p.Name, "err", "中转存储不存在，跳过 STRM 生成："+SanitizeErrForLog(merr))
					strmSrcDrv = nil
				} else {
					if p.MountCheck && midSt.DriverType == "local" {
						midSt.MountGuard = true
						if p.MountFile != "" && midSt.Config.MountFile == "" {
							midSt.Config.MountFile = p.MountFile
						}
					}
					if midDrv, oerr := storage.OpenDriverWithDB(r.db, midSt); oerr != nil {
						rec.Fail++
						r.log(rec.ID, p.ID, p.Name, "err", "打开中转存储失败，跳过 STRM 生成："+SanitizeErrForLog(oerr))
						strmSrcDrv = nil
					} else if _, perr := midDrv.Ping(ctx); perr != nil {
						rec.Fail++
						r.log(rec.ID, p.ID, p.Name, "err", "中转存储离线，跳过 STRM 生成："+SanitizeErrForLog(perr))
						strmSrcDrv = nil
					} else {
						strmSrcID = p.MidStorage
						strmSrcDrv = midDrv
						strmScanRoot = effectiveMidRoot
					}
				}
			}
			if strmSrcDrv == nil {
				continue
			}
			dstSt, dstDrv, ok := openVerifiedDst("STRM 生成")
			if !ok {
				continue
			}
			runP := p
			if !hasSidecar {
				runP.Strm.Sub = false
				runP.Strm.Img = false
				runP.Strm.Nfo = false
				runP.Strm.Other = false
			}
			if subpath != "" && runP.Strm.Structure == "flat" && runP.Strm.UpdateMode == "sync" {
				runP.Strm.UpdateMode = "incremental"
				runP.Strm.SyncDeleteCloud = false
			}
			stateBaseDir := ""
			if subpath != "" && dstSt.DriverType == "local" && dstSt.Config.RootPath != "" {
				if j, jerr := storage.SafeJoin(dstSt.Config.RootPath, p.DstPath); jerr == nil {
					stateBaseDir = j
				}
			}
			r.log(rec.ID, p.ID, p.Name, "info", fmt.Sprintf("开始模块 [STRM 生成]（模式：%s，更新：%s）→ %s", runP.Strm.Format, runP.Strm.UpdateMode, effectiveTargetRoot))
			ss := r.ExecuteStrmModuleWithScope(
				ctx, runP, &rec, strmSrcID, strmSrcDrv, dstSt, dstDrv,
				strmScanRoot, effectiveTargetRoot, effPlugins,
				hasSidecar, sidecarMod.Config,
				hasCover, coverMod.Config,
				forceOverwrite,
				p.ID, subpath, stateBaseDir,
			)
			rec.OK += ss.Created
			rec.Skip += ss.Skipped
			rec.Fail += ss.Failed
			if ss.ScanIncomplete {
				scanIncomplete = true
				rec.Fail++
				r.log(rec.ID, p.ID, p.Name, "warn", "源目录扫描未完整完成，已标记本轮异常并阻止下游自动刷新")
			}
			anyUpstreamExecuted = true
			strmExecuted = true
			totalExtraChanged += ss.Deleted + ss.ExtraSynced + ss.CoversExtracted
			if ss.ExtraSynced > 0 {
				r.log(rec.ID, p.ID, p.Name, "ok", fmt.Sprintf("已同步刮削与字幕等附属文件 %d 个", ss.ExtraSynced))
			}
			if ss.Deleted > 0 {
				r.log(rec.ID, p.ID, p.Name, "info", fmt.Sprintf("同步生成已安全清理过期 STRM %d 个", ss.Deleted))
			}
			if ss.CoversExtracted > 0 {
				r.log(rec.ID, p.ID, p.Name, "ok", fmt.Sprintf("已提取视频封面 %d 张", ss.CoversExtracted))
			}
			if ss.SanitizedNames > 0 {
				r.log(rec.ID, p.ID, p.Name, "info", fmt.Sprintf("已修正非法文件名 %d 个", ss.SanitizedNames))
			}

		case "metadata_scrape":
			if plug, ok := effPlugins["ext_scrape"]; ok && !plug.Enabled {
				r.log(rec.ID, p.ID, p.Name, "info", "全局元数据刮削插件已停用，跳过自动刮削步骤")
				continue
			}
			updateStep("metadata")
			executedLabels = append(executedLabels, "自动刮削")
			scrapeCfg := cloneMap(effPlugins["ext_scrape"].Config)
			for k, v := range metaMod.Config {
				scrapeCfg[k] = v
			}
			if strings.TrimSpace(cfgStr(scrapeCfg, "source", "")) == "" {
				scrapeCfg["source"] = p.Metadata.Source
			}
			if strings.TrimSpace(cfgStr(scrapeCfg, "lang", "")) == "" {
				scrapeCfg["lang"] = p.Metadata.Lang
			}
			if _, ok := metaMod.Config["writeNfo"]; !ok {
				scrapeCfg["writeNfo"] = p.Metadata.WriteNfo
			}
			if _, ok := metaMod.Config["downloadPoster"]; !ok {
				scrapeCfg["downloadPoster"] = p.Metadata.DownloadPoster
			}
			if _, ok := metaMod.Config["keepExisting"]; !ok {
				scrapeCfg["keepExisting"] = p.Metadata.KeepExisting
			}
			src := cfgStr(scrapeCfg, "source", "tmdb")
			lang := cfgStr(scrapeCfg, "lang", sys.TmdbLang)
			r.log(rec.ID, p.ID, p.Name, "info", fmt.Sprintf("开始模块 [自动刮削]：%s（%s）", src, lang))
			_, dstDrv, ok := openVerifiedDst("自动刮削")
			if !ok {
				continue
			}
			scrapeSrcDrv := srcDrv
			scrapeSrcRoot := scanRoot
			if strmExecuted {
				scrapeSrcDrv = dstDrv
				scrapeSrcRoot = effectiveTargetRoot
			}
			okCnt, skipCnt, failCnt := RunMetadataScrape(ctx, r.db, scrapeSrcDrv, scrapeSrcRoot, dstDrv, effectiveTargetRoot, sys, scrapeCfg, p.Filter, effPlugins["ext_skip"], func(level, msg string) {
				r.log(rec.ID, p.ID, p.Name, level, msg)
			})
			rec.OK += okCnt
			rec.Skip += skipCnt
			rec.Fail += failCnt
			anyUpstreamExecuted = true

		case "metadata_complete":
			if plug, ok := effPlugins["ext_complete"]; ok && !plug.Enabled {
				r.log(rec.ID, p.ID, p.Name, "info", "全局插件 [刮削补全] 已停用，跳过该模块")
				continue
			}
			updateStep("metadata")
			executedLabels = append(executedLabels, "刮削补全")
			completeCfg := cloneMap(effPlugins["ext_complete"].Config)
			inheritMetaEnhanceConfig(completeCfg, effPlugins["ext_scrape"].Config)
			for k, v := range metaCompleteMod.Config {
				completeCfg[k] = v
			}
			r.log(rec.ID, p.ID, p.Name, "info", "开始模块 [刮削补全]")
			_, dstDrv, ok := openVerifiedDst("刮削补全")
			if !ok {
				continue
			}
			filled, skipped, failed := RunMetadataCompleteWithFilter(ctx, r.db, dstDrv, effectiveTargetRoot, sys, completeCfg, p.Filter, effPlugins["ext_skip"], nil)
			rec.OK += filled
			rec.Skip += skipped
			rec.Fail += failed
			anyUpstreamExecuted = true
			r.log(rec.ID, p.ID, p.Name, "ok", fmt.Sprintf("刮削补全完成：补齐 %d · 已有跳过 %d · 失败 %d", filled, skipped, failed))

		case "metadata_zh":
			if plug, ok := effPlugins["ext_zh"]; ok && !plug.Enabled {
				r.log(rec.ID, p.ID, p.Name, "info", "全局插件 [元数据汉化] 已停用，跳过该模块")
				continue
			}
			updateStep("metadata")
			executedLabels = append(executedLabels, "元数据汉化")
			zhCfg := cloneMap(effPlugins["ext_zh"].Config)
			inheritMetaEnhanceConfig(zhCfg, effPlugins["ext_scrape"].Config)
			for k, v := range metaZhMod.Config {
				zhCfg[k] = v
			}
			r.log(rec.ID, p.ID, p.Name, "info", "开始模块 [元数据汉化]")
			_, dstDrv, ok := openVerifiedDst("元数据汉化")
			if !ok {
				continue
			}
			updated, skipped, failed := RunMetadataZhWithDBFiltered(ctx, r.db, dstDrv, effectiveTargetRoot, sys, zhCfg, p.Filter, effPlugins["ext_skip"], nil)
			rec.OK += updated
			rec.Skip += skipped
			rec.Fail += failed
			anyUpstreamExecuted = true
			r.log(rec.ID, p.ID, p.Name, "ok", fmt.Sprintf("元数据汉化完成：更新 %d · 跳过 %d · 失败 %d", updated, skipped, failed))

		case "media_refresh":
			updateStep("refresh")
			executedLabels = append(executedLabels, "自动刷新")
			if scanIncomplete {
				r.log(rec.ID, p.ID, p.Name, "warn", "模块 [自动刷新] 因源目录扫描未完整完成，已跳过媒体库刷新")
				continue
			}
			onlyOnChange := cfgBool(refreshMod.Config, "onlyOnChange", true)
			if onlyOnChange && anyUpstreamExecuted && (rec.OK+totalExtraChanged) == 0 {
				r.log(rec.ID, p.ID, p.Name, "info", "模块 [自动刷新] 本轮无新增或变更文件，已跳过媒体库刷新")
				continue
			}
			servers, _ := r.db.ListMediaServers()
			targetServers := p.Refresh.Servers
			hasExplicitServers := false
			if rawVal, exists := refreshMod.Config["servers"]; exists && rawVal != nil {
				hasExplicitServers = true
				targetServers = nil
				switch lst := rawVal.(type) {
				case []any:
					for _, x := range lst {
						if s, ok := x.(string); ok && strings.TrimSpace(s) != "" {
							targetServers = append(targetServers, s)
						}
					}
				case []string:
					for _, s := range lst {
						if strings.TrimSpace(s) != "" {
							targetServers = append(targetServers, s)
						}
					}
				}
			}
			if hasExplicitServers && len(targetServers) == 0 {
				r.log(rec.ID, p.ID, p.Name, "info", "模块 [自动刷新] 未勾选任何服务器，已跳过")
				continue
			}
			refreshMode := cfgStr(refreshMod.Config, "mode", p.Refresh.Mode)
			refreshPath := ""
			if refreshMode != "library" {
				refreshPath = r.resolveMediaRefreshPath(p.DstStorage, effectiveTargetRoot)
			}
			fnosPlugin := effPlugins["ext_fnos"]
			refreshed := 0
			for _, srv := range servers {
				if len(targetServers) > 0 && !slices.Contains(targetServers, srv.Name) {
					continue
				}
				if !srv.AutoRefresh {
					r.log(rec.ID, p.ID, p.Name, "info", fmt.Sprintf("媒体服务器「%s」已关闭自动刷新，已跳过", srv.Name))
					continue
				}
				if srv.Type == "fnos" && fnosPlugin.Enabled {
					if err := NotifyFnosRefresh(ctx, fnosPlugin, srv, refreshPath); err != nil {
						rec.Fail++
						r.log(rec.ID, p.ID, p.Name, "warn", SanitizeErrForLog(err))
					} else {
						refreshed++
					}
					continue
				}
				if srv.Host == "" {
					continue
				}
				if err := TriggerMediaServerRefresh(ctx, srv, refreshPath); err != nil {
					rec.Fail++
					r.log(rec.ID, p.ID, p.Name, "warn", SanitizeErrForLog(err))
				} else {
					refreshed++
				}
			}
			r.log(rec.ID, p.ID, p.Name, "ok", fmt.Sprintf("模块 [自动刷新] 已通知 %d 台服务器", refreshed))
		}
	}

	if ctx.Err() != nil {
		rec.Status = "cancelled"
	} else if rec.Status == "running" {
		if rec.Fail > 0 {
			rec.Status = "error"
		} else {
			rec.Status = "ok"
		}
	}
	dur := time.Since(start)
	if dur < time.Second {
		rec.Duration = fmt.Sprintf("%d ms", dur.Milliseconds())
	} else {
		rec.Duration = dur.Round(time.Second).String()
	}
	rec.Detail = fmt.Sprintf("完成模块 [%s]：成功 %d · 跳过 %d · 失败 %d", strings.Join(executedLabels, " → "), rec.OK, rec.Skip, rec.Fail)
	_ = r.db.FinishRun(rec)
	nextStatus := "idle"
	if rec.Status == "error" {
		nextStatus = "error"
	} else if !p.Enabled {
		nextStatus = "paused"
	}
	_ = r.db.UpdatePipelineStatus(p.ID, nextStatus, "", "刚刚", "")
	r.emit("pipeline", map[string]any{"id": p.ID, "status": nextStatus, "activeStep": ""})
	r.emitRun(rec)
	r.log(rec.ID, p.ID, p.Name, map[bool]string{true: "ok", false: "warn"}[rec.Fail == 0], rec.Detail)
	return rec
}

var downloaderTempExts = []string{".!qb", ".part", ".crdownload", ".aria2", ".downloading", ".bc!", ".utpart", ".tmp"}

func isDownloaderTemp(name string) bool {
	low := strings.ToLower(name)
	for _, ext := range downloaderTempExts {
		if strings.HasSuffix(low, ext) {
			return true
		}
	}
	return false
}

func filterEntries(files []storage.Entry, f store.FilterOptions, skipPlugin ResolvedPlugin) []storage.Entry {
	var ignoreRe *regexp.Regexp
	if f.IgnoreRegex != "" {
		ignoreRe, _ = regexp.Compile(f.IgnoreRegex)
	}
	minB := parseSizeBytes(f.MinSize, f.MinUnit)
	maxB := parseSizeBytes(f.MaxSize, f.MaxUnit)
	out := make([]storage.Entry, 0, len(files))
	for _, it := range files {
		if it.IsDir || isDownloaderTemp(it.Name) {
			continue
		}
		if ignoreRe != nil && ignoreRe.MatchString(it.Path) {
			continue
		}
		if !ShouldKeepByKeywordFilter(it.Name, skipPlugin, f.SkipKeywords) {
			continue
		}
		if !matchExtFilter(it.Name, f.ExtMode, f.Exts) {
			continue
		}
		if minB > 0 && it.SizeByte > 0 && it.SizeByte < minB {
			continue
		}
		if maxB > 0 && it.SizeByte > maxB {
			continue
		}
		out = append(out, it)
	}
	return out
}

func filterMetaEntries(files []storage.Entry, f store.FilterOptions, skipPlugin ResolvedPlugin) []storage.Entry {
	var ignoreRe *regexp.Regexp
	if f.IgnoreRegex != "" {
		ignoreRe, _ = regexp.Compile(f.IgnoreRegex)
	}
	minB := parseSizeBytes(f.MinSize, f.MinUnit)
	maxB := parseSizeBytes(f.MaxSize, f.MaxUnit)
	out := make([]storage.Entry, 0, len(files))
	for _, it := range files {
		if it.IsDir || isDownloaderTemp(it.Name) {
			continue
		}
		if ignoreRe != nil && ignoreRe.MatchString(it.Path) {
			continue
		}
		if !ShouldKeepByKeywordFilter(it.Name, skipPlugin, f.SkipKeywords) {
			continue
		}
		ext := strings.ToLower(filepath.Ext(it.Name))
		if ext == ".strm" || ext == ".nfo" {
			// Metadata nodes must never drop .strm/.nfo files due to video size/ext filters.
			out = append(out, it)
			continue
		}
		if !matchExtFilter(it.Name, f.ExtMode, f.Exts) {
			continue
		}
		if minB > 0 && it.SizeByte > 0 && it.SizeByte < minB {
			continue
		}
		if maxB > 0 && it.SizeByte > maxB {
			continue
		}
		out = append(out, it)
	}
	return out
}

func relUnderRoot(fullPath, scanRoot, fallbackName string) string {
	return relUnderRootStrm(fullPath, scanRoot, fallbackName)
}

type canonicalDirKeyProvider interface {
	CanonicalDirKey(relPath string) (string, bool)
}

func walkDirVisitKey(d storage.Driver, relPath string) string {
	if cp, ok := d.(canonicalDirKeyProvider); ok {
		if k, ok2 := cp.CanonicalDirKey(relPath); ok2 && k != "" {
			return k
		}
	}
	return cleanSlashPath(relPath)
}

func walkStorage(ctx context.Context, d storage.Driver, root string) ([]storage.Entry, error) {
	visited := make(map[string]bool)
	return walkStorageDepth(ctx, d, root, 0, visited)
}

func walkStorageDepth(ctx context.Context, d storage.Driver, root string, depth int, visited map[string]bool) ([]storage.Entry, error) {
	if depth > 24 {
		return nil, fmt.Errorf("目录层级超过安全上限（24 层），已中止扫描：%s", root)
	}
	key := walkDirVisitKey(d, root)
	if visited[key] {
		return nil, nil
	}
	visited[key] = true
	items, err := d.List(ctx, root)
	if err != nil {
		return nil, err
	}
	out := make([]storage.Entry, 0, len(items))
	for _, it := range items {
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		if it.IsDir {
			sub, err := walkStorageDepth(ctx, d, it.Path, depth+1, visited)
			if err != nil {
				return out, err
			}
			out = append(out, sub...)
		} else {
			out = append(out, it)
		}
	}
	return out, nil
}

func collectSkipWords(taskWords []string, plugins []store.PluginItem) []string {
	out := append([]string{}, taskWords...)
	for _, p := range plugins {
		if p.ID == "ext_skip" && p.Enabled {
			if raw, ok := p.Config["words"].(string); ok {
				for _, w := range strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == '，' }) {
					if t := strings.TrimSpace(w); t != "" {
						out = append(out, t)
					}
				}
			}
		}
	}
	return out
}

func shouldSkipByWord(name string, words []string) bool {
	low := strings.ToLower(name)
	for _, w := range words {
		if w != "" && strings.Contains(low, strings.ToLower(w)) {
			return true
		}
	}
	return false
}

func matchExtFilter(name, mode string, exts []string) bool {
	if mode == "" || mode == "all" || len(exts) == 0 {
		return true
	}
	ext := strings.TrimPrefix(strings.ToLower(filepath.Ext(name)), ".")
	found := false
	for _, e := range exts {
		if strings.TrimPrefix(strings.ToLower(strings.TrimSpace(e)), ".") == ext {
			found = true
			break
		}
	}
	if mode == "include" {
		return found
	}
	return !found
}

/* ---------------- Safety Gate & Verifier ---------------- */

// CheckSafetyGate evaluates the hard anti-accidental-deletion guardrails.
func CheckSafetyGate(totalExisting, deleteCount int, scanHadError, flatConflict bool, opts store.SafetyOptions) (bool, string) {
	if opts.BlockOnError && scanHadError {
		return false, "本次扫描存在异常或部分失败，已拦截删除操作"
	}
	if opts.BlockFlatConflict && flatConflict {
		return false, "检测到平铺目录重名冲突，已拦截删除操作"
	}
	if totalExisting >= opts.MinFileCount && opts.MinFileCount > 0 && opts.MaxDeletePct > 0 {
		pct := float64(deleteCount) * 100.0 / float64(totalExisting)
		if pct > float64(opts.MaxDeletePct) {
			return false, fmt.Sprintf("待删除比例 %.1f%% 超过安全上限 %d%%", pct, opts.MaxDeletePct)
		}
	}
	return true, ""
}

// VerifyAndDeleteCleanup verifies due time, symlink safety, local file size/hash AND remote target existence
// before removing a source file, then optionally cleans empty parent directories up to maxParentDepth.
// IMPORTANT: any failure reading/opening the remote target MUST block deletion (never fail-open).
func verifyOneCleanupItem(parentCtx context.Context, db *store.DB, id int64, now time.Time) (deleted bool, blocked bool) {
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	ctx := parentCtx

	claimed, cerr := db.ClaimCleanupForVerify(id)
	if cerr != nil || !claimed {
		return false, false
	}
	phase := "verifying"
	finishChecked := func(from, to, reason string) bool {
		ok, ferr := db.FinishCleanupStatus(id, from, to, reason)
		if ferr != nil {
			log.Printf("cleanup status transition error (id=%d %s->%s): %v", id, from, to, ferr)
			return false
		}
		if !ok {
			log.Printf("cleanup status transition skipped (id=%d %s->%s): state changed concurrently", id, from, to)
		}
		return ok
	}
	block := func(reason string) (bool, bool) {
		finishChecked("verifying", "blocked", reason)
		return false, true
	}
	deferReady := func(reason string) (bool, bool) {
		finishChecked("verifying", "ready", reason)
		return false, false
	}
	markDeletedFromVerify := func(reason string) (bool, bool) {
		finishChecked("verifying", "deleted", reason)
		return false, false
	}
	defer func() {
		if rv := recover(); rv != nil {
			log.Printf("cleanup panic recovered (id=%d phase=%s): %v", id, phase, rv)
			switch phase {
			case "deleted":
				// Post-delete empty parent cleanup panicked; explicitly keep terminal success state.
				deleted = true
				blocked = false
				return
			case "deleting":
				finishChecked("deleting", "blocked", fmt.Sprintf("物理删除阶段异常中断，结果未知，需人工核实：%v", rv))
				deleted = false
				blocked = true
			default:
				finishChecked("verifying", "blocked", fmt.Sprintf("核验异常中断：%v", rv))
				deleted = false
				blocked = true
			}
		}
	}()

	item, err := db.GetCleanupItem(id)
	if err != nil {
		return deferReady("读取清理记录失败")
	}
	if item.Origin == "v1_legacy_frozen" {
		return block("来自旧版暂缓队列，需先人工确认")
	}
	// Cloud subscription upgrade cleanup branch (fail-closed verification via storage drivers).
	if item.Origin == "sub_upgrade" {
		allowedPairs := make([][2]string, 0, 2)
		mediaType := ""
		if subObj, serr := db.GetSubscription(item.TaskID); serr == nil {
			mediaType = subObj.MediaType
			allowedPairs = append(allowedPairs,
				[2]string{subObj.PrimaryStorageID, subObj.PrimaryDstPath},
				[2]string{subObj.SecondaryStorageID, subObj.SecondaryDstPath},
			)
		} else if hist, herr := db.GetLatestSubscriptionHistoryByOriginalID(item.TaskID); herr == nil {
			mediaType = hist.MediaType
			// Fall back to archived history snapshot so deferred cleanup still verifies allowed roots after archive-remove.
			allowedPairs = append(allowedPairs,
				[2]string{hist.PrimaryStorageID, hist.PrimaryDstPath},
				[2]string{hist.SecondaryStorageID, hist.SecondaryDstPath},
			)
		} else {
			return block("所属订阅及历史快照均不存在，已拦截删除")
		}
		if strings.TrimSpace(item.DueAtISO) == "" {
			return block("到期时间缺失（fail-closed），已拦截删除")
		}
		dueTime, derr := time.Parse(time.RFC3339, item.DueAtISO)
		if derr != nil {
			return block("到期时间格式非法（fail-closed），已拦截删除")
		}
		if now.Before(dueTime) {
			finishChecked("verifying", "ready", fmt.Sprintf("尚未到期（将于 %s 到期）", dueTime.Format("2006-01-02 15:04")))
			return false, true
		}
		// Require an explicit old-file identity snapshot so reused paths can never be mis-deleted.
		if item.SourceFileID == "" && item.SourceSize < 0 && item.SourceMtimeNs == 0 && item.SourceHash == "" {
			return block("缺少旧版本文件身份快照（fail-closed），已拦截删除")
		}
		srcParts := strings.SplitN(item.File, ":", 2)
		dstParts := strings.SplitN(item.TargetRef, ":", 2)
		if len(srcParts) != 2 || len(dstParts) != 2 || strings.TrimSpace(srcParts[0]) == "" || strings.TrimSpace(dstParts[0]) == "" {
			return block("订阅洗版清理引用信息格式非法，已拦截删除")
		}
		oldSID, oldPath := strings.TrimSpace(srcParts[0]), path.Clean("/"+strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(srcParts[1]), "\\", "/"), "/"))
		newSID, newPath := strings.TrimSpace(dstParts[0]), path.Clean("/"+strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(dstParts[1]), "\\", "/"), "/"))
		if oldPath == "/" || strings.Contains(oldPath, "..") || newPath == "/" || strings.Contains(newPath, "..") || (oldSID == newSID && oldPath == newPath) {
			return block("待清理路径非法或与新文件相同，已拦截删除")
		}
		allowedRoot := func(sid, p string) bool {
			for _, pair := range allowedPairs {
				if pair[0] == sid && strings.TrimSpace(pair[1]) != "" {
					root := path.Clean("/" + strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(pair[1]), "\\", "/"), "/"))
					if root == "/" || p == root || strings.HasPrefix(p, root+"/") {
						return true
					}
				}
			}
			return false
		}
		if !allowedRoot(oldSID, oldPath) {
			return block("旧文件路径超出订阅目标目录范围，已拦截删除")
		}
		isMovie := mediaType == "movie" || mediaType == "adult"

		// Parse optional multi-replacement metadata from meta_json.
		var upMeta store.UpgradeCleanupMeta
		if strings.TrimSpace(item.MetaJSON) != "" {
			_ = json.Unmarshal([]byte(item.MetaJSON), &upMeta)
		}
		verifyOneReplacement := func(ref store.UpgradeReplacementRef) (bool, string) {
			rSID := strings.TrimSpace(ref.StorageID)
			rPath := path.Clean("/" + strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(ref.Path), "\\", "/"), "/"))
			if rSID == "" || rPath == "/" || strings.Contains(rPath, "..") || (rSID == oldSID && rPath == oldPath) {
				return false, "新版本替代引用路径非法"
			}
			if !allowedRoot(rSID, rPath) {
				return false, "新版本替代引用超出订阅目标目录范围"
			}
			rSt, rerr := db.GetStorage(rSID, true)
			if rerr != nil {
				return false, "新版本目标存储不存在"
			}
			rDrv, rerr := storage.OpenDriverWithDB(db, rSt)
			if rerr != nil {
				return false, "无法打开新版本目标存储：" + SanitizeErrForLog(rerr)
			}
			sCtx, sCancel := rpcCtx(ctx)
			rInfo, rerr := rDrv.Stat(sCtx, rPath)
			sCancel()
			if rerr != nil {
				if isCtxCancelled(ctx, rerr) {
					return false, "__CANCEL__"
				}
				return false, "无法确认新版本替代文件存在：" + path.Base(rPath)
			}
			if rInfo.IsDir {
				return false, "无法确认新版本替代文件存在：" + path.Base(rPath)
			}
			if ref.Size <= 0 || rInfo.SizeByte <= 0 || rInfo.SizeByte < ref.Size {
				return false, "新版本替代文件体积非法（<=0）或小于预期：" + path.Base(rPath)
			}
			if strings.TrimSpace(ref.FileID) == "" && strings.TrimSpace(ref.Hash) == "" {
				return false, "新版本替代文件缺少强指纹（FileID/Hash），已拦截删除：" + path.Base(rPath)
			}
			if ref.FileID != "" && rInfo.FileID != ref.FileID {
				return false, "新版本替代文件编号缺失或已变更：" + path.Base(rPath)
			}
			if rSt.DriverType == "local" {
				if strings.TrimSpace(ref.Hash) == "" {
					return false, "本地新版本替代文件缺少 SHA-256 指纹：" + path.Base(rPath)
				}
				rLocal, jerr := storage.SafeJoin(rSt.Config.RootPath, rPath)
				if jerr != nil {
					return false, "新版本本地路径校验失败"
				}
				rLinfo, lerr := os.Lstat(rLocal)
				if lerr != nil || rLinfo.IsDir() || rLinfo.Mode()&os.ModeSymlink != 0 {
					return false, "新版本本地路径为目录或软链接，已拦截删除：" + path.Base(rPath)
				}
				gotH, herr := fileSHA256Verified(ctx, rLocal, rLinfo)
				if herr != nil {
					if isCtxCancelled(ctx, herr) {
						return false, "__CANCEL__"
					}
					return false, "新版本本地文件哈希读取失败：" + path.Base(rPath)
				}
				if !strings.EqualFold(gotH, ref.Hash) {
					return false, "新版本本地文件哈希不一致：" + path.Base(rPath)
				}
			} else if ref.Hash != "" && (rInfo.Hash == "" || !strings.EqualFold(rInfo.Hash, ref.Hash)) {
				return false, "新版本远端文件哈希缺失或不一致：" + path.Base(rPath)
			}
			return true, ""
		}

		if len(upMeta.ReplacementRefs) > 0 {
			for _, ref := range upMeta.ReplacementRefs {
				if ok, why := verifyOneReplacement(ref); !ok {
					if why == "__CANCEL__" {
						return deferReady("任务取消或服务停机，已退回待核验队列")
					}
					return block(why + "，已拦截删除")
				}
			}
		} else {
			if !allowedRoot(newSID, newPath) {
				return block("新版本替代引用超出订阅目标目录范围，已拦截删除")
			}
			newSt, nerr := db.GetStorage(newSID, true)
			if nerr != nil {
				return block("新版本目标存储不存在，已拦截删除")
			}
			newDrv, nerr := storage.OpenDriverWithDB(db, newSt)
			if nerr != nil {
				return block("无法打开新版本目标存储，已拦截删除：" + SanitizeErrForLog(nerr))
			}
			nsCtx, nsCancel := rpcCtx(ctx)
			newInfo, nerr := newDrv.Stat(nsCtx, newPath)
			nsCancel()
			if nerr != nil && isCtxCancelled(ctx, nerr) {
				return deferReady("任务取消或服务停机，已退回待核验队列")
			}
			if nerr != nil || newInfo.IsDir {
				return block("无法确认新版本文件已落盘存在，已拦截删除")
			}
			if item.ExpectedSize <= 0 || newInfo.SizeByte <= 0 || newInfo.SizeByte < item.ExpectedSize {
				return block("新版本文件体积非法（<=0）或小于预期，已拦截删除")
			}
			if strings.TrimSpace(item.TargetFileID) == "" && strings.TrimSpace(item.TargetHash) == "" {
				return block("新版本替代文件缺少强指纹（FileID/Hash），已拦截删除")
			}
			if item.TargetFileID != "" && newInfo.FileID != item.TargetFileID {
				return block("新版本文件编号缺失或已变更，已拦截删除")
			}
			if newSt.DriverType == "local" {
				if strings.TrimSpace(item.TargetHash) == "" {
					return block("本地新版本文件缺少 SHA-256 指纹，已拦截删除")
				}
				newLocal, jerr := storage.SafeJoin(newSt.Config.RootPath, newPath)
				if jerr != nil {
					return block("新版本本地路径校验失败，已拦截删除")
				}
				newLinfo, lerr := os.Lstat(newLocal)
				if lerr != nil || newLinfo.IsDir() || newLinfo.Mode()&os.ModeSymlink != 0 {
					return block("新版本本地路径为目录或软链接，已拦截删除")
				}
				gotH, herr := fileSHA256Verified(ctx, newLocal, newLinfo)
				if herr != nil {
					if isCtxCancelled(ctx, herr) {
						return deferReady("任务取消或服务停机，已退回待核验队列")
					}
					return block("新版本本地文件哈希读取失败，已拦截删除")
				}
				if !strings.EqualFold(gotH, item.TargetHash) {
					return block("新版本本地文件哈希已变更，已拦截删除")
				}
			} else if item.TargetHash != "" && (newInfo.Hash == "" || !strings.EqualFold(newInfo.Hash, item.TargetHash)) {
				return block("新版本文件哈希缺失或已变更，已拦截删除")
			}
		}

		oldSt, oerr := db.GetStorage(oldSID, true)
		if oerr != nil {
			return block("旧版本存储不存在，已拦截删除")
		}
		oldDrv, oerr := storage.OpenDriverWithDB(db, oldSt)
		if oerr != nil {
			return block("无法打开旧版本存储，已拦截删除：" + SanitizeErrForLog(oerr))
		}
		osCtx, osCancel := rpcCtx(ctx)
		oldInfo, oerr := oldDrv.Stat(osCtx, oldPath)
		osCancel()
		if oerr != nil {
			if isCtxCancelled(ctx, oerr) {
				return deferReady("任务取消或服务停机，已退回待核验队列")
			}
			if errors.Is(oerr, os.ErrNotExist) {
				return markDeletedFromVerify("旧版本云盘文件已不存在")
			}
			return block("无法确认旧版本文件状态，已拦截删除：" + SanitizeErrForLog(oerr))
		}
		if oldInfo.IsDir {
			return block("安全保护：拒绝将整个目录作为洗版旧文件删除")
		}
		// Verify old file identity snapshot has NOT drifted (prevents deleting a newly reused file at the same path).
		if item.SourceFileID != "" && oldInfo.FileID != item.SourceFileID {
			return block("旧路径文件编号与洗版快照不符，疑似路径已被复用，已拦截删除")
		}
		if item.SourceSize >= 0 && oldInfo.SizeByte != item.SourceSize {
			return block("旧路径文件大小与洗版快照不符，疑似路径已被复用，已拦截删除")
		}
		if item.SourceMtimeNs > 0 && oldInfo.MtimeNs != item.SourceMtimeNs {
			return block("旧路径修改时间缺失或与洗版快照不符，疑似路径已被复用，已拦截删除")
		}
		var oldLocalPath string
		var oldLocalInfo os.FileInfo
		if oldSt.DriverType == "local" {
			var jerr error
			oldLocalPath, jerr = storage.SafeJoin(oldSt.Config.RootPath, oldPath)
			if jerr != nil {
				return block("旧路径本地校验失败，已拦截删除")
			}
			oldLocalInfo, jerr = os.Lstat(oldLocalPath)
			if jerr != nil {
				return block("旧路径本地状态读取失败，已拦截删除")
			}
			if oldLocalInfo.IsDir() || oldLocalInfo.Mode()&os.ModeSymlink != 0 {
				return block("旧路径为目录或软链接，已拦截删除")
			}
		}
		if item.SourceHash != "" {
			if oldSt.DriverType == "local" {
				gotH, herr := fileSHA256Verified(ctx, oldLocalPath, oldLocalInfo)
				if herr != nil {
					if isCtxCancelled(ctx, herr) {
						return deferReady("任务取消或服务停机，已退回待核验队列")
					}
					return block("旧路径文件内容哈希读取失败，已拦截删除")
				}
				if !strings.EqualFold(gotH, item.SourceHash) {
					return block("旧路径文件内容哈希与洗版快照不符，已拦截删除")
				}
			} else if oldInfo.Hash == "" || !strings.EqualFold(oldInfo.Hash, item.SourceHash) {
				return block("旧路径远端文件哈希与洗版快照不符或缺失，已拦截删除")
			} else if item.SourceHashAlg != "" && oldInfo.HashAlg != "" && !strings.EqualFold(oldInfo.HashAlg, item.SourceHashAlg) {
				return block("旧路径远端文件哈希算法与洗版快照不符，已拦截删除")
			}
		}
		// Cross-subscription reference guard: block deletion if ANY subscription still references this path.
		if inUse, herr := db.HasAnyVerifiedEpisodeAtPath(oldSID, oldPath); herr != nil {
			return block("无法校验全库订阅分集引用，已拦截删除：" + SanitizeErrForLog(herr))
		} else if inUse {
			return block("安全保护：旧版本文件仍被已入库集数引用，已拦截删除")
		}
		if !isMovie {
			oldParsed := ParseMediaInfoFull(path.Base(oldPath))
			if oldParsed.Episode > 0 && oldParsed.EpisodeEnd > oldParsed.Episode {
				covered := make(map[int]bool)
				for _, ep := range upMeta.CoveredEpisodes {
					covered[ep] = true
				}
				if len(upMeta.ReplacementRefs) > 0 {
					for _, ref := range upMeta.ReplacementRefs {
						if ref.Episode > 0 {
							covered[ref.Episode] = true
						}
						rp := ParseMediaInfoFull(path.Base(ref.Path))
						if rp.Episode > 0 {
							end := rp.EpisodeEnd
							if end < rp.Episode {
								end = rp.Episode
							}
							for e := rp.Episode; e <= end; e++ {
								covered[e] = true
							}
						}
					}
				} else {
					np := ParseMediaInfoFull(path.Base(newPath))
					if np.Episode > 0 {
						end := np.EpisodeEnd
						if end < np.Episode {
							end = np.Episode
						}
						for e := np.Episode; e <= end; e++ {
							covered[e] = true
						}
					}
				}
				for e := oldParsed.Episode; e <= oldParsed.EpisodeEnd; e++ {
					if !covered[e] {
						return block("安全保护：旧版本为多集合集文件而新版本未覆盖全部集数，已拦截删除")
					}
				}
			}
		}
		if oldSt.DriverType == "local" && oldLocalPath != "" && item.SourceHash == "" {
			return block("本地洗版旧文件缺少 SHA-256 快照（fail-closed），已拦截删除")
		}
		if ctx.Err() != nil {
			return deferReady("任务取消或服务停机，已退回待核验队列")
		}
		if ok, cerr := db.CommitCleanupDelete(id); cerr != nil || !ok {
			if cerr != nil {
				log.Printf("cleanup commit delete error (id=%d): %v", id, cerr)
			}
			return false, false
		}
		phase = "deleting"
		if oldSt.DriverType == "local" && oldLocalPath != "" {
			if ok, cancelled, why := quarantineAndVerifyDeleteLocal(ctx, oldLocalPath, oldLocalInfo, item.SourceSize, item.SourceHash); !ok {
				if cancelled {
					finishChecked("deleting", "ready", why)
					return false, false
				}
				finishChecked("deleting", "blocked", why)
				return false, true
			}
		} else if idRem, ok := oldDrv.(storage.IdentityRemover); ok && item.SourceFileID != "" {
			rCtx, rCancel := deleteRPCCtx(ctx)
			rerr := idRem.RemoveByID(rCtx, oldPath, item.SourceFileID)
			rCancel()
			if rerr != nil {
				finishChecked("deleting", "blocked", "身份绑定移入回收站失败："+SanitizeErrForLog(rerr))
				return false, true
			}
		} else {
			rCtx, rCancel := deleteRPCCtx(ctx)
			rerr := oldDrv.Remove(rCtx, []string{oldPath})
			rCancel()
			if rerr != nil {
				finishChecked("deleting", "blocked", "移入回收站失败："+SanitizeErrForLog(rerr))
				return false, true
			}
		}
		finishChecked("deleting", "deleted", "已安全核验新版本及旧文件快照并移除旧版本文件")
		phase = "deleted"
		return true, false
	}
	// Verify item.File is strictly contained inside its pipeline's local source storage root (FAIL-CLOSED).
	pl, perr := db.GetPipeline(item.TaskID)
	if perr != nil {
		return block("所属任务不存在或已删除，已拦截删除")
	}
	type srcCandidate struct {
		storageID string
		path      string
	}
	candidates := make([]srcCandidate, 0, 4)
	addCand := func(sid, sp string) {
		if sid == "" {
			return
		}
		candidates = append(candidates, srcCandidate{storageID: sid, path: sp})
	}
	addCand(pl.SrcStorage, pl.SrcPath)
	if pl.Workflow != nil {
		var prevOut *store.WorkflowEndpoint
		for _, n := range pl.Workflow.Nodes {
			if !n.Enabled {
				continue
			}
			inID, inPath, _ := resolveNodeEndpoint(n.Input, prevOut, pl.SrcStorage, pl.SrcPath)
			var outPrev *store.WorkflowEndpoint
			if n.Output != nil && n.Output.Mode == "prev" {
				outPrev = prevOut
			}
			outID, outPath, _ := resolveNodeEndpoint(n.Output, outPrev, pl.DstStorage, pl.DstPath)
			if n.Type == "file_sync" {
				addCand(inID, inPath)
			}
			if n.Type != "media_refresh" {
				prevOut = &store.WorkflowEndpoint{Mode: "explicit", StorageID: outID, Path: outPath}
			}
		}
	}
	srcBound := ""
	matchedSrcStorageID := ""
	for _, cand := range candidates {
		sid := cand.storageID
		srcSt, serr := db.GetStorage(sid, false)
		if serr != nil || srcSt.DriverType != "local" || srcSt.Config.RootPath == "" {
			continue
		}
		if pl.MountCheck && srcSt.DriverType == "local" {
			srcSt.MountGuard = true
			if pl.MountFile != "" && srcSt.Config.MountFile == "" {
				srcSt.Config.MountFile = pl.MountFile
			}
		}
		drv, derr := storage.OpenDriverWithDB(db, srcSt)
		if derr != nil {
			continue
		}
		if _, pingErr := drv.Ping(ctx); pingErr != nil {
			continue
		}
		absRoot, aerr := filepath.Abs(srcSt.Config.RootPath)
		if aerr != nil {
			continue
		}
		absFile, ferr := filepath.Abs(item.File)
		if ferr != nil {
			continue
		}
		baseCmp, fileCmp := absRoot, absFile
		taskRoot := absRoot
		if strings.TrimSpace(cand.path) != "" && strings.TrimSpace(cand.path) != "/" {
			joined, jerr := storage.SafeJoin(srcSt.Config.RootPath, cand.path)
			if jerr != nil {
				continue
			}
			absJ, ajerr := filepath.Abs(joined)
			if ajerr != nil {
				continue
			}
			taskRoot = absJ
			baseCmp = absJ
		}
		if er, e1 := filepath.EvalSymlinks(taskRoot); e1 == nil {
			baseCmp = er
		}
		if ef, e2 := filepath.EvalSymlinks(filepath.Dir(absFile)); e2 == nil {
			fileCmp = filepath.Join(ef, filepath.Base(absFile))
		}
		if runtime.GOOS == "windows" {
			baseCmp = strings.ToLower(baseCmp)
			fileCmp = strings.ToLower(fileCmp)
		}
		relCheck, rerr := filepath.Rel(baseCmp, fileCmp)
		if rerr == nil && relCheck != "." && relCheck != ".." && !strings.HasPrefix(relCheck, ".."+string(filepath.Separator)) {
			matchedSrcStorageID = sid
			srcBound = taskRoot
			break
		}
	}
	if matchedSrcStorageID == "" {
		return block("本地待清理文件路径超出任务源存储根目录或源存储掉盘，已拦截删除")
	}
	// Enforce real RFC3339 due_at gating fail-closed while keeping status "ready" so scheduler can execute once due.
	if strings.TrimSpace(item.DueAtISO) == "" {
		return block("到期时间缺失（fail-closed），已拦截删除")
	}
	dueTime, dueErr := time.Parse(time.RFC3339, item.DueAtISO)
	if dueErr != nil {
		return block("到期时间格式非法（fail-closed），已拦截删除")
	}
	if now.Before(dueTime) {
		finishChecked("verifying", "ready", fmt.Sprintf("尚未到期（将于 %s 到期）", dueTime.Format("2006-01-02 15:04")))
		return false, true
	}
	if item.ExpectedSize < 0 {
		return block("预期文件体积未知（fail-closed），已拦截删除")
	}
	linfo, err := os.Lstat(item.File)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return markDeletedFromVerify("本地文件已不存在")
		}
		return block("无法读取本地文件：" + SanitizeErrForLog(err))
	}
	if linfo.Mode()&os.ModeSymlink != 0 {
		return block("本地文件为软链接，已拦截删除")
	}
	if linfo.Size() != item.ExpectedSize {
		return block("本地文件大小已变化，疑似被替换，已拦截删除")
	}
	if strings.TrimSpace(item.ExpectedHash) == "" {
		return block("缺少源文件哈希校验（fail-closed），已拦截删除")
	}
	h, err := fileSHA256Verified(ctx, item.File, linfo)
	if err != nil {
		if isCtxCancelled(ctx, err) {
			return deferReady("任务取消或服务停机，已退回待核验队列")
		}
		return block("本地文件校验失败或实体已变化，已拦截删除")
	}
	if !strings.EqualFold(h, item.ExpectedHash) {
		return block("本地文件校验失败或哈希不符，已拦截删除")
	}
	// Verify remote/local target exists, matches exact size AND content proof — FAIL CLOSED on any gap.
	if parts := strings.SplitN(item.TargetRef, ":", 2); len(parts) == 2 && strings.TrimSpace(parts[0]) != "" && strings.TrimSpace(parts[1]) != "" {
		dstSt, err := db.GetStorage(parts[0], true)
		if err != nil {
			return block("目标存储不存在或已移除，已拦截删除")
		}
		drv, err := storage.OpenDriverWithDB(db, dstSt)
		if err != nil {
			return block("无法打开目标存储驱动，已拦截删除：" + SanitizeErrForLog(err))
		}
		pCtx, pCancel := rpcCtx(ctx)
		remoteEntry, serr := drv.Stat(pCtx, parts[1])
		pCancel()
		if serr != nil {
			if isCtxCancelled(ctx, serr) {
				return deferReady("任务取消或服务停机，已退回待核验队列")
			}
			return block("远端目标文件无法确认存在，已拦截删除：" + SanitizeErrForLog(serr))
		}
		if remoteEntry.IsDir {
			return block("远端目标为目录而非文件，已拦截删除")
		}
		if remoteEntry.SizeByte != item.ExpectedSize {
			return block("目标文件大小与预期不一致，已拦截删除")
		}
		if dstSt.DriverType == "local" {
			dstLocal, jerr := storage.SafeJoin(dstSt.Config.RootPath, parts[1])
			if jerr != nil {
				return block("目标路径越界或非法，已拦截删除")
			}
			dinfo, dlerr := os.Lstat(dstLocal)
			if dlerr != nil {
				return block("无法读取本地目标文件，已拦截删除：" + SanitizeErrForLog(dlerr))
			}
			if dinfo.Mode()&os.ModeSymlink != 0 {
				return block("目标路径为软链接，已拦截删除")
			}
			if os.SameFile(linfo, dinfo) {
				return block("目标路径指向源文件本身，已拦截删除")
			}
			wantDstHash := strings.TrimSpace(item.TargetHash)
			if wantDstHash == "" {
				wantDstHash = strings.TrimSpace(item.ExpectedHash)
			}
			if wantDstHash == "" {
				return block("缺少目标文件哈希校验（fail-closed），已拦截删除")
			}
			gotDstHash, herr := fileSHA256Verified(ctx, dstLocal, dinfo)
			if herr != nil {
				if isCtxCancelled(ctx, herr) {
					return deferReady("任务取消或服务停机，已退回待核验队列")
				}
				return block("本地目标文件内容读取失败或实体已变化，已拦截删除")
			}
			if !strings.EqualFold(gotDstHash, wantDstHash) {
				return block("本地目标文件内容已被替换或哈希不符，已拦截删除")
			}
		} else {
			if item.TargetFileID != "" && remoteEntry.FileID != item.TargetFileID {
				return block("远端目标文件编号缺失或已变化，疑似被替换，已拦截删除")
			}
			alg := strings.ToLower(strings.TrimSpace(item.TargetHashAlg))
			if alg == "etag" {
				return block("不透明 ETag 不作为内容摘要证明（fail-closed），已拦截删除")
			}
			if isStrongContentAlg(alg) {
				if strings.TrimSpace(item.TargetHash) == "" || strings.TrimSpace(remoteEntry.Hash) == "" || !strings.EqualFold(remoteEntry.Hash, item.TargetHash) {
					return block("远端目标文件哈希不一致或缺失，已拦截删除")
				}
				if remoteEntry.HashAlg != "" && !strings.EqualFold(remoteEntry.HashAlg, alg) {
					return block("远端目标文件哈希算法与记录不符，已拦截删除")
				}
				if alg == "sha256" && strings.TrimSpace(item.ExpectedHash) != "" && !strings.EqualFold(item.TargetHash, item.ExpectedHash) {
					return block("远端目标 SHA-256 与源文件预期哈希不符，已拦截删除")
				}
			} else if alg == "" {
				// Legacy queue compatibility (extra_engine_test.go:44-67): allow ONLY when source,
				// enqueued target snapshot, and live remote hash are ALL the exact same 64-hex SHA-256.
				if !isHexSHA256(item.ExpectedHash) ||
					!strings.EqualFold(strings.TrimSpace(item.TargetHash), strings.TrimSpace(item.ExpectedHash)) ||
					!strings.EqualFold(strings.TrimSpace(remoteEntry.Hash), strings.TrimSpace(item.ExpectedHash)) {
					return block("历史队列缺少内容算法且三方 SHA-256 不一致（fail-closed），已拦截删除")
				}
			} else {
				return block("远端目标哈希算法不受信任（fail-closed），已拦截删除")
			}
		}
	} else {
		return block("远端目标引用信息缺失或格式非法，已拦截删除")
	}
	if ctx.Err() != nil {
		return deferReady("任务取消或服务停机，已退回待核验队列")
	}
	if ok, cerr := db.CommitCleanupDelete(id); cerr != nil || !ok {
		if cerr != nil {
			log.Printf("cleanup commit delete error (id=%d): %v", id, cerr)
		}
		return false, false
	}
	phase = "deleting"
	extraAlg := ""
	extraWant := ""
	if strings.ToLower(strings.TrimSpace(item.TargetHashAlg)) != "sha256" && isStrongContentAlg(item.TargetHashAlg) && strings.TrimSpace(item.TargetHash) != "" {
		extraAlg = strings.ToLower(strings.TrimSpace(item.TargetHashAlg))
		extraWant = strings.TrimSpace(item.TargetHash)
	}
	if ok, cancelled, why := quarantineAndVerifyDeleteLocalWithDigest(ctx, item.File, linfo, item.ExpectedSize, item.ExpectedHash, extraAlg, extraWant); !ok {
		if cancelled {
			finishChecked("deleting", "ready", why)
			return false, false
		}
		finishChecked("deleting", "blocked", why)
		return false, true
	}
	finishChecked("deleting", "deleted", "已完成到期与双校验并安全清理")
	phase = "deleted"
	if testPostDeleteCleanupHook != nil {
		testPostDeleteCleanupHook()
	}

	// Optionally remove empty parent directories up to maxParentDepth strictly inside task's source directory.
	if p, err := db.GetPipeline(item.TaskID); err == nil {
		removeParent := p.Backup.RemoveEmptyParent
		forceNonEmpty := p.Backup.ForceRemoveNonEmpty
		depth := p.Backup.MaxParentDepth
		if cleanupMod, hasC := HasModule(NormalizePipelineModules(p), "source_cleanup"); hasC {
			removeParent = cfgBool(cleanupMod.Config, "removeEmptyParent", removeParent)
			forceNonEmpty = cfgBool(cleanupMod.Config, "forceRemoveNonEmpty", forceNonEmpty)
			if _, ok := cleanupMod.Config["maxParentDepth"]; ok {
				depth = cfgInt(cleanupMod.Config, "maxParentDepth", depth)
			}
		}
		if removeParent && depth > 0 && srcBound != "" {
			mountFile := ""
			mountStorageID := matchedSrcStorageID
			if mountStorageID == "" {
				mountStorageID = p.SrcStorage
			}
			if srcSt, serr := db.GetStorage(mountStorageID, true); serr == nil {
				mountFile = strings.TrimSpace(srcSt.Config.MountFile)
			}
			taskMountFile := strings.TrimSpace(p.MountFile)
			realBound := srcBound
			if rb, rerr := filepath.EvalSymlinks(srcBound); rerr == nil {
				realBound = rb
			}
			cur := filepath.Dir(item.File)
			for i := 0; i < depth; i++ {
				absCur, _ := filepath.Abs(cur)
				realCur := absCur
				if rc, rerr := filepath.EvalSymlinks(absCur); rerr == nil {
					realCur = rc
				}
				baseCmp, curCmp := realBound, realCur
				if runtime.GOOS == "windows" {
					baseCmp = strings.ToLower(baseCmp)
					curCmp = strings.ToLower(curCmp)
				}
				rel, rerr := filepath.Rel(baseCmp, curCmp)
				if rerr != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
					break
				}
				entries, err := os.ReadDir(cur)
				if err != nil {
					break
				}
				if len(entries) > 0 {
					if !forceNonEmpty {
						break
					}
					// Safety guardrail: allowlist strictly disposable scraped sidecars only.
					// Remove individually then os.Remove(cur) so concurrent new files fail ENOTEMPTY instead of RemoveAll wipe.
					unsafeEntry := false
					toRemove := make([]string, 0, len(entries))
					for _, e := range entries {
						name := e.Name()
						if e.IsDir() || e.Type()&os.ModeSymlink != 0 || strings.HasPrefix(name, ".") ||
							(mountFile != "" && strings.EqualFold(name, filepath.Base(mountFile))) ||
							(taskMountFile != "" && strings.EqualFold(name, filepath.Base(taskMountFile))) ||
							isDownloaderTemp(name) || !IsLocalScrapedAsset(name) {
							unsafeEntry = true
							break
						}
						toRemove = append(toRemove, filepath.Join(cur, name))
					}
					if unsafeEntry {
						break
					}
					removedAll := true
					for _, fp := range toRemove {
						if fi, ferr := os.Lstat(fp); ferr != nil || fi.Mode()&os.ModeSymlink != 0 || fi.IsDir() {
							removedAll = false
							break
						}
						if err := os.Remove(fp); err != nil && !errors.Is(err, os.ErrNotExist) {
							removedAll = false
							break
						}
					}
					if !removedAll {
						break
					}
				}
				if err := os.Remove(cur); err != nil {
					break
				}
				cur = filepath.Dir(cur)
			}
		}
	}
	return true, false
}

var (
	cleanupInFlight    sync.Map
	activeCleanupMu    sync.Mutex
	activeCleanupCond  = sync.NewCond(&activeCleanupMu)
	activeCleanupCount int
	cleanupMaintenance atomic.Bool
)

// SetCleanupMaintenance toggles the process-wide guard preventing new cleanups during backup restore.
func SetCleanupMaintenance(enabled bool) {
	cleanupMaintenance.Store(enabled)
}

// HasActiveCleanups reports whether any delayed cleanup verification/deletion is currently executing.
func HasActiveCleanups() bool {
	activeCleanupMu.Lock()
	n := activeCleanupCount
	activeCleanupMu.Unlock()
	return n > 0
}

// WaitActiveCleanups waits until all active cleanups finish or ctx expires (WaitGroup-free, leak-free).
func WaitActiveCleanups(ctx context.Context) bool {
	if ctx == nil {
		ctx = context.Background()
	}
	stop := context.AfterFunc(ctx, func() {
		activeCleanupMu.Lock()
		activeCleanupCond.Broadcast()
		activeCleanupMu.Unlock()
	})
	defer stop()
	activeCleanupMu.Lock()
	for activeCleanupCount > 0 && ctx.Err() == nil {
		activeCleanupCond.Wait()
	}
	done := activeCleanupCount == 0
	activeCleanupMu.Unlock()
	return done
}

// ResetCleanupInFlight clears the process-wide in-flight cleanup guard (e.g. after backup restore).
func ResetCleanupInFlight() {
	cleanupInFlight.Range(func(k, _ any) bool {
		cleanupInFlight.Delete(k)
		return true
	})
}

func VerifyAndDeleteCleanup(db *store.DB, ids []int64) (deleted int, blocked int) {
	return VerifyAndDeleteCleanupContext(context.Background(), db, ids)
}

func VerifyAndDeleteCleanupContext(ctx context.Context, db *store.DB, ids []int64) (deleted int, blocked int) {
	if cleanupMaintenance.Load() {
		return 0, 0
	}
	now := time.Now()
	for _, id := range ids {
		if cleanupMaintenance.Load() {
			break
		}
		if ctx != nil && ctx.Err() != nil {
			break
		}
		if _, loaded := cleanupInFlight.LoadOrStore(id, struct{}{}); loaded {
			continue
		}
		activeCleanupMu.Lock()
		if cleanupMaintenance.Load() {
			activeCleanupMu.Unlock()
			cleanupInFlight.Delete(id)
			break
		}
		activeCleanupCount++
		activeCleanupMu.Unlock()
		d, b := func() (bool, bool) {
			defer func() {
				cleanupInFlight.Delete(id)
				activeCleanupMu.Lock()
				activeCleanupCount--
				if activeCleanupCount <= 0 {
					activeCleanupCount = 0
					activeCleanupCond.Broadcast()
				}
				activeCleanupMu.Unlock()
			}()
			return verifyOneCleanupItem(ctx, db, id, now)
		}()
		if d {
			deleted++
		}
		if b {
			blocked++
		}
	}
	return deleted, blocked
}

func fileSHA256Verified(ctx context.Context, p string, expectedLinfo os.FileInfo) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if expectedLinfo != nil {
		fi, serr := f.Stat()
		if serr != nil {
			return "", serr
		}
		if fi.IsDir() || !os.SameFile(expectedLinfo, fi) {
			return "", errors.New("file identity changed before hashing (TOCTOU)")
		}
	}
	h := sha256.New()
	buf := make([]byte, 64*1024)
	for {
		if ctx != nil && ctx.Err() != nil {
			return "", ctx.Err()
		}
		n, rerr := f.Read(buf)
		if n > 0 {
			_, _ = h.Write(buf[:n])
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return "", rerr
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func fileSHA256Ctx(ctx context.Context, p string) (string, error) {
	return fileSHA256Verified(ctx, p, nil)
}

func fileSHA256(p string) (string, error) {
	return fileSHA256Ctx(context.Background(), p)
}

/* ---------------- Local Media Library Auditor (MediaAssetGraph) ---------------- */

var (
	reNFOYearTag    = regexp.MustCompile(`(?i)<year>\s*(\d{4})\s*</year>`)
	reEditionTag    = regexp.MustCompile(`(?i)(?:^|[\s._\-\(\[])(director'?s\s*cut|extended(?:\s*edition|\s*cut)?|imax|theatrical(?:\s*cut)?|unrated|remastered|open\s*matte|3d|导剪版|导演剪辑版|加长版|重制版)(?:$|[\s._\-\)\]])`)
	reAllDigitsName = regexp.MustCompile(`^\d+$`)
	auditRunning    atomic.Bool
)

var auditGenericCategoryDirs = map[string]bool{
	"movies": true, "movie": true, "tv": true, "tvshows": true, "series": true,
	"anime": true, "media": true, "strm": true, "downloads": true, "video": true, "videos": true,
	"电影": true, "剧集": true, "电视剧": true, "动漫": true, "番剧": true, "新片": true,
	"合集": true, "下载": true, "综艺": true, "纪录片": true, "媒体库": true,
}

func sameCleanDir(a, b string) bool {
	ca, cb := filepath.Clean(a), filepath.Clean(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(ca, cb)
	}
	return ca == cb
}

func isGenericAuditDir(name string) bool {
	low := strings.ToLower(strings.TrimSpace(name))
	if low == "" {
		return true
	}
	if auditGenericCategoryDirs[low] {
		return true
	}
	for _, kw := range []string{"新片", "合集", "电影", "剧集", "动漫", "番剧", "下载"} {
		if strings.Contains(low, kw) {
			return true
		}
	}
	return false
}

func extractEditionTag(name string) string {
	m := reEditionTag.FindStringSubmatch(name)
	if len(m) < 2 {
		return ""
	}
	norm := strings.ToLower(strings.Join(strings.Fields(m[1]), ""))
	norm = strings.ReplaceAll(norm, "'", "")
	switch norm {
	case "directorscut", "导剪版", "导演剪辑版":
		return "dc"
	case "extended", "extendededition", "extendedcut", "加长版":
		return "ext"
	case "theatrical", "theatricalcut":
		return "theatrical"
	case "remastered", "重制版":
		return "remastered"
	default:
		return norm
	}
}

func isAllowedRemoteStrmScheme(target string) bool {
	low := strings.ToLower(strings.TrimSpace(target))
	for _, p := range []string{"http://", "https://", "smb://", "nfs://", "dav://", "davs://", "webdav://", "rtsp://", "ftp://"} {
		if strings.HasPrefix(low, p) {
			return true
		}
	}
	return false
}

func extractFirstStrmTarget(raw []byte) string {
	cleaned := bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})
	for _, ln := range strings.Split(strings.ReplaceAll(string(cleaned), "\r\n", "\n"), "\n") {
		t := strings.TrimSpace(strings.TrimPrefix(ln, "\uFEFF"))
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		return t
	}
	return ""
}

func readYearFromAdjacentNFO(mediaPath string) int {
	dir := filepath.Dir(mediaPath)
	stem, _ := StripMediaCompoundExt(filepath.Base(mediaPath))
	candidates := []string{
		filepath.Join(dir, stem+".nfo"),
		filepath.Join(dir, "movie.nfo"),
		filepath.Join(dir, "tvshow.nfo"),
	}
	if _, ok := ParseSeasonDirName(filepath.Base(dir)); ok {
		candidates = append(candidates, filepath.Join(filepath.Dir(dir), "tvshow.nfo"))
	}
	for _, cand := range candidates {
		raw, err := readFileLimited(cand, 64<<10)
		if err != nil || len(raw) == 0 {
			continue
		}
		if m := reNFOYearTag.FindSubmatch(raw); len(m) == 2 {
			if y, err := strconv.Atoi(string(m[1])); err == nil && y >= 1900 && y <= 2030 {
				return y
			}
		}
		ex := ParseNFOExtended(raw)
		if len(ex.Premiered) >= 4 {
			if y, err := strconv.Atoi(ex.Premiered[:4]); err == nil && y >= 1900 && y <= 2030 {
				return y
			}
		}
		if ex.TMDBID > 0 || ex.IMDBID != "" || ex.BangumiID > 0 {
			return -1 // scraped NFO marker without explicit year
		}
	}
	return 0
}

// AuditLocalLibrary scans a local directory for movies/episodes, duplicates, dead STRM links and unmatched items.
func AuditLocalLibrary(db *store.DB, rootDir string) ([]store.MediaAsset, map[string]int, error) {
	return AuditLocalLibraryContext(context.Background(), db, rootDir)
}

func resolveLocalStrmTargetPath(target string) (string, bool) {
	t := strings.TrimSpace(strings.TrimPrefix(target, "\uFEFF"))
	if strings.HasPrefix(t, `\\`) && len(t) > 2 {
		return t, true
	}
	if strings.HasPrefix(strings.ToLower(t), "file://") {
		if lp, ok := storage.ParseLocalFileURL(t); ok {
			return lp, true
		}
		u, err := url.Parse(t)
		if err == nil && u.Host != "" && !strings.EqualFold(u.Host, "localhost") {
			isWinDrive := runtime.GOOS == "windows" && len(u.Host) == 2 && u.Host[1] == ':' &&
				((u.Host[0] >= 'a' && u.Host[0] <= 'z') || (u.Host[0] >= 'A' && u.Host[0] <= 'Z'))
			if isWinDrive {
				return filepath.FromSlash(u.Host + u.Path), true
			}
			if runtime.GOOS == "windows" {
				return `\\` + u.Host + filepath.FromSlash(u.Path), true
			}
			return "/" + u.Host + u.Path, true
		}
		return "", false
	}
	if strings.HasPrefix(t, "/") || (len(t) >= 3 && t[1] == ':' && (t[2] == '\\' || t[2] == '/')) {
		return filepath.FromSlash(t), true
	}
	return "", false
}

// AuditLocalLibraryContext scans a local media library and replaces all media_assets rows.
func AuditLocalLibraryContext(ctx context.Context, db *store.DB, rootDir string) ([]store.MediaAsset, map[string]int, error) {
	return AuditLocalLibraryScoped(ctx, db, rootDir, false)
}

// AuditLocalLibraryScoped scans a local media library with cancellation, concurrency protection,
// BDMV/VIDEO_TS collapsing, season directory inheritance, STRM BOM/UNC/single-decode checks,
// and optional prefix-scoped DB replacement (so auditing a subdir never wipes sibling dirs).
func AuditLocalLibraryScoped(ctx context.Context, db *store.DB, rootDir string, replaceScopedOnly bool) ([]store.MediaAsset, map[string]int, error) {
	out, err := AuditLocalLibraryDetailed(ctx, db, rootDir, replaceScopedOnly)
	if err != nil {
		return out.Assets, out.Stats, err
	}
		if out.ScanIncomplete {
			if out.Stats == nil {
				out.Stats = map[string]int{}
			}
			out.Stats["scanIncomplete"] = 1
			reason := strings.TrimSpace(out.IncompleteReason)
			if reason == "" {
				reason = fmt.Sprintf("失败目录 %d 个", len(out.FailedDirs))
			}
			return out.Assets, out.Stats, fmt.Errorf("媒体库扫描不完整（%s），已保留原有检查记录未覆盖", reason)
		}
	return out.Assets, out.Stats, nil
}

// AuditLocalLibraryDetailed runs local library audit returning explicit completeness diagnostics.
func AuditLocalLibraryDetailed(ctx context.Context, db *store.DB, rootDir string, replaceScopedOnly bool) (AuditOutcome, error) {
	stats := map[string]int{"total": 0, "ok": 0, "duplicate": 0, "deadLink": 0, "unmatched": 0, "missing": 0}
	out := AuditOutcome{Stats: stats, ScannedRoot: rootDir}
	if rootDir == "" {
		out.Assets = []store.MediaAsset{}
		return out, nil
	}
	if err := ctx.Err(); err != nil {
		return out, err
	}
	if _, err := os.Stat(rootDir); err != nil {
		return out, fmt.Errorf("媒体库目录不可访问: %w", err)
	}
	if !auditRunning.CompareAndSwap(false, true) {
		return out, fmt.Errorf("媒体库检查正在进行中，请稍候再试")
	}
	defer auditRunning.Store(false)

	allowedExts := map[string]bool{".strm": true, ".mkv": true, ".mp4": true, ".iso": true}
	if sys, serr := db.GetSystemSettings(); serr == nil && len(sys.MediaExts) > 0 {
		for _, ext := range sys.MediaExts {
			ne := strings.ToLower(strings.TrimSpace(ext))
			if ne == "" {
				continue
			}
			if !strings.HasPrefix(ne, ".") {
				ne = "." + ne
			}
			allowedExts[ne] = true
		}
	}
	assets := make([]store.MediaAsset, 0)
	byTitleKey := make(map[string][]int)
	epTracker := make(map[string]*auditEpGroup)
	dirEntries := make([]auditDirEntry, 0)
	seenDiscDirs := make(map[string]bool)
	skipDirs := map[string]bool{
		"@eadir": true, "#recycle": true, ".git": true,
		"$recycle.bin": true, "system volume information": true,
		"extras": true, "trailers": true, "featurettes": true, "samples": true,
		".trickplay": true,
	}

	var failedDirs []string
	scanIncomplete := false
	walkErr := filepath.WalkDir(rootDir, func(p string, d os.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			scanIncomplete = true
			failedDirs = append(failedDirs, p)
			if d != nil && d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			lowName := strings.ToLower(d.Name())
			if lowName == "bdmv" || lowName == "video_ts" {
				discRoot := filepath.Dir(p)
				discKey := strings.ToLower(filepath.Clean(discRoot))
				if !seenDiscDirs[discKey] && (replaceScopedOnly || !sameCleanDir(discRoot, rootDir)) {
					seenDiscDirs[discKey] = true
					dName := filepath.Base(discRoot)
					dInfo := ParseMediaInfoFull(normalizeMediaFilenameForParse(dName + ".mkv"))
					dTitle := strings.TrimSpace(dInfo.Title)
					if dTitle == "" {
						dTitle = dName
					}
					dYear, _ := strconv.Atoi(dInfo.Year)
					if dYear == 0 {
						dYear = readYearFromAdjacentNFO(filepath.Join(discRoot, dName+".mkv"))
					}
					dState, dDetail := "OK", "蓝光/DVD 原盘目录"
					if dYear == 0 {
						dState = "UNMATCHED"
						dDetail = "缺少发行年份，建议规范原盘目录命名"
					}
					idx := len(assets)
					assets = append(assets, store.MediaAsset{
						MediaType: "movie",
						Title:     dTitle,
						Year:      dYear,
						Quality:   dInfo.Quality,
						LocalPath: discRoot,
						State:     dState,
						Detail:    dDetail,
					})
					ed := extractEditionTag(dName)
					key := fmt.Sprintf("|%s|%d|0|0|%s|%s", strings.ToLower(dTitle), dYear, strings.ToLower(dInfo.PartTag), ed)
					byTitleKey[key] = append(byTitleKey[key], idx)
				}
				return filepath.SkipDir
			}
			if skipDirs[lowName] || IsExcludedMetaDir(d.Name()) {
				return filepath.SkipDir
			}
			if !sameCleanDir(p, rootDir) {
				normT, y, tid := normalizeAuditDirTitle(d.Name())
				dirEntries = append(dirEntries, auditDirEntry{
					parentCat: filepath.Dir(p),
					dirName:   d.Name(),
					fullPath:  p,
					tmdbID:    tid,
					normTitle: normT,
					year:      y,
				})
			}
			return nil
		}
		ext := strings.ToLower(filepath.Ext(d.Name()))
		if !allowedExts[ext] {
			return nil
		}
		normName := normalizeMediaFilenameForParse(d.Name())
		info := ParseMediaInfoFull(normName)
		e0Season, isE0 := parseAuditExplicitE0(normName)
		if info.Episode == 0 && !isE0 {
			if fep, ok := parseAuditFallbackEp(normName); ok {
				info.Episode = fep
			}
		}
		relFromRoot, _ := filepath.Rel(rootDir, p)
		parentDir := filepath.Dir(p)
		parentDirName := filepath.Base(parentDir)
		seriesDir := parentDir
		trimTitle := strings.TrimSpace(info.Title)
		isMinimalTitle := trimTitle == "" ||
			pureEpTitleRe.MatchString(trimTitle) ||
			reAllDigitsName.MatchString(trimTitle)
		if parentDirName != "." && parentDirName != "" && (replaceScopedOnly || !sameCleanDir(parentDir, rootDir)) {
			if sNum, isSeasonDir := ParseSeasonDirName(parentDirName); isSeasonDir {
				if !info.HasExplicitSeason {
					info.Season = sNum
					info.HasExplicitSeason = true
				}
				if info.Episode == 0 && !isE0 && reAllDigitsName.MatchString(trimTitle) {
					if n, nerr := strconv.Atoi(trimTitle); nerr == nil && n > 0 && n < 2000 && !isYearOrResolutionNum(n) {
						info.Episode = n
					}
				}
				gpPath := filepath.Dir(parentDir)
				gpDir := filepath.Base(gpPath)
				if gpDir != "." && gpDir != "" && !sameCleanDir(gpPath, rootDir) && !isGenericAuditDir(gpDir) {
					seriesDir = gpPath
				}
				if gpDir != "." && gpDir != "" && (replaceScopedOnly || !sameCleanDir(gpPath, rootDir)) && !isGenericAuditDir(gpDir) {
					gpInfo := ParseMediaInfoFull(normalizeMediaFilenameForParse(gpDir + ".mkv"))
					if isMinimalTitle && gpInfo.Title != "" {
						info.Title = gpInfo.Title
					}
					if info.Year == "" && gpInfo.Year != "" {
						info.Year = gpInfo.Year
					}
				}
			} else if sNum, isRel := ExtractSeasonFromReleaseDir(parentDirName); isRel {
				if !info.HasExplicitSeason {
					info.Season = sNum
					info.HasExplicitSeason = true
				}
				gpPath := filepath.Dir(parentDir)
				gpDir := filepath.Base(gpPath)
				if gpDir != "." && gpDir != "" && !sameCleanDir(gpPath, rootDir) && !isGenericAuditDir(gpDir) {
					seriesDir = gpPath
					gpInfo := ParseMediaInfoFull(normalizeMediaFilenameForParse(gpDir + ".mkv"))
					if isMinimalTitle && gpInfo.Title != "" {
						info.Title = gpInfo.Title
					}
					if info.Year == "" && gpInfo.Year != "" {
						info.Year = gpInfo.Year
					}
				}
			} else if IsVersionGroupDir(parentDirName) {
				gpPath := filepath.Dir(parentDir)
				gpDir := filepath.Base(gpPath)
				if gpDir != "." && gpDir != "" && !sameCleanDir(gpPath, rootDir) && !isGenericAuditDir(gpDir) {
					seriesDir = gpPath
				}
				if gpDir != "." && gpDir != "" && (replaceScopedOnly || !sameCleanDir(gpPath, rootDir)) && !isGenericAuditDir(gpDir) {
					gpInfo := ParseMediaInfoFull(normalizeMediaFilenameForParse(gpDir + ".mkv"))
					if isMinimalTitle && gpInfo.Title != "" && !isGenericAuditDir(gpDir) {
						info.Title = gpInfo.Title
					}
					if info.Year == "" && gpInfo.Year != "" && !isGenericAuditDir(gpDir) {
						info.Year = gpInfo.Year
					}
				}
			} else {
				parentInfo := ParseMediaInfoFull(normalizeMediaFilenameForParse(parentDirName + ".mkv"))
				if isMinimalTitle && parentInfo.Title != "" && !isGenericAuditDir(parentDirName) {
					info.Title = parentInfo.Title
				}
				if info.Year == "" && parentInfo.Year != "" && !isGenericAuditDir(parentDirName) {
					info.Year = parentInfo.Year
				}
			}
		}
		if isE0 && !info.HasExplicitSeason {
			info.Season = e0Season
			info.HasExplicitSeason = true
		}
		title := info.Title
		year, _ := strconv.Atoi(info.Year)
		hasScrapedNFO := false
		if year == 0 {
			ny := readYearFromAdjacentNFO(p)
			if ny == -1 {
				hasScrapedNFO = true
			} else {
				year = ny
			}
		}
		season := info.Season
		ep := info.Episode
		quality := info.Quality
		state := "OK"
		detail := "正常"
		target := ""
		mtype := "movie"
		if (ep > 0 && ep <= 2000) || isE0 {
			mtype = "episode"
		}
		if ext == ".strm" {
			raw, rerr := readFileLimited(p, 64<<10)
			target = extractFirstStrmTarget(raw)
			if localTarget, isLocal := resolveLocalStrmTargetPath(target); isLocal {
				if rerr != nil {
					state = "DEAD_LINK"
					detail = "STRM 文件读取失败"
				} else if fi, serr := os.Stat(localTarget); serr != nil || fi.IsDir() {
					state = "DEAD_LINK"
					if fi != nil && fi.IsDir() {
						detail = "本地目标指向目录而非文件"
					} else {
						detail = "本地目标文件已不存在"
					}
				}
			} else if rerr != nil || target == "" {
				state = "DEAD_LINK"
				detail = "STRM 目标地址为空或格式无效"
			} else if isAllowedRemoteStrmScheme(target) {
				if strings.ContainsAny(target, " \t\r\n") {
					state = "DEAD_LINK"
					detail = "STRM 远端地址含非法空白字符"
				} else if pu, perr := url.Parse(target); perr != nil || pu.Host == "" {
					state = "DEAD_LINK"
					detail = "STRM 远端地址缺少主机名"
				} else if expStr := pu.Query().Get("exp"); expStr != "" && strings.Contains(pu.Path, "/play/") {
					if expUnix, eerr := strconv.ParseInt(expStr, 10, 64); eerr == nil && expUnix > 0 && time.Now().Unix() > expUnix {
						state = "DEAD_LINK"
						detail = "STRM 签名链接已过期"
					}
				}
			} else if strings.HasPrefix(target, "./") || strings.HasPrefix(target, "../") {
				cand := filepath.Clean(filepath.Join(parentDir, filepath.FromSlash(target)))
				relChk, rerr2 := filepath.Rel(rootDir, cand)
				if rerr2 != nil || relChk == ".." || strings.HasPrefix(relChk, ".."+string(filepath.Separator)) {
					state = "DEAD_LINK"
					detail = "STRM 相对路径越界"
				} else if fi, serr := os.Stat(cand); serr != nil || fi.IsDir() {
					state = "DEAD_LINK"
					detail = "STRM 相对目标文件不存在或为目录"
				}
			} else {
				state = "DEAD_LINK"
				detail = "STRM 目标地址为空或格式无效"
			}
		}
		if state != "DEAD_LINK" && ep > 0 && ep <= 2000 && season > 0 && !isE0 {
			ids := ExtractExplicitIDs(p)
			if ids.TMDBID == 0 {
				if raw, rerr := readFileLimited(filepath.Join(seriesDir, "tvshow.nfo"), 64<<10); rerr == nil && len(raw) > 0 {
					ids.TMDBID = ParseNFOExtended(raw).TMDBID
				}
			}
			// Group episodes by explicit TMDB ID or normalized series root directory so mixed
			// filenames inside the same show folder (e.g. "Show.S01E01" + "S01E22") never split.
			tk := fmt.Sprintf("dir:%s|S%02d", strings.ToLower(filepath.ToSlash(filepath.Clean(seriesDir))), season)
			if sameCleanDir(seriesDir, rootDir) {
				tk = fmt.Sprintf("flat:%s|%d|S%02d", strings.ToLower(title), year, season)
			}
			if ids.TMDBID > 0 {
				tk = fmt.Sprintf("tmdb:%d|S%02d", ids.TMDBID, season)
			}
			grp := epTracker[tk]
			if grp == nil {
				grp = &auditEpGroup{
					title:   title,
					year:    year,
					season:  season,
					tmdbID:  ids.TMDBID,
					dir:     parentDir,
					seenEps: make(map[int]bool),
				}
				epTracker[tk] = grp
			}
			endEp := ep
			if info.EpisodeEnd > ep && info.EpisodeEnd <= 2000 {
				endEp = info.EpisodeEnd
			}
			for e := ep; e <= endEp; e++ {
				if !grp.seenEps[e] {
					grp.seenEps[e] = true
					grp.eps = append(grp.eps, e)
				}
			}
		}
		if year == 0 && !hasScrapedNFO && ep == 0 && !isE0 && state == "OK" {
			state = "UNMATCHED"
			detail = "缺少发行年份或剧集号，建议规范命名"
		}
		idx := len(assets)
		assets = append(assets, store.MediaAsset{
			MediaType:  mtype,
			Title:      title,
			Year:       year,
			SeasonNum:  season,
			EpisodeNum: ep,
			Quality:    quality,
			LocalPath:  p,
			StrmTarget: store.SanitizeURLSecrets(target),
			State:      state,
			Detail:     detail,
		})
		// Scope duplicate key by parent series/movie directory when year is missing to prevent false cross-show collisions.
		dirCtx := strings.ToLower(filepath.ToSlash(filepath.Dir(relFromRoot)))
		if year > 0 {
			dirCtx = ""
		}
		ed := extractEditionTag(d.Name())
		key := fmt.Sprintf("%s|%s|%d|%d|%d|%s|%s", dirCtx, strings.ToLower(title), year, season, ep, strings.ToLower(info.PartTag), ed)
		byTitleKey[key] = append(byTitleKey[key], idx)
		return nil
	})
	if walkErr != nil {
		return out, fmt.Errorf("扫描媒体库失败，未覆盖原有检查记录: %w", walkErr)
	}
	if err := ctx.Err(); err != nil {
		return out, err
	}

	// Detect duplicate versions (e.g. 1080p & 2160p)
	for _, idxs := range byTitleKey {
		if len(idxs) > 1 {
			for _, i := range idxs {
				if assets[i].State == "OK" {
					assets[i].State = "DUPLICATE"
					assets[i].Detail = fmt.Sprintf("检测到 %d 个重复版本", len(idxs))
				}
			}
		}
	}

	// Detect duplicate show/movie folders (e.g. "[tmdbid=X]" vs "{tmdbid-X}").
	assets = append(assets, detectDuplicateShowDirs(dirEntries)...)

	// Detect missing episodes (TMDB aired total when configured, otherwise local gap fallback).
	assets = appendMissingEpisodes(ctx, db, epTracker, assets)
	stats = computeAuditStats(assets)
	out.Assets = assets
	out.Stats = stats
	out.ScanIncomplete = scanIncomplete
	out.FailedDirs = failedDirs
	if scanIncomplete && strings.TrimSpace(out.IncompleteReason) == "" {
		out.IncompleteReason = fmt.Sprintf("%d 个子目录读取失败", len(failedDirs))
	}

	// GPT-11 & GPT-12: 残缺扫描不覆写快照；本地根扫描仅替换该本地根前缀，绝不清空其他存储或云盘记录
	if !scanIncomplete {
		if err := db.ReplaceMediaAssetsUnderPrefix(rootDir, assets); err != nil {
			return out, err
		}
	}
	return out, nil
}

/* ---------------- Media Server Refresh ---------------- */

func newMediaServerHTTPClient(timeout time.Duration) *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	dialer := &net.Dialer{Timeout: 8 * time.Second, KeepAlive: 30 * time.Second}
	tr.DialContext = func(dctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		if store.IsBlockedProxyHost(host) {
			return nil, fmt.Errorf("出于安全限制，媒体服务器禁止连接云元数据或保留地址：%s", host)
		}
		ips, lerr := net.DefaultResolver.LookupIPAddr(dctx, host)
		if lerr != nil || len(ips) == 0 {
			return nil, fmt.Errorf("无法解析媒体服务器地址：%s", host)
		}
		for _, ip := range ips {
			if a, ok := netip.AddrFromSlice(ip.IP); ok && store.IsBlockedProxyHost(a.Unmap().String()) {
				return nil, fmt.Errorf("出于安全限制，媒体服务器禁止解析到云元数据或保留地址：%s", ip.IP.String())
			}
		}
		var lastErr error
		for _, ip := range ips {
			hostIP := ip.IP.String()
			if ip.Zone != "" {
				hostIP += "%" + ip.Zone
			}
			conn, derr := dialer.DialContext(dctx, network, net.JoinHostPort(hostIP, port))
			if derr == nil {
				return conn, nil
			}
			lastErr = derr
		}
		return nil, lastErr
	}
	return &http.Client{
		Transport: tr,
		Timeout:   timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func validateMediaServerBaseURL(raw string) (string, error) {
	base := strings.TrimRight(strings.TrimSpace(raw), "/")
	if base == "" {
		return "", nil
	}
	u, err := url.Parse(base)
	if err != nil || (!strings.EqualFold(u.Scheme, "http") && !strings.EqualFold(u.Scheme, "https")) || u.Hostname() == "" {
		return "", fmt.Errorf("媒体服务器地址必须为合法的 http:// 或 https:// 地址")
	}
	if store.IsBlockedProxyHost(u.Hostname()) {
		return "", fmt.Errorf("出于安全限制，媒体服务器地址禁止指向云元数据或保留地址")
	}
	return base, nil
}

func applyMediaServerAuthHeader(req *http.Request, srv store.MediaServer) {
	if srv.APIKey == "" {
		return
	}
	switch srv.Type {
	case "fnos":
		req.Header.Set("Authorization", "Bearer "+srv.APIKey)
	case "plex":
		req.Header.Set("X-Plex-Token", srv.APIKey)
	default:
		req.Header.Set("X-Emby-Token", srv.APIKey)
	}
}

var mediaRefreshHTTPClient = newMediaServerHTTPClient(8 * time.Second)

func TriggerMediaServerRefresh(ctx context.Context, srv store.MediaServer, targetPath string) error {
	base, verr := validateMediaServerBaseURL(srv.Host)
	if verr != nil {
		return verr
	}
	if base == "" {
		return nil
	}
	c := mediaRefreshHTTPClient
	var method, endpoint string
	var bodyBytes []byte
	contentType := ""
	switch srv.Type {
	case "emby", "jellyfin":
		method = http.MethodPost
		if strings.TrimSpace(targetPath) != "" {
			bodyBytes, _ = json.Marshal(map[string]any{
				"Updates": []map[string]string{{"Path": targetPath, "UpdateType": "Modified"}},
			})
			endpoint = base + "/Library/Media/Updated"
			contentType = "application/json"
		} else {
			endpoint = base + "/Library/Refresh"
		}
	case "plex":
		method = http.MethodGet
		if strings.TrimSpace(targetPath) != "" {
			if secKey := lookupPlexSectionKey(ctx, c, base, srv.APIKey, targetPath); secKey != "" {
				q := url.Values{}
				q.Set("path", targetPath)
				endpoint = base + "/library/sections/" + url.PathEscape(secKey) + "/refresh?" + q.Encode()
				break
			}
		}
		endpoint = base + "/library/sections/all/refresh"
	case "fnos":
		method = http.MethodPost
		bodyBytes, _ = json.Marshal(map[string]any{"path": targetPath})
		endpoint = base + "/api/v1/library/refresh"
		contentType = "application/json"
	default:
		method = http.MethodPost
		endpoint = base + "/api/v1/library/refresh"
	}
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		if attempt > 0 {
			t := time.NewTimer(300 * time.Millisecond)
			select {
			case <-ctx.Done():
				t.Stop()
				return ctx.Err()
			case <-t.C:
			}
		}
		var bodyReader io.Reader
		if len(bodyBytes) > 0 {
			bodyReader = bytes.NewReader(bodyBytes)
		}
		req, err := http.NewRequestWithContext(ctx, method, endpoint, bodyReader)
		if err != nil {
			return err
		}
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		applyMediaServerAuthHeader(req, srv)
		resp, err := c.Do(req)
		if err != nil {
			lastErr = fmt.Errorf("「%s」刷新失败：%s", srv.Name, SanitizeErrForLog(err))
			continue
		}
		drainAndClose(resp.Body)
		if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusBadGateway ||
			resp.StatusCode == http.StatusServiceUnavailable || resp.StatusCode == http.StatusGatewayTimeout {
			lastErr = fmt.Errorf("「%s」刷新失败（HTTP %d），请检查地址与 API 密钥", srv.Name, resp.StatusCode)
			continue
		}
		if resp.StatusCode >= 400 {
			return fmt.Errorf("「%s」刷新失败（HTTP %d），请检查地址与 API 密钥", srv.Name, resp.StatusCode)
		}
		return nil
	}
	return lastErr
}

func lookupPlexSectionKey(ctx context.Context, c *http.Client, base, token, targetPath string) string {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/library/sections", nil)
	if err != nil {
		return ""
	}
	req.Header.Set("Accept", "application/json")
	if token != "" {
		req.Header.Set("X-Plex-Token", token)
	}
	resp, err := c.Do(req)
	if err != nil {
		return ""
	}
	defer drainAndClose(resp.Body)
	if resp.StatusCode >= 400 {
		return ""
	}
	var payload struct {
		MediaContainer struct {
			Directory []struct {
				Key      string `json:"key"`
				Location []struct {
					Path string `json:"path"`
				} `json:"Location"`
			} `json:"Directory"`
		} `json:"MediaContainer"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&payload); err != nil {
		return ""
	}
	normTarget := strings.TrimRight(strings.ReplaceAll(strings.TrimSpace(targetPath), "\\", "/"), "/")
	if normTarget == "" {
		return ""
	}
	bestKey := ""
	bestLen := -1
	for _, dir := range payload.MediaContainer.Directory {
		for _, loc := range dir.Location {
			rawLoc := strings.ReplaceAll(strings.TrimSpace(loc.Path), "\\", "/")
			if rawLoc == "" {
				continue
			}
			normLoc := strings.TrimRight(rawLoc, "/")
			if normLoc == "" {
				normLoc = "/"
			}
			caseInsensitive := runtime.GOOS == "windows" || (len(normTarget) >= 2 && normTarget[1] == ':') || (len(normLoc) >= 2 && normLoc[1] == ':')
			matched := false
			if normLoc == "/" {
				matched = strings.HasPrefix(normTarget, "/")
			} else if caseInsensitive {
				lowTarget := strings.ToLower(normTarget)
				lowLoc := strings.ToLower(normLoc)
				matched = lowTarget == lowLoc || strings.HasPrefix(lowTarget, lowLoc+"/")
			} else {
				matched = normTarget == normLoc || strings.HasPrefix(normTarget, normLoc+"/")
			}
			if matched && len(normLoc) > bestLen {
				bestLen = len(normLoc)
				bestKey = dir.Key
			}
		}
	}
	return bestKey
}

// TestMediaServer pings a configured media server to verify reachability and API key.
func TestMediaServer(ctx context.Context, srv store.MediaServer) (int64, error) {
	base, verr := validateMediaServerBaseURL(srv.Host)
	if verr != nil {
		return 0, verr
	}
	if base == "" {
		return 0, fmt.Errorf("未配置服务器地址")
	}
	endpoint := base + "/System/Info/Public"
	if (srv.Type == "emby" || srv.Type == "jellyfin") && strings.TrimSpace(srv.APIKey) != "" {
		endpoint = base + "/System/Info"
	} else if srv.Type == "plex" {
		if strings.TrimSpace(srv.APIKey) != "" {
			endpoint = base + "/library/sections"
		} else {
			endpoint = base + "/identity"
		}
	} else if srv.Type == "fnos" {
		endpoint = base + "/"
	}
	start := time.Now()
	c := newMediaServerHTTPClient(6 * time.Second)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return 0, err
	}
	applyMediaServerAuthHeader(req, srv)
	resp, err := c.Do(req)
	if err != nil {
		return 0, fmt.Errorf("%s", SanitizeErrForLog(err))
	}
	drainAndClose(resp.Body)
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return 0, fmt.Errorf("鉴权失败（HTTP %d），请检查 API 密钥或令牌", resp.StatusCode)
	}
	if resp.StatusCode >= 400 {
		return 0, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return max(int64(1), time.Since(start).Milliseconds()), nil
}

/* ---------------- Hot SQLite Backup & Verify ---------------- */

var restoreMu sync.Mutex

func CreateBackup(db *store.DB, backupDir, version, note string) (store.BackupSnapshot, error) {
	return CreateBackupWithPrefix(db, backupDir, version, note, "bk_")
}

// CreateBackupWithPrefix creates an online SQLite backup snapshot with a custom ID prefix (e.g. "ai-").
func CreateBackupWithPrefix(db *store.DB, backupDir, version, note, prefix string) (store.BackupSnapshot, error) {
	if err := os.MkdirAll(backupDir, 0o700); err != nil {
		return store.BackupSnapshot{}, err
	}
	if strings.TrimSpace(prefix) == "" {
		prefix = "bk_"
	}
	rb := make([]byte, 4)
	_, _ = rand.Read(rb)
	id := fmt.Sprintf("%s%d_%s", prefix, time.Now().Unix(), hex.EncodeToString(rb))
	dst := filepath.Join(backupDir, id+".db")
	if _, err := db.SQL().Exec(`VACUUM INTO ?`, filepath.ToSlash(dst)); err != nil {
		_ = os.Remove(dst)
		return store.BackupSnapshot{}, fmt.Errorf("vacuum into backup: %w", err)
	}
	_ = os.Chmod(dst, 0o600)
	info, err := os.Stat(dst)
	if err != nil {
		return store.BackupSnapshot{}, err
	}
	hash, err := fileSHA256(dst)
	if err != nil {
		return store.BackupSnapshot{}, err
	}
	if note == "" {
		note = "手动热快照"
	}
	snap := store.BackupSnapshot{
		ID:       id,
		Path:     dst,
		Ver:      version,
		SizeByte: info.Size(),
		SHA256:   hash,
		Note:     note,
		Verified: true,
		Time:     "刚刚",
		Size:     store.FormatBytes(info.Size()),
	}
	if err := db.SaveBackupMeta(snap); err != nil {
		_ = os.Remove(dst)
		return snap, err
	}
	return snap, nil
}

func VerifyBackup(db *store.DB, id string) (bool, string, error) {
	return VerifyBackupInDir(db, "", id)
}

func sqliteReadOnlyImmutableURI(filePath string) string {
	absFile, _ := filepath.Abs(filePath)
	slashFile := filepath.ToSlash(absFile)
	if !strings.HasPrefix(slashFile, "/") {
		slashFile = "/" + slashFile
	}
	return (&url.URL{Scheme: "file", Path: slashFile, RawQuery: "mode=ro&immutable=1"}).String()
}

func VerifyBackupInDir(db *store.DB, backupDir, id string) (bool, string, error) {
	b, err := db.GetBackupByID(id)
	if err != nil {
		return false, "", err
	}
	if strings.ToLower(filepath.Ext(b.Path)) != ".db" {
		return false, "", fmt.Errorf("备份文件扩展名非法")
	}
	if strings.TrimSpace(backupDir) != "" {
		absDir, derr := filepath.Abs(backupDir)
		absPath, perr := filepath.Abs(b.Path)
		if derr != nil || perr != nil {
			return false, "", fmt.Errorf("备份路径解析失败")
		}
		if evalDir, e1 := filepath.EvalSymlinks(absDir); e1 == nil {
			absDir = evalDir
		}
		if evalPath, e2 := filepath.EvalSymlinks(absPath); e2 == nil {
			absPath = evalPath
		}
		rel, rerr := filepath.Rel(absDir, absPath)
		if rerr != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return false, "", fmt.Errorf("备份文件路径超出安全备份目录")
		}
	}
	hash, err := fileSHA256(b.Path)
	if err != nil {
		return false, "", err
	}
	if hash != b.SHA256 {
		return false, hash, nil
	}
	// Open strictly READ-ONLY with valid RFC 8089 file: URI so verifying never modifies the backup file.
	roURI := sqliteReadOnlyImmutableURI(b.Path)
	roDB, err := sql.Open("sqlite", roURI)
	if err != nil {
		return false, hash, err
	}
	defer roDB.Close()
	var integrity string
	if err := roDB.QueryRow(`PRAGMA integrity_check`).Scan(&integrity); err != nil {
		return false, hash, err
	}
	if integrity != "ok" {
		return false, hash, fmt.Errorf("SQLite 完整性校验未通过：%s", integrity)
	}
	return true, hash, nil
}

// RestoreBackup validates the target snapshot, creates a pre-restore safety backup,
// and restores core configuration/data tables atomically on a dedicated SQLite connection.
func RestoreBackup(db *store.DB, runner *Runner, backupDir, version, id string) (store.BackupSnapshot, error) {
	if runner != nil {
		if err := runner.BeginMaintenance(); err != nil {
			return store.BackupSnapshot{}, err
		}
		defer runner.EndMaintenance()
	}
	return RestoreBackupUnderMaintenance(db, backupDir, version, id)
}

// RestoreBackupUnderMaintenance performs the backup restore assuming the caller already
// holds Runner maintenance mode (preventing active tasks from starting or being killed mid-run).
func RestoreBackupUnderMaintenance(db *store.DB, backupDir, version, id string) (store.BackupSnapshot, error) {
	restoreMu.Lock()
	defer restoreMu.Unlock()
	ok, _, err := VerifyBackupInDir(db, backupDir, id)
	if err != nil {
		return store.BackupSnapshot{}, fmt.Errorf("校验备份失败: %w", err)
	}
	if !ok {
		return store.BackupSnapshot{}, fmt.Errorf("备份快照校验未通过（SHA-256 或完整性异常），已拒绝恢复")
	}
	b, err := db.GetBackupByID(id)
	if err != nil {
		return store.BackupSnapshot{}, err
	}
	// Always create a safety backup before modifying current state.
	preSnap, err := CreateBackup(db, backupDir, version, "恢复前自动保护快照（"+id+"）")
	if err != nil {
		return store.BackupSnapshot{}, fmt.Errorf("创建恢复前安全快照失败：%w", err)
	}

	// Re-verify snapshot SHA-256 right before attaching read-only immutable URI.
	if hashNow, herr := fileSHA256(b.Path); herr != nil || hashNow != b.SHA256 {
		return preSnap, fmt.Errorf("恢复前复验快照 SHA-256 失败，已拒绝挂载")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	conn, err := db.SQL().Conn(ctx)
	if err != nil {
		return preSnap, fmt.Errorf("获取独占数据库连接失败: %w", err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, `ATTACH DATABASE ? AS restore_src`, sqliteReadOnlyImmutableURI(b.Path)); err != nil {
		return preSnap, fmt.Errorf("挂载备份快照失败: %w", err)
	}
	detached := false
	detachOrPoison := func() {
		if detached {
			return
		}
		detached = true
		if _, derr := conn.ExecContext(context.Background(), `DETACH DATABASE restore_src`); derr != nil {
			_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		}
	}
	defer detachOrPoison()

	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return preSnap, err
	}
	defer func() { _ = tx.Rollback() }()
	tables := []string{
		"kv_config", "storages", "pipelines", "plugins", "media_assets", "deletion_queue", "file_states",
		"subscriptions", "subscription_sources", "subscription_episodes", "subscription_candidates", "subscription_offline_jobs", "tg_source_channels",
		"filter_rule_groups", "subscription_history", "mcp_clients",
	}
	for _, tbl := range tables {
		// Copy intersection of columns so older backups remain restorable across schema additions.
		mainCols := make(map[string]bool)
		rows, qerr := tx.QueryContext(ctx, "PRAGMA main.table_info("+tbl+")")
		if qerr != nil {
			return preSnap, fmt.Errorf("读取主库表结构 %s 失败: %w", tbl, qerr)
		}
		for rows.Next() {
			var cid int
			var name, ctype string
			var notnull, pk int
			var dflt sql.NullString
			if serr := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); serr != nil {
				_ = rows.Close()
				return preSnap, fmt.Errorf("解析主库表结构 %s 失败: %w", tbl, serr)
			}
			mainCols[name] = true
		}
		if rerr := rows.Err(); rerr != nil {
			_ = rows.Close()
			return preSnap, fmt.Errorf("遍历主库表结构 %s 失败: %w", tbl, rerr)
		}
		_ = rows.Close()

		common := make([]string, 0, len(mainCols))
		srcRows, sqerr := tx.QueryContext(ctx, "PRAGMA restore_src.table_info("+tbl+")")
		if sqerr != nil {
			return preSnap, fmt.Errorf("读取备份表结构 %s 失败: %w", tbl, sqerr)
		}
		for srcRows.Next() {
			var cid int
			var name, ctype string
			var notnull, pk int
			var dflt sql.NullString
			if serr := srcRows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); serr != nil {
				_ = srcRows.Close()
				return preSnap, fmt.Errorf("解析备份表结构 %s 失败: %w", tbl, serr)
			}
			if mainCols[name] {
				common = append(common, name)
			}
		}
		if rerr := srcRows.Err(); rerr != nil {
			_ = srcRows.Close()
			return preSnap, fmt.Errorf("遍历备份表结构 %s 失败: %w", tbl, rerr)
		}
		_ = srcRows.Close()

		if len(common) == 0 {
			var srcTblCnt int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM restore_src.sqlite_master WHERE type='table' AND name=?`, tbl).Scan(&srcTblCnt); err != nil {
				return preSnap, fmt.Errorf("检查备份表 %s 是否存在失败: %w", tbl, err)
			}
			if srcTblCnt > 0 {
				return preSnap, fmt.Errorf("备份表 %s 存在但无兼容列，已中止恢复以防清空主表", tbl)
			}
			if _, err := tx.ExecContext(ctx, "DELETE FROM main."+tbl); err != nil {
				return preSnap, fmt.Errorf("清空表 %s 失败: %w", tbl, err)
			}
			continue
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM main."+tbl); err != nil {
			return preSnap, fmt.Errorf("清空表 %s 失败: %w", tbl, err)
		}
		colList := strings.Join(common, ",")
		if _, err := tx.ExecContext(ctx, fmt.Sprintf("INSERT INTO main.%s(%s) SELECT %s FROM restore_src.%s", tbl, colList, colList, tbl)); err != nil {
			return preSnap, fmt.Errorf("恢复表 %s 失败: %w", tbl, err)
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM main.metadata_cache`); err != nil {
		return preSnap, fmt.Errorf("清空元数据缓存表失败: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO media_assets_fts(media_assets_fts) VALUES('rebuild')`); err != nil {
		return preSnap, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE main.pipelines SET status='idle', active_step='' WHERE status IN ('running', 'queued')`); err != nil {
		return preSnap, err
	}
	// Converge in-flight deletion_queue rows restored from snapshot so none stay stuck.
	if _, err := tx.ExecContext(ctx, `UPDATE main.deletion_queue SET status='ready', reason='备份恢复收敛：待重新核验' WHERE status='verifying'`); err != nil {
		return preSnap, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE main.deletion_queue SET status='blocked', reason='备份恢复收敛：原删除中断，需人工核实' WHERE status='deleting'`); err != nil {
		return preSnap, err
	}
	nowStr := time.Now().UTC().Format(time.RFC3339)
	if _, err := tx.ExecContext(ctx, `UPDATE main.undo_journal SET payload_json='{}', undone_at=CASE WHEN undone_at='' THEN ? ELSE undone_at END`, nowStr); err != nil {
		return preSnap, err
	}
	if err := tx.Commit(); err != nil {
		return preSnap, err
	}
	// Reset in-memory caches before releasing the exclusive SQLite connection so no concurrent reader observes stale values.
	db.ResetMcpUsage()
	db.InvalidateSystemSettingsCache()
	// Release the exclusive SQLite connection BEFORE calling EnsureDefaultPlugins() (MaxOpenConns=1 pool).
	detachOrPoison()
	_ = conn.Close()
	_ = db.EnsureDefaultPlugins()
	storage.InvalidateSharedDriver("")
	return preSnap, nil
}

// RewriteStrmContents replaces matching strings in all .strm files under dirPath and returns reversal map.
func readFileLimited(p string, maxBytes int64) ([]byte, error) {
	info, err := os.Stat(p)
	if err != nil {
		return nil, err
	}
	if info.Size() > maxBytes {
		return nil, fmt.Errorf("file too large: %d", info.Size())
	}
	return os.ReadFile(p)
}

func writeFileAtomic(p string, data []byte) error {
	perm := os.FileMode(0o644)
	if info, err := os.Stat(p); err == nil {
		perm = info.Mode().Perm()
	}
	dir := filepath.Dir(p)
	tmpF, err := os.CreateTemp(dir, ".cirro-rw-*")
	if err != nil {
		return err
	}
	tmpPath := tmpF.Name()
	if _, err := tmpF.Write(data); err != nil {
		_ = tmpF.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	_ = tmpF.Sync()
	if err := tmpF.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	_ = os.Chmod(tmpPath, perm)
	if err := os.Rename(tmpPath, p); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

const (
	maxRewriteStrmFiles = 50000
	maxRewriteUndoBytes = 32 << 20
)

func writeFileAtomicWithMode(p string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(p)
	tmp, err := os.CreateTemp(dir, ".cirro-rewrite-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if perm == 0 {
		perm = 0o644
	}
	_ = os.Chmod(tmpPath, perm)
	if err := os.Rename(tmpPath, p); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

func RewriteStrmContents(dirPath, findText, replaceText string) (int, map[string]string, error) {
	if findText == "" {
		return 0, nil, fmt.Errorf("查找内容不能为空")
	}
	changed := 0
	undoBytes := 0
	undoMap := make(map[string]string)
	origModes := make(map[string]os.FileMode)
	err := filepath.WalkDir(dirPath, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		if strings.ToLower(filepath.Ext(d.Name())) != ".strm" {
			return nil
		}
		raw, err := readFileLimited(p, 64<<10)
		if err != nil {
			return nil
		}
		oldText := string(raw)
		if !strings.Contains(oldText, findText) {
			return nil
		}
		if changed >= maxRewriteStrmFiles {
			return fmt.Errorf("单次批量替换超出文件上限（%d 个），已自动回滚", maxRewriteStrmFiles)
		}
		if undoBytes+len(oldText) > maxRewriteUndoBytes {
			return fmt.Errorf("单次批量替换撤销快照超出 32 MiB 上限，已自动回滚")
		}
		perm := os.FileMode(0o644)
		if info, ierr := os.Lstat(p); ierr == nil {
			perm = info.Mode().Perm()
		}
		newText := strings.ReplaceAll(oldText, findText, replaceText)
		if err := writeFileAtomicWithMode(p, []byte(newText), perm); err != nil {
			return err
		}
		undoMap[p] = oldText
		origModes[p] = perm
		undoBytes += len(oldText)
		changed++
		return nil
	})
	if err != nil && len(undoMap) > 0 {
		for p, orig := range undoMap {
			_ = writeFileAtomicWithMode(p, []byte(orig), origModes[p])
		}
		return 0, nil, err
	}
	return changed, undoMap, err
}

// ExportDiagnostics produces a sanitized diagnostic snapshot without any secrets.
func ExportDiagnostics(db *store.DB, version, dataDir string) ([]byte, error) {
	storages, _ := db.ListStorages(false)
	for i := range storages {
		if strings.TrimSpace(storages[i].Config.Username) != "" {
			storages[i].Config.Username = "[REDACTED]"
		}
		if storages[i].LastError != "" {
			storages[i].LastError = store.SanitizeURLSecrets(SanitizeErrForLog(errors.New(storages[i].LastError)))
		}
	}
	pipelines, _ := db.ListPipelines()
	for i := range pipelines {
		pipelines[i] = store.MaskPipelineSecrets(pipelines[i])
	}
	runs, _ := db.ListRuns(50)
	for i := range runs {
		if runs[i].Detail != "" {
			runs[i].Detail = store.SanitizeURLSecrets(SanitizeErrForLog(errors.New(runs[i].Detail)))
		}
		if runs[i].ErrorMessage != "" {
			runs[i].ErrorMessage = store.SanitizeURLSecrets(SanitizeErrForLog(errors.New(runs[i].ErrorMessage)))
		}
	}
	plugins, _ := db.ListPlugins()
	sys, _ := db.GetSystemSettings()
	sys = store.SanitizeSystemSettings(sys, "[REDACTED]")
	if strings.TrimSpace(sys.NotifyTGChatID) != "" {
		sys.NotifyTGChatID = "[REDACTED]"
	}
	if strings.TrimSpace(sys.NotifyMuseChatID) != "" {
		sys.NotifyMuseChatID = "[REDACTED]"
	}
	for i := range plugins {
		if plugins[i].Config != nil {
			plugins[i].Config = store.MaskExtra(plugins[i].Config)
			for _, uk := range []string{"proxyUrl", "proxy_url", "aiBaseUrl", "ai_base_url", "metaAiBaseUrl", "meta_ai_base_url", "cfSolverUrl", "cf_solver_url", "tmdbApiBaseUrl", "tmdb_api_base_url", "tmdbImgBaseUrl", "tmdb_img_base_url", "mirrorUrl", "mirror_url", "publicUrl", "public_url", "host", "baseUrl", "base_url", "tgBridgeUrl", "tg_bridge_url"} {
				if pURL, ok := plugins[i].Config[uk].(string); ok && pURL != "" {
					plugins[i].Config[uk] = store.SanitizeURLSecrets(pURL)
				}
			}
			for _, wk := range []string{"webhookUrl", "webhook_url"} {
				if pURL, ok := plugins[i].Config[wk].(string); ok && pURL != "" {
					plugins[i].Config[wk] = store.SanitizeEndpointURL(pURL)
				}
			}
			if u, ok := plugins[i].Config["username"].(string); ok && strings.TrimSpace(u) != "" {
				plugins[i].Config["username"] = "[REDACTED]"
			}
		}
		for j := range plugins[i].Fields {
			fKey := plugins[i].Fields[j].Key
			masked := store.MaskExtra(map[string]any{fKey: plugins[i].Fields[j].Val})
			plugins[i].Fields[j].Val = masked[fKey]
			if strings.EqualFold(fKey, "username") {
				if u, ok := plugins[i].Fields[j].Val.(string); ok && strings.TrimSpace(u) != "" {
					plugins[i].Fields[j].Val = "[REDACTED]"
				}
			}
		}
	}
	servers, _ := db.ListMediaServers()
	for i := range servers {
		servers[i].Host = store.SanitizeURLSecrets(servers[i].Host)
		if servers[i].APIKey != "" {
			servers[i].APIKey = "[REDACTED]"
		}
	}
	mw, _ := db.GetMediaWarpSettings()
	mw.SignSecret = "[REDACTED]"
	mw.BaseURL = store.SanitizeURLSecrets(mw.BaseURL)
	mw.ProxyUpstream = store.SanitizeURLSecrets(mw.ProxyUpstream)
	for i := range mw.ProxyInstances {
		mw.ProxyInstances[i].Upstream = store.SanitizeURLSecrets(mw.ProxyInstances[i].Upstream)
	}
	payload := map[string]any{
		"version":      version,
		"dataDir":      dataDir,
		"exportedAt":   time.Now().Format(time.RFC3339),
		"system":       sys,
		"mediawarp":    mw,
		"mediaServers": servers,
		"storages":     storages,
		"pipelines":    pipelines,
		"plugins":      plugins,
		"recentRuns":   runs,
	}
	return json.MarshalIndent(payload, "", "  ")
}

func drainAndClose(rc io.ReadCloser) {
	if rc == nil {
		return
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(rc, 64<<10))
	_ = rc.Close()
}
