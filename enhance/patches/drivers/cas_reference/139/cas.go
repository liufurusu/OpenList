//go:build ignore

package _139

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/OpenListTeam/OpenList/v4/drivers/base"
	"github.com/OpenListTeam/OpenList/v4/internal/casmeta"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/OpenListTeam/OpenList/v4/internal/stream"
	"github.com/OpenListTeam/OpenList/v4/pkg/utils"
)

const (
	casTempDirName             = "TEMP"
	casTempFileKeepDuration    = 3 * time.Minute // 临时文件保留时长，给播放器下载留出足够时间
	casRestoreLargeFileMaxRetries = 5            // 大文件恢复重试次数
	casRestoreSmallFileMaxRetries = 2            // 小文件恢复重试次数
)

type casUploadInfo = casmeta.Info

func isCASName(name string) bool {
	return casmeta.IsName(name)
}

func (d *Yun139) shouldUploadCAS(name string) bool {
	return d.GenerateCAS && !isCASName(name) && casmeta.ExtAllowed(name, d.CASExtAllowlist)
}

func (d *Yun139) shouldDeleteSource() bool {
	return d.GenerateCAS && d.DeleteSource
}

func (d *Yun139) CASDownloadRestoreEnabled() bool {
	return d.CASDownloadRestore
}

func (d *Yun139) shouldPlayCAS(file model.Obj, args model.LinkArgs) bool {
	if d.Addition.Type != MetaPersonalNew || !isCASName(file.GetName()) {
		return false
	}
	return strings.EqualFold(args.Type, "cas_video")
}

func (d *Yun139) CASPreviewName(ctx context.Context, file model.Obj) (string, error) {
	if !isCASName(file.GetName()) {
		return file.GetName(), nil
	}
	info, err := d.parseCASFromObj(ctx, file)
	if err != nil {
		return "", err
	}
	previewName, err := resolveCASRestoreName(file.GetName(), info)
	if err != nil {
		return "", err
	}
	if !casmeta.ExtAllowed(previewName, d.CASExtAllowlist) {
		return file.GetName(), nil
	}
	if !d.CASDownloadRestore && !isVideoName(previewName) {
		return file.GetName(), nil
	}
	return previewName, nil
}

func (d *Yun139) prepareCASPut(ctx context.Context, dstDir model.Obj, file model.FileStreamer) (model.FileStreamer, model.Obj, bool, error) {
	if !d.RestoreSourceFromCAS || !isCASName(file.GetName()) {
		return file, nil, false, nil
	}
	casData, err := io.ReadAll(file)
	if err != nil {
		return nil, nil, true, err
	}
	info, err := d.parseCAS(casData)
	if err != nil {
		return nil, nil, true, err
	}
	restoredName, err := resolveCASRestoreName(file.GetName(), info)
	if err != nil {
		return nil, nil, true, err
	}
	if !casmeta.ExtAllowed(restoredName, d.CASExtAllowlist) {
		return &stream.FileStream{
			Ctx:               ctx,
			Obj:               file,
			Reader:            bytes.NewReader(casData),
			Mimetype:          file.GetMimetype(),
			ForceStreamUpload: file.IsForceStreamUpload(),
			Exist:             file.GetExist(),
		}, nil, false, nil
	}
	restored, err := d.restoreCAS(ctx, dstDir, info, file.GetName(), false)
	return nil, restored, true, err
}

func (d *Yun139) uploadCAS(ctx context.Context, dstDir model.Obj, info *casUploadInfo) (model.Obj, error) {
	if info == nil || !d.shouldUploadCAS(info.Name) {
		return nil, nil
	}
	content, err := casmeta.Encode(info)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	casObj := &model.Object{
		Name:     casmeta.FileName(info.Name),
		Size:     int64(len(content)),
		Modified: now,
		Ctime:    now,
		HashInfo: utils.NewHashInfo(utils.MD5, utils.HashData(utils.MD5, content)),
	}
	casStream := &stream.FileStream{
		Ctx:      ctx,
		Obj:      casObj,
		Reader:   bytes.NewReader(content),
		Mimetype: "text/plain",
	}
	uploadedCASObj, _, err := d.personalPut(ctx, dstDir, casStream, func(float64) {})
	if err != nil {
		return nil, err
	}
	if uploadedCASObj != nil {
		return uploadedCASObj, nil
	}
	return casObj, nil
}

func (d *Yun139) deleteSource(ctx context.Context, dstDir model.Obj, uploadedObj model.Obj, info *casUploadInfo) error {
	if info == nil || !d.shouldDeleteSource() || !d.shouldUploadCAS(info.Name) {
		return nil
	}
	if uploadedObj == nil || uploadedObj.GetID() == "" {
		var err error
		uploadedObj, err = d.findPersonalFileByName(ctx, info.Name, dstDir.GetID())
		if err != nil {
			return err
		}
	}
	return d.deletePersonalPermanently(ctx, uploadedObj)
}

func (d *Yun139) parseCAS(data []byte) (*casUploadInfo, error) {
	return casmeta.Decode(data)
}

func (d *Yun139) parseCASFromObj(ctx context.Context, file model.Obj) (*casUploadInfo, error) {
	link, err := d.Link(ctx, file, model.LinkArgs{Type: "raw_cas"})
	if err != nil {
		return nil, err
	}
	defer link.Close()
	if link.URL == "" {
		return nil, fmt.Errorf("cas link has no url")
	}
	req := base.RestyClient.R().SetContext(ctx)
	if link.Header != nil {
		req.SetHeaders(headerToMap(link.Header))
	}
	resp, err := req.Get(link.URL)
	if err != nil {
		return nil, err
	}
	return d.parseCAS(resp.Body())
}

func resolveCASRestoreName(casName string, info *casUploadInfo) (string, error) {
	return casmeta.ResolveRestoreName(casName, info)
}

func (d *Yun139) shouldRestoreCASWithPCHeaders() bool {
	if d.CASRestoreUsePCHeaders {
		return true
	}
	raw := strings.TrimSpace(d.Storage.Addition)
	if raw == "" {
		return true
	}
	var addition map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &addition); err != nil {
		return true
	}
	value, ok := addition["cas_restore_use_pc_headers"]
	if !ok {
		return true
	}
	var enabled bool
	if err := json.Unmarshal(value, &enabled); err != nil {
		return true
	}
	return enabled
}

func (d *Yun139) applyCASRestorePCHeadersDefault() {
	d.CASRestoreUsePCHeaders = d.shouldRestoreCASWithPCHeaders()
}

// pcRestoreNoWebFallbackThreshold is the size above which 139 cloud only
// accepts CAS restore via PC headers; the web client returns "权益不足" for
// such files, so we must never fall back to web headers for them.
const pcRestoreNoWebFallbackThreshold = 50 * utils.GB

// casRestoreCreateFn matches the signature of personalCreateBySHA256 /
// pcPersonalCreateBySHA256 so callers (and tests) can inject the post path.
type casRestoreCreateFn func(ctx context.Context, dstDir model.Obj, name string, size int64, fullHash string, fileRenameMode string) (*PersonalUploadResp, []PartInfo, error)

func (d *Yun139) createCASRestoreBySHA256(ctx context.Context, dstDir model.Obj, name string, size int64, fullHash string) (*PersonalUploadResp, error) {
	return d.createCASRestoreBySHA256WithPosts(ctx, dstDir, name, size, fullHash, d.pcPersonalCreateBySHA256, d.personalCreateBySHA256)
}

func (d *Yun139) createCASRestoreBySHA256WithPosts(ctx context.Context, dstDir model.Obj, name string, size int64, fullHash string, pcCreate casRestoreCreateFn, webCreate casRestoreCreateFn) (*PersonalUploadResp, error) {
	if !d.shouldRestoreCASWithPCHeaders() {
		resp, _, err := webCreate(ctx, dstDir, name, size, fullHash, "auto_rename")
		return resp, err
	}

	// For files larger than ~50GiB the web client cannot restore at all, so a
	// fallback to web headers would always fail with "权益不足". Keep retrying
	// PC headers instead, with a longer backoff to let the cloud finish indexing
	// the SHA256 (eventual consistency can make the first attempt miss).
	requirePC := size > pcRestoreNoWebFallbackThreshold
	maxAttempts := casRestoreSmallFileMaxRetries
	if requirePC {
		maxAttempts = casRestoreLargeFileMaxRetries
	}
	var lastErr error
	restoreStart := time.Now()
	for attempt := 0; attempt < maxAttempts; attempt++ {
		resp, _, err := pcCreate(ctx, dstDir, name, size, fullHash, "auto_rename")
		if err == nil {
			elapsed := time.Since(restoreStart)
			if attempt > 0 {
				utils.Log.Infof("139yun: CAS restore succeeded on attempt %d/%d after %v (name=%s, size=%s)",
					attempt+1, maxAttempts, elapsed, name, formatBytes(size))
			} else {
				utils.Log.Debugf("139yun: CAS restore succeeded on first attempt in %v (name=%s, size=%s)",
					elapsed, name, formatBytes(size))
			}
			return resp, nil
		}
		if utils.IsCanceled(ctx) {
			return nil, err
		}
		lastErr = err
		utils.Log.Warnf("139yun: CAS restore PC headers create attempt %d/%d failed for %q (size=%s): %v",
			attempt+1, maxAttempts, name, formatBytes(size), err)
		if !requirePC {
			break
		}
		// 递增等待：1s, 2s, 3s, 4s, 5s，给 139 云端足够时间完成 SHA256 索引
		time.Sleep(time.Duration(attempt+1) * time.Second)
	}

	elapsed := time.Since(restoreStart)
	if requirePC {
		return nil, fmt.Errorf("cas restore failed (PC headers, large file) after %v: %w", elapsed, lastErr)
	}
	utils.Log.Warnf("139yun: CAS restore PC headers create failed for %q (size=%s) after %v, falling back to web headers: %v",
		name, formatBytes(size), elapsed, lastErr)
	resp, _, err := webCreate(ctx, dstDir, name, size, fullHash, "auto_rename")
	return resp, err
}

func (d *Yun139) restoreCAS(ctx context.Context, dstDir model.Obj, info *casUploadInfo, casName string, temp bool) (model.Obj, error) {
	targetName, err := resolveCASRestoreName(casName, info)
	if err != nil {
		return nil, err
	}
	if !casmeta.ExtAllowed(targetName, d.CASExtAllowlist) {
		return nil, fmt.Errorf("cas restore skipped: extension of %q is not allowed", targetName)
	}
	if info.SHA256 == "" {
		return nil, fmt.Errorf("cas restore failed: missing sha256")
	}
	if temp {
		targetName = fmt.Sprintf("TEMP_%d_%s_%s", time.Now().UnixNano()/1e6, randomSuffix(), targetName)
	}
	if existing, err := d.findPersonalFileByName(ctx, targetName, dstDir.GetID()); err == nil && !temp {
		return existing, nil
	}

	// 记录 CAS 恢复耗时
	restoreStart := time.Now()
	resp, err := d.createCASRestoreBySHA256(ctx, dstDir, targetName, info.Size, info.SHA256)
	elapsed := time.Since(restoreStart)
	if err != nil {
		utils.Log.Warnf("139yun: CAS restore FAILED for %q (size=%s, sha256=%s) after %v: %v",
			targetName, formatBytes(info.Size), shortHash(info.SHA256), elapsed, err)
		return nil, err
	}
	utils.Log.Infof("139yun: CAS restore SUCCEED for %q (size=%s, sha256=%s) in %v",
		targetName, formatBytes(info.Size), shortHash(info.SHA256), elapsed)

	if !resp.Data.Exist && !resp.Data.RapidUpload && resp.Data.PartInfos != nil {
		return nil, fmt.Errorf("cas restore failed: source file data does not exist in cloud")
	}
	return d.personalObjFromUploadResp(resp, targetName, info.Size, info.SHA256), nil
}

func (d *Yun139) linkCASVideo(ctx context.Context, file model.Obj, args model.LinkArgs) (*model.Link, error) {
	start := time.Now()
	fileName := file.GetName()

	info, err := d.parseCASFromObj(ctx, file)
	if err != nil {
		return nil, err
	}
	previewName, err := resolveCASRestoreName(file.GetName(), info)
	if err != nil {
		return nil, err
	}
	if !casmeta.ExtAllowed(previewName, d.CASExtAllowlist) || (!d.CASDownloadRestore && !isVideoName(previewName)) {
		return d.Link(ctx, file, model.LinkArgs{IP: args.IP, Header: args.Header, Type: "raw_cas", Redirect: args.Redirect})
	}
	tempRoot, err := d.ensurePersonalTempDir(ctx)
	if err != nil {
		return nil, err
	}
	restoreInfo := *info
	restoreInfo.Name = previewName
	tempObj, err := d.restoreCAS(ctx, tempRoot, &restoreInfo, casmeta.FileName(previewName), true)
	if err != nil {
		return nil, err
	}
	url, err := d.personalGetLink(tempObj.GetID())
	if err != nil {
		_ = d.deletePersonalPermanently(context.TODO(), tempObj)
		return nil, err
	}
	// 延迟删除临时文件，给大文件下载留出足够时间（3分钟）
	go func() {
		time.Sleep(casTempFileKeepDuration)
		if err := d.deletePersonalPermanently(context.TODO(), tempObj); err != nil {
			utils.Log.Errorf("cas139TempDeleteError:%s", err)
		}
	}()

	utils.Log.Infof("139yun: CAS video link generated for %q (size=%s) in %v, temp file will be kept for %v",
		fileName, formatBytes(info.Size), time.Since(start), casTempFileKeepDuration)
	return newCASVideoLink(url, info.Size), nil
}

func newCASVideoLink(url string, size int64) *model.Link {
	return &model.Link{
		URL:              url,
		ContentLength:    size,
		RequireReference: true,
	}
}

func (d *Yun139) ensurePersonalTempDir(ctx context.Context) (model.Obj, error) {
	if obj, err := d.findPersonalFolderByName(ctx, casTempDirName, d.RootFolderID); err == nil {
		return obj, nil
	}
	data := base.Json{
		"parentFileId":   d.RootFolderID,
		"name":           casTempDirName,
		"description":    "",
		"type":           "folder",
		"fileRenameMode": "force_rename",
	}
	var resp PersonalUploadResp
	_, err := d.personalPost("/file/create", data, &resp)
	if err != nil {
		return nil, err
	}
	return &model.Object{
		ID:       resp.Data.FileId,
		Name:     casTempDirName,
		IsFolder: true,
		Modified: time.Now(),
		Ctime:    time.Now(),
	}, nil
}

func (d *Yun139) findPersonalFileByName(ctx context.Context, name string, parentId string) (model.Obj, error) {
	return d.findPersonalObjByName(ctx, name, parentId, false)
}

func (d *Yun139) findPersonalFolderByName(ctx context.Context, name string, parentId string) (model.Obj, error) {
	return d.findPersonalObjByName(ctx, name, parentId, true)
}

func (d *Yun139) findPersonalObjByName(ctx context.Context, name string, parentId string, folder bool) (model.Obj, error) {
	items, err := d.personalGetFiles(parentId)
	if err != nil {
		return nil, err
	}
	for _, item := range items {
		if item.GetName() == name && item.IsDir() == folder {
			return item, nil
		}
	}
	return nil, fmt.Errorf("object not found: %s", name)
}

func (d *Yun139) deletePersonalPermanently(ctx context.Context, obj model.Obj) error {
	if obj == nil || obj.GetID() == "" {
		return nil
	}
	if err := d.Remove(ctx, obj); err != nil {
		return err
	}
	// 清空回收站项为“尽力而为”操作：源文件已从目录移入回收站，
	// 若此步骤失败不应让整次上传/同步失败（否则“移动/删源”场景下源文件不会被删除）。
	if _, err := d.personalPost("/file/batchDelete", base.Json{"fileIds": []string{obj.GetID()}}, nil); err != nil {
		utils.Log.Warnf("139yun: permanently delete recycle-bin item failed for %q: %v", obj.GetName(), err)
	}
	return nil
}

func headerToMap(header http.Header) map[string]string {
	headers := make(map[string]string, len(header))
	for key, values := range header {
		if len(values) > 0 {
			headers[key] = values[0]
		}
	}
	return headers
}

func isVideoName(name string) bool {
	switch strings.ToLower(path.Ext(name)) {
	case ".mp4", ".mkv", ".avi", ".mov", ".webm", ".flv", ".ts", ".m2ts", ".wmv", ".rmvb", ".m4v", ".mpg", ".mpeg", ".3gp":
		return true
	default:
		return false
	}
}

func randomSuffix() string {
	s := fmt.Sprintf("%d", time.Now().UnixNano())
	if len(s) > 5 {
		return s[len(s)-5:]
	}
	return s
}

// formatBytes 将字节数转为可读格式，如 "50.3 GiB"
func formatBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for n >= div*unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}

// shortHash 返回 SHA256 的前 8 位用于日志展示
func shortHash(h string) string {
	if len(h) > 8 {
		return h[:8]
	}
	return h
}
