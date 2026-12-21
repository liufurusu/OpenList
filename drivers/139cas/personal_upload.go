package _139cas

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"math"
	"math/rand"
	"net/http"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/OpenListTeam/OpenList/v4/drivers/base"
	"github.com/OpenListTeam/OpenList/v4/internal/driver"
	"github.com/OpenListTeam/OpenList/v4/internal/harmony"
	"github.com/OpenListTeam/OpenList/v4/internal/liveconfig"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	streampkg "github.com/OpenListTeam/OpenList/v4/internal/stream"
	"github.com/OpenListTeam/OpenList/v4/pkg/http_range"
	"github.com/OpenListTeam/OpenList/v4/pkg/utils"
	"github.com/OpenListTeam/OpenList/v4/pkg/utils/random"
	log "github.com/sirupsen/logrus"
)

type personalAuditKey struct {
	d  *Yun139
	id string
}

// personalAuditMap 保存 /file/list 返回的 auditResult（key=驱动实例+fileId）。
var personalAuditMap sync.Map

// IsHarmonizedObj 判断对象是否在最近一次目录列表中 auditResult==3（供和谐扫描使用）。
func (d *Yun139) IsHarmonizedObj(obj model.Obj) bool {
	if obj == nil {
		return false
	}
	v, ok := personalAuditMap.Load(personalAuditKey{d: d, id: obj.GetID()})
	if !ok {
		return false
	}
	audit, _ := v.(int)
	return audit == harmony.AuditResultHarmonized
}

const (
	defaultUploadPartSize    int64 = 5 * utils.MB // 官方 PC 客户端分片大小
	defaultUploadPartWorkers       = 10
	defaultUploadConnLimit         = 16
	uploadTailConcurrency          = 6
	uploadTailNearParts            = 8
	uploadPartTries                = 4
	uploadPartPageSize             = 100

	uploadCTypeOctStream   = "application/oct-stream"
	uploadCTypeOctetStream = "application/octet-stream"
	uploadCTypeJpeg        = "image/jpeg"
)

// 尾片守护等待时间：仅剩最后一片、正文发完且等待超过该时长时启动备用 PUT。
var uploadTailHedgeAfter = 5 * time.Second

type uploadConnGate struct {
	limit int
	sem   chan struct{}
}

func newUploadConnGate(limit int) *uploadConnGate {
	if limit < 1 {
		limit = defaultUploadConnLimit
	}
	return &uploadConnGate{limit: limit, sem: make(chan struct{}, limit)}
}

func (g *uploadConnGate) acquire(ctx context.Context) error {
	select {
	case g.sem <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (g *uploadConnGate) release() {
	<-g.sem
}

var uploadGateMu sync.Mutex

type uploadClientKey struct {
	base *http.Client
	sec  int64
}

var uploadClientCache sync.Map // uploadClientKey -> *http.Client

func uploadPartReadTimeout(length int64) time.Duration {
	sec := int(float64(length) / float64(utils.MB) * 4)
	if sec < 60 {
		sec = 60
	}
	if sec > 300 {
		sec = 300
	}
	return time.Duration(sec) * time.Second
}

// uploadHTTPClient returns a cached client whose Transport waits at most
// ResponseHeaderTimeout for the server response after the part body is written.
func (d *Yun139) uploadHTTPClient(timeout time.Duration) *http.Client {
	if base.HttpClient == nil {
		return http.DefaultClient
	}
	sec := int64(timeout / time.Second)
	key := uploadClientKey{base: base.HttpClient, sec: sec}
	if v, ok := uploadClientCache.Load(key); ok {
		return v.(*http.Client)
	}
	var transport *http.Transport
	if t, ok := base.HttpClient.Transport.(*http.Transport); ok {
		transport = t.Clone()
	} else if base.HttpClient.Transport == nil {
		transport = http.DefaultTransport.(*http.Transport).Clone()
	} else {
		return base.HttpClient
	}
	transport.ResponseHeaderTimeout = time.Duration(sec) * time.Second
	client := &http.Client{Transport: transport, Timeout: base.HttpClient.Timeout}
	actual, _ := uploadClientCache.LoadOrStore(key, client)
	return actual.(*http.Client)
}

func (d *Yun139) getUploadPartSize() int64 {
	if d.CustomUploadPartSize > 0 {
		return d.CustomUploadPartSize
	}
	return defaultUploadPartSize
}

func (d *Yun139) getUploadPartWorkers() int {
	workers := int(liveconfig.Yun139UploadPartWorkers.Load())
	if workers <= 0 {
		workers = d.UploadPartWorkers
	}
	if workers <= 0 {
		workers = defaultUploadPartWorkers
	}
	return workers
}

func (d *Yun139) getUploadConnLimit() int {
	limit := int(liveconfig.Yun139UploadConnLimit.Load())
	if limit <= 0 {
		limit = d.UploadConnLimit
	}
	if limit <= 0 {
		limit = defaultUploadConnLimit
	}
	return limit
}

func (d *Yun139) getUploadGate() *uploadConnGate {
	limit := d.getUploadConnLimit()
	uploadGateMu.Lock()
	defer uploadGateMu.Unlock()
	if d.uploadGate == nil || d.uploadGate.limit != limit {
		d.uploadGate = newUploadConnGate(limit)
	}
	return d.uploadGate
}

func sleepWithContext(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// ---------------------------------------------------------------------------
// SHA-256 with OpenSSL-compatible intermediate state checkpoints.
//
// 官方 PC 的 parallelHashCtx.h 是每个分片开始前 OpenSSL SHA256_CTX.h[8]，
// 不是独立哈希。为了在保持分片检查点的同时获得标准库的 SHA-NI 加速，
// 这里直接使用 crypto/sha256，并在到达分片边界时通过 encoding.BinaryMarshaler
// 取出中间 h[8]（MarshalBinary 布局：4 字节魔数 + 8 个大端 uint32 状态字 + ...）。
// ---------------------------------------------------------------------------

type checkpointSHA256 struct {
	hash.Hash
	processed uint64
	partSize  int64
	contexts  [][]uint32
}

func newCheckpointSHA256(partSize int64, totalParts int) *checkpointSHA256 {
	if totalParts < 1 {
		totalParts = 1
	}
	return &checkpointSHA256{
		Hash:     sha256.New(),
		partSize: partSize,
		contexts: make([][]uint32, totalParts),
	}
}

func (s *checkpointSHA256) Write(p []byte) (int, error) {
	written := 0
	checkpoints := s.partSize > 0 && s.partSize%64 == 0
	ps := uint64(s.partSize)
	for len(p) > 0 {
		chunk := p
		if checkpoints {
			rem := s.partSize - int64(s.processed%ps)
			if int64(len(chunk)) > rem {
				chunk = chunk[:rem]
			}
		}
		n, err := s.Hash.Write(chunk)
		s.processed += uint64(n)
		written += n
		p = p[n:]
		if err != nil {
			return written, err
		}
		if checkpoints && s.processed%ps == 0 {
			s.snapshotCheckpoint()
		}
	}
	return written, nil
}

func (s *checkpointSHA256) snapshotCheckpoint() {
	ps := uint64(s.partSize)
	if ps == 0 || s.processed == 0 || s.processed%ps != 0 {
		return
	}
	index := int(s.processed / ps)
	if index <= 0 || index >= len(s.contexts) {
		return
	}
	m, ok := s.Hash.(encoding.BinaryMarshaler)
	if !ok {
		return
	}
	buf, err := m.MarshalBinary()
	if err != nil || len(buf) < 4+32 {
		return
	}
	state := make([]uint32, 8)
	for i := 0; i < 8; i++ {
		state[i] = binary.BigEndian.Uint32(buf[4+i*4:])
	}
	s.contexts[index] = state
}

func (s *checkpointSHA256) hasAllContexts() bool {
	for i := 1; i < len(s.contexts); i++ {
		if len(s.contexts[i]) != 8 {
			return false
		}
	}
	return true
}

func (s *checkpointSHA256) Digest() [32]byte {
	var out [32]byte
	copy(out[:], s.Sum(nil))
	return out
}

func (s *checkpointSHA256) Hex() string {
	return hex.EncodeToString(s.Sum(nil))
}

// ---------------------------------------------------------------------------
// Source reader and progress
// ---------------------------------------------------------------------------

type personalUploadSource struct {
	file      model.File
	rangeRead func(start, length int64) (io.ReadCloser, error)
	origSize  int64
	trailer   []byte
	size      int64
}

type multiReadCloser struct {
	io.Reader
	closers []io.Closer
}

func (m *multiReadCloser) Close() error {
	var err error
	for _, c := range m.closers {
		if c != nil {
			if e := c.Close(); e != nil && err == nil {
				err = e
			}
		}
	}
	return err
}

// Reader returns a reader for [start, start+length) over original content + optional trailing bytes.
// rangeRead 非空时按需从远端 Range 读取原始内容，不落盘缓存整个文件；否则从已缓存的 file 读取。
func (s *personalUploadSource) Reader(start, length int64) io.Reader {
	if length <= 0 || start >= s.size {
		return bytes.NewReader(nil)
	}
	if start < 0 {
		start = 0
	}
	end := start + length
	if end > s.size {
		end = s.size
	}
	readers := make([]io.Reader, 0, 2)
	closers := make([]io.Closer, 0, 1)
	pos := start
	if pos < s.origSize && pos < end {
		n := min(end, s.origSize) - pos
		if s.rangeRead != nil {
			// 远端按需读取：每个分片/每次重试单独发 Range 请求，读完后由 http body 关闭
			rc, err := s.rangeRead(pos, n)
			if err != nil {
				readers = append(readers, &readerError{err: err})
			} else {
				readers = append(readers, io.LimitReader(rc, n))
				closers = append(closers, rc)
			}
		} else {
			readers = append(readers, io.NewSectionReader(s.file, pos, n))
		}
		pos += n
	}
	if pos < end && len(s.trailer) > 0 {
		off := pos - s.origSize
		if off < 0 {
			off = 0
		}
		if off < int64(len(s.trailer)) {
			n := min(end-pos, int64(len(s.trailer))-off)
			readers = append(readers, bytes.NewReader(s.trailer[off:off+n]))
		}
	}
	if len(readers) == 0 {
		return bytes.NewReader(nil)
	}
	var r io.Reader
	if len(readers) == 1 {
		r = readers[0]
	} else {
		r = io.MultiReader(readers...)
	}
	if len(closers) > 0 {
		return &multiReadCloser{Reader: r, closers: closers}
	}
	return r
}

type readerError struct {
	err error
}

func (r *readerError) Read([]byte) (int, error) { return 0, r.err }

type uploadProgressTracker struct {
	mu    sync.Mutex
	total int64
	done  int64
	up    driver.UpdateProgress
}

func newUploadProgressTracker(total int64, up driver.UpdateProgress) *uploadProgressTracker {
	return &uploadProgressTracker{total: total, up: up}
}

func (p *uploadProgressTracker) Add(n int64) {
	if p == nil || p.up == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.done += n
	if p.done < 0 {
		p.done = 0
	}
	if p.done > p.total {
		p.done = p.total
	}
	pct := 100.0
	if p.total > 0 {
		pct = float64(p.done) / float64(p.total) * 100
	}
	p.up(pct)
}

func (p *uploadProgressTracker) Reset() {
	if p == nil || p.up == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.done = 0
	p.up(0)
}

func (p *uploadProgressTracker) Complete() {
	if p == nil || p.up == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.done = p.total
	p.up(100)
}

type uploadCountingReader struct {
	r        io.Reader
	progress *uploadProgressTracker
	count    int64
	total    int64
	onSent   func()
	sent     bool
}

func (c *uploadCountingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	if n > 0 {
		c.count += int64(n)
		c.progress.Add(int64(n))
		if !c.sent && c.total > 0 && c.count >= c.total {
			c.sent = true
			if c.onSent != nil {
				c.onSent()
			}
		}
	}
	return n, err
}

func (c *uploadCountingReader) rollback() {
	if c.count > 0 {
		c.progress.Add(-c.count)
		c.count = 0
	}
}

// ---------------------------------------------------------------------------
// Upload options / naming
// ---------------------------------------------------------------------------

type personalUploadOptions struct {
	targetName string
	uploadName string
	disguise   bool
	trailer    []byte
}

func (d *Yun139) personalUploadOptions(origName string) personalUploadOptions {
	targetName := origName
	var trailer []byte
	suffix := ""
	if !isCASName(origName) {
		code := strings.TrimSpace(d.AntiHashCode)
		suffix = strings.TrimSpace(d.AntiHashSuffix)
		if code != "" {
			trailer = []byte(code)
		}
	}
	if suffix != "" && !strings.HasSuffix(targetName, suffix) {
		targetName += suffix
	}
	disguise := d.DisguiseUpload && !isCASName(origName)
	uploadName := targetName
	if disguise {
		uploadName = targetName + ".jpg"
	}
	return personalUploadOptions{
		targetName: targetName,
		uploadName: uploadName,
		disguise:   disguise,
		trailer:    trailer,
	}
}

// personalUploadOptionsFor 在个人配置基础上叠加“洗码并重传”上下文参数。
// 洗码重传默认追加 AntiHash 码，并可按需追加文件名后缀；.cas 元数据文件不参与洗码。
func (d *Yun139) personalUploadOptionsFor(ctx context.Context, origName string) personalUploadOptions {
	opts := d.personalUploadOptions(origName)
	w, ok := harmony.Wash(ctx)
	if !ok || isCASName(origName) {
		return opts
	}
	code := strings.TrimSpace(w.Code)
	if code == "" {
		code = "AntiHash"
	}
	suffix := strings.TrimSpace(w.Suffix)
	targetName := origName
	if suffix != "" && !strings.HasSuffix(targetName, suffix) {
		targetName += suffix
	}
	disguise := d.DisguiseUpload && !isCASName(origName)
	uploadName := targetName
	if disguise {
		uploadName = targetName + ".jpg"
	}
	return personalUploadOptions{
		targetName: targetName,
		uploadName: uploadName,
		disguise:   disguise,
		trailer:    []byte(code),
	}
}

// ---------------------------------------------------------------------------
// Upload API helpers
// ---------------------------------------------------------------------------

func makePersonalPartRange(size, partSize int64, firstNumber, lastNumber int, contexts [][]uint32, includeCtx bool) []PartInfo {
	if firstNumber < 1 {
		firstNumber = 1
	}
	partInfos := make([]PartInfo, 0, max(0, lastNumber-firstNumber+1))
	for pn := firstNumber; pn <= lastNumber; pn++ {
		index := pn - 1
		start := int64(index) * partSize
		remain := size - start
		if remain < 0 {
			remain = 0
		}
		byteSize := min(partSize, remain)
		ctx := ParallelHashCtx{PartOffset: start}
		if includeCtx && index > 0 && index < len(contexts) && len(contexts[index]) == 8 {
			ctx.H = contexts[index]
		}
		partInfos = append(partInfos, PartInfo{
			PartNumber:      int64(pn),
			PartSize:        byteSize,
			ParallelHashCtx: ctx,
		})
	}
	return partInfos
}

func (r *PersonalUploadResp) uploadID() string {
	if r == nil {
		return ""
	}
	if r.Data.UploadId != "" {
		return r.Data.UploadId
	}
	return r.Data.UploadID
}

func personalCreateUsable(resp *PersonalUploadResp) bool {
	if resp == nil {
		return false
	}
	if resp.Data.Exist || resp.Data.RapidUpload {
		return true
	}
	return resp.uploadID() != "" && len(resp.Data.PartInfos) > 0
}

func uploadContentTypeOrder(disguise bool) []string {
	if disguise {
		return []string{uploadCTypeJpeg, uploadCTypeOctStream, uploadCTypeOctetStream}
	}
	return []string{uploadCTypeOctStream, uploadCTypeOctetStream, uploadCTypeJpeg}
}

type personalCreateResult struct {
	resp     *PersonalUploadResp
	ctype    string
	parallel bool
}

func (d *Yun139) createPersonalUploadTask(
	ctx context.Context,
	dstDir model.Obj,
	name string,
	size int64,
	fullHash string,
	disguise bool,
	wantParallel bool,
	forceSerial bool,
	partSize int64,
	totalParts int,
	contexts [][]uint32,
) (*personalCreateResult, error) {
	parallelModes := []bool{false}
	if wantParallel && !forceSerial {
		parallelModes = []bool{true, false}
	}
	ctypes := uploadContentTypeOrder(disguise)
	var lastErr error
	lastPage := min(uploadPartPageSize, totalParts)
	for _, parallel := range parallelModes {
		for _, ctype := range ctypes {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			data := base.Json{
				"parentFileId":         dstDir.GetID(),
				"name":                 name,
				"type":                 "file",
				"size":                 size,
				"fileRenameMode":       "auto_rename",
				"contentHash":          fullHash,
				"contentHashAlgorithm": "SHA256",
				"parallelUpload":       parallel,
				"partInfos":            makePersonalPartRange(size, partSize, 1, lastPage, contexts, parallel),
				"contentType":          ctype,
			}
			if parallel {
				data["fileRenameMode"] = "force_rename"
				data["contentHash"] = strings.ToUpper(fullHash)
			}
			var resp PersonalUploadResp
			_, err := d.personalPostCtx(ctx, "/file/create", data, &resp)
			if err == nil && personalCreateUsable(&resp) {
				return &personalCreateResult{resp: &resp, ctype: ctype, parallel: parallel}, nil
			}
			if err == nil {
				err = errors.New("create upload response missing uploadId/partInfos")
			}
			lastErr = err
			if !sleepWithContext(ctx, 200*time.Millisecond) {
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
			}
		}
	}
	if lastErr == nil {
		lastErr = errors.New("create upload task failed")
	}
	return nil, lastErr
}

func normalizePersonalPart(item PersonalPartInfo, fallback int, totalParts int) (int, bool) {
	pn := item.PartNumber
	if pn == 0 {
		pn = fallback
	}
	if pn < 1 || pn > totalParts {
		return 0, false
	}
	return pn, true
}

func (d *Yun139) collectPersonalUploadURLs(
	ctx context.Context,
	fileID string,
	uploadID string,
	initial []PersonalPartInfo,
	parallel bool,
	size int64,
	partSize int64,
	totalParts int,
	contexts [][]uint32,
) ([]string, error) {
	urls := make([]string, totalParts)
	present := 0
	store := func(item PersonalPartInfo, fallback int) {
		pn, ok := normalizePersonalPart(item, fallback, totalParts)
		if !ok || strings.TrimSpace(item.UploadUrl) == "" {
			return
		}
		if urls[pn-1] == "" {
			present++
		}
		urls[pn-1] = item.UploadUrl
	}
	for idx, item := range initial {
		store(item, idx+1)
	}

	for present < totalParts {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		firstMissing := 1
		for firstMissing <= totalParts && urls[firstMissing-1] != "" {
			firstMissing++
		}
		if firstMissing > totalParts {
			break
		}
		last := min(totalParts, firstMissing+uploadPartPageSize-1)
		data := base.Json{
			"fileId":    fileID,
			"uploadId":  uploadID,
			"partInfos": makePersonalPartRange(size, partSize, firstMissing, last, contexts, parallel),
			"commonAccountInfo": base.Json{
				"account":     d.getAccount(),
				"accountType": 1,
			},
		}
		if parallel {
			data["parallelUpload"] = true
		}
		var resp PersonalUploadUrlResp
		if _, err := d.personalPostCtx(ctx, "/file/getUploadUrl", data, &resp); err != nil {
			return nil, err
		}
		if len(resp.Data.PartInfos) == 0 {
			return nil, errors.New("获取更多分片URL返回空")
		}
		added := 0
		before := present
		for idx, item := range resp.Data.PartInfos {
			store(item, firstMissing+idx)
		}
		added = present - before
		if added == 0 {
			return nil, fmt.Errorf("获取更多分片URL未返回新分片（请求从第%d片开始）", firstMissing)
		}
	}
	for pn := 1; pn <= totalParts; pn++ {
		if urls[pn-1] == "" {
			return nil, fmt.Errorf("分片URL编号不完整：缺少第%d片（共%d片）", pn, totalParts)
		}
	}
	return urls, nil
}

func (d *Yun139) completePersonalUpload(ctx context.Context, fileID, uploadID, fullHash string) error {
	data := base.Json{
		"contentHash":          fullHash,
		"contentHashAlgorithm": "SHA256",
		"fileId":               fileID,
		"uploadId":             uploadID,
	}
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		_, err := d.personalPostCtx(ctx, "/file/complete", data, nil)
		if err == nil {
			return nil
		}
		lastErr = err
		if attempt < 2 && !sleepWithContext(ctx, time.Duration(1+attempt)*time.Second) {
			return ctx.Err()
		}
	}
	return lastErr
}

func (d *Yun139) renamePersonalFileByID(ctx context.Context, fileID, newName string) error {
	data := base.Json{
		"fileId":      fileID,
		"name":        newName,
		"description": "",
	}
	_, err := d.personalPostCtx(ctx, "/file/update", data, nil)
	return err
}

// finalizePersonalUploadName settles conflict with an existing target name and renames
// the uploaded object (e.g. disguise .jpg upload) to targetName.
func (d *Yun139) finalizePersonalUploadName(
	ctx context.Context,
	dstDir model.Obj,
	resp *PersonalUploadResp,
	fileID string,
	actualName string,
	targetName string,
	disguise bool,
) error {
	if actualName == "" {
		actualName = targetName
	}
	if actualName == targetName {
		if resp != nil && resp.Data.FileName == "" {
			resp.Data.FileName = targetName
		}
		return nil
	}
	if !sleepWithContext(ctx, 300*time.Millisecond) {
		return ctx.Err()
	}
	files, err := d.List(ctx, dstDir, model.ListArgs{Refresh: true})
	if err != nil {
		log.Warnf("[139] list target dir before rename failed: %v", err)
	} else {
		for _, file := range files {
			if file.GetID() == fileID {
				continue
			}
			if file.GetName() == targetName {
				renamed := targetName + random.String(4)
				if err := d.Rename(ctx, file, renamed); err != nil {
					return err
				}
				if err := d.Remove(ctx, file); err != nil {
					return err
				}
				break
			}
		}
	}
	attempts := 4
	if disguise {
		attempts = 8
	}
	var renameErr error
	for attempt := 0; attempt < attempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := d.renamePersonalFileByID(ctx, fileID, targetName)
		if err == nil {
			if resp != nil {
				resp.Data.FileName = targetName
			}
			return nil
		}
		renameErr = err
		if attempt < attempts-1 {
			wait := time.Duration(500+attempt*400) * time.Millisecond
			if !sleepWithContext(ctx, wait) {
				return ctx.Err()
			}
		}
	}
	if disguise {
		log.Warnf("[139] 伪装上传改回原名失败，云端仍为 %q (fileId=%s, target=%q): %v", actualName, fileID, targetName, renameErr)
		if resp != nil {
			resp.Data.FileName = actualName
		}
		return nil
	}
	return fmt.Errorf("rename uploaded file %q to %q failed: %w", actualName, targetName, renameErr)
}

// ---------------------------------------------------------------------------
// Concurrent part uploader
// ---------------------------------------------------------------------------

type personalPartOrderError struct {
	msg string
}

func (e *personalPartOrderError) Error() string {
	return e.msg
}

func isPartOrderText(text string) bool {
	s := strings.ToLower(text)
	s = strings.NewReplacer("_", "", "-", "", " ", "").Replace(s)
	for _, key := range []string{
		"invalidpartorder", "previousparthashcontext", "parthashcontext",
		"invalidpartnumber", "partorder",
	} {
		if strings.Contains(s, key) {
			return true
		}
	}
	return false
}

func isRetryableUploadStatus(status int) bool {
	return status == 408 || status == 409 || status == 425 || status == 429 || (status >= 500 && status < 600)
}

func containsAnyFold(text string, keywords ...string) bool {
	for _, k := range keywords {
		if strings.Contains(text, k) {
			return true
		}
	}
	return false
}

type personalPartUploader struct {
	d            *Yun139
	ctx          context.Context
	source       *personalUploadSource
	urls         []string
	totalParts   int
	partSize     int64
	partCType    string
	progress     *uploadProgressTracker
	gate         *uploadConnGate
	hedgeAllowed func() bool
}

type personalPartResult struct {
	index int
	err   error
}

type personalPartFailure struct {
	index int
	err   error
}

func (u *personalPartUploader) uploadPart(index int) error {
	if index < 0 || index >= u.totalParts || index >= len(u.urls) {
		return fmt.Errorf("invalid part index %d", index)
	}
	partNumber := index + 1
	url := u.urls[index]
	if strings.TrimSpace(url) == "" {
		return fmt.Errorf("分片 #%d 缺少 uploadUrl", partNumber)
	}
	start := int64(index) * u.partSize
	length := min(u.partSize, u.source.size-start)
	if length < 0 {
		length = 0
	}
	err := u.d.putPersonalPart(
		u.ctx, url, u.source, start, length,
		partNumber, u.totalParts, u.partCType, u.progress, u.gate, u.hedgeAllowed,
	)
	if err != nil {
		if _, ok := err.(*personalPartOrderError); ok || isPartOrderText(err.Error()) {
			return &personalPartOrderError{msg: fmt.Sprintf("#%d: %v", partNumber, err)}
		}
		return fmt.Errorf("#%d: %w", partNumber, err)
	}
	return nil
}

func (u *personalPartUploader) run(useParallel bool, workers int) error {
	u.hedgeAllowed = nil
	if !useParallel || workers <= 1 || u.totalParts <= 1 {
		for i := 0; i < u.totalParts; i++ {
			if err := u.ctx.Err(); err != nil {
				return err
			}
			if err := u.uploadPart(i); err != nil {
				if u.ctx.Err() != nil {
					return u.ctx.Err()
				}
				return err
			}
		}
		return nil
	}

	if workers > u.totalParts {
		workers = u.totalParts
	}
	if workers < 1 {
		workers = 1
	}
	jobs := make(chan int)
	results := make(chan personalPartResult, workers)
	for w := 0; w < workers; w++ {
		go func() {
			for idx := range jobs {
				results <- personalPartResult{index: idx, err: u.uploadPart(idx)}
			}
		}()
	}
	defer close(jobs)

	next := 0
	inflight := 0
	var completed atomic.Int64
	stopScheduling := false
	failures := make([]personalPartFailure, 0, 2)
	u.hedgeAllowed = func() bool {
		return u.totalParts-int(completed.Load()) == 1
	}
	desired := func() int {
		baseWorkers := workers
		if u.totalParts-int(completed.Load()) <= uploadTailNearParts && baseWorkers > uploadTailConcurrency {
			baseWorkers = uploadTailConcurrency
		}
		if baseWorkers < 1 {
			baseWorkers = 1
		}
		return baseWorkers
	}

	for {
		for !stopScheduling && next < u.totalParts && inflight < desired() {
			select {
			case jobs <- next:
				next++
				inflight++
			case <-u.ctx.Done():
				stopScheduling = true
			}
		}
		if inflight == 0 {
			break
		}
		res := <-results
		inflight--
		if res.err != nil {
			failures = append(failures, personalPartFailure{index: res.index, err: res.err})
			stopScheduling = true
		} else {
			completed.Add(1)
		}
	}
	if u.ctx.Err() != nil {
		return u.ctx.Err()
	}
	if len(failures) > 0 {
		if u.ctx.Err() != nil {
			return u.ctx.Err()
		}
		sort.Slice(failures, func(i, j int) bool { return failures[i].index < failures[j].index })
		partOrder := false
		details := make([]string, 0, min(3, len(failures)))
		for i, failure := range failures {
			partOrder = partOrder || isPartOrderText(failure.err.Error())
			if i < 3 {
				details = append(details, fmt.Sprintf("[#%d: %v]", failure.index+1, failure.err))
			}
		}
		msg := fmt.Sprintf("有 %d 个分片上传失败（%s）", len(failures), strings.Join(details, "; "))
		if partOrder {
			return &personalPartOrderError{msg: msg}
		}
		return errors.New(msg)
	}
	return nil
}

type uploadHeaderMode struct {
	setCT bool
	ct    string
}

type partPutAttemptOutcome struct {
	status int
	body   string
	err    error
}

func (o partPutAttemptOutcome) success() bool {
	return o.err == nil && o.status >= 200 && o.status < 300
}

func (d *Yun139) performPartPutRequest(
	ctx context.Context,
	client *http.Client,
	url string,
	reader io.Reader,
	length int64,
	ctype string,
	setCT bool,
	closeAfter bool,
) partPutAttemptOutcome {
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, url, reader)
	if err != nil {
		return partPutAttemptOutcome{err: err}
	}
	req.ContentLength = length
	req.Header.Set("Origin", "https://yun.139.com")
	req.Header.Set("Referer", "https://yun.139.com/")
	if setCT {
		req.Header.Set("Content-Type", ctype)
	}
	if closeAfter {
		req.Close = true
		req.Header.Set("Connection", "close")
	}
	res, err := client.Do(req)
	if err != nil {
		return partPutAttemptOutcome{err: err}
	}
	body, _ := io.ReadAll(io.LimitReader(res.Body, 8<<10))
	res.Body.Close()
	bodyText := strings.TrimSpace(string(body))
	if len(bodyText) > 240 {
		bodyText = bodyText[:240]
	}
	return partPutAttemptOutcome{status: res.StatusCode, body: bodyText}
}

// doPersonalPartAttempt performs one PUT attempt, optionally hedging a slow tail part.
// It owns progress accounting: failed attempts roll back the bytes they counted.
func (d *Yun139) doPersonalPartAttempt(
	ctx context.Context,
	client *http.Client,
	url string,
	source *personalUploadSource,
	start, length int64,
	ctype string,
	setCT bool,
	closeAfter bool,
	progress *uploadProgressTracker,
	gate *uploadConnGate,
	hedgeAllowed func() bool,
) partPutAttemptOutcome {
	if hedgeAllowed == nil || length <= 0 {
		counting := &uploadCountingReader{
			r:        driver.NewLimitedUploadStream(ctx, source.Reader(start, length)),
			progress: progress,
		}
		outcome := d.performPartPutRequest(ctx, client, url, counting, length, ctype, setCT, closeAfter)
		if !outcome.success() {
			counting.rollback()
		}
		return outcome
	}

	primaryCtx, cancelPrimary := context.WithCancel(ctx)
	defer cancelPrimary()
	hedgeCtx, cancelHedge := context.WithCancel(ctx)
	defer cancelHedge()

	var hedgeRunning atomic.Bool
	sentCh := make(chan struct{})
	var sentOnce sync.Once
	primaryCounting := &uploadCountingReader{
		r:        driver.NewLimitedUploadStream(primaryCtx, source.Reader(start, length)),
		progress: progress,
		total:    length,
		onSent: func() {
			sentOnce.Do(func() { close(sentCh) })
		},
	}
	primaryCh := make(chan partPutAttemptOutcome, 1)
	hedgeCh := make(chan partPutAttemptOutcome, 1)

	go func() {
		primaryCh <- d.performPartPutRequest(primaryCtx, client, url, primaryCounting, length, ctype, setCT, closeAfter)
	}()

	var (
		sent         bool
		sentAt       time.Time
		hedgeStarted bool
		primaryDone  bool
		hedgeDone    bool
		primaryOut   partPutAttemptOutcome
		hedgeOut     partPutAttemptOutcome
		ticker       *time.Ticker
		tickCh       <-chan time.Time
	)
	defer func() {
		if ticker != nil {
			ticker.Stop()
		}
	}()

	for {
		if primaryDone && (!hedgeStarted || hedgeDone) {
			if primaryOut.success() {
				return primaryOut
			}
			if hedgeDone && hedgeOut.success() {
				return hedgeOut
			}
			primaryCounting.rollback()
			return primaryOut
		}
		select {
		case <-ctx.Done():
			cancelPrimary()
			cancelHedge()
			primaryCounting.rollback()
			return partPutAttemptOutcome{err: ctx.Err()}
		case <-sentCh:
			sentCh = nil
			sent = true
			sentAt = time.Now()
			ticker = time.NewTicker(100 * time.Millisecond)
			tickCh = ticker.C
		case <-tickCh:
			if !hedgeStarted && sent && time.Since(sentAt) >= uploadTailHedgeAfter && hedgeAllowed() {
				hedgeStarted = true
				if ticker != nil {
					ticker.Stop()
					tickCh = nil
				}
				go func() {
					if gate != nil {
						if err := gate.acquire(hedgeCtx); err != nil {
							hedgeCh <- partPutAttemptOutcome{err: err}
							return
						}
						defer gate.release()
					}
					if hedgeCtx.Err() != nil {
						hedgeCh <- partPutAttemptOutcome{err: hedgeCtx.Err()}
						return
					}
					hedgeRunning.Store(true)
					hedgeCounting := &uploadCountingReader{
						r: driver.NewLimitedUploadStream(hedgeCtx, source.Reader(start, length)),
					}
					hedgeCh <- d.performPartPutRequest(hedgeCtx, client, url, hedgeCounting, length, ctype, setCT, closeAfter)
				}()
			}
		case out := <-primaryCh:
			primaryCh = nil
			primaryDone = true
			primaryOut = out
			if out.success() {
				cancelHedge()
				return out
			}
			if !hedgeStarted {
				primaryCounting.rollback()
				return out
			}
			if !hedgeRunning.Load() {
				// Hedge is still waiting for a connection slot (or never started sending):
				// cancel it so a full connection gate cannot block the primary failure path.
				cancelHedge()
				primaryCounting.rollback()
				return out
			}
		case out := <-hedgeCh:
			hedgeCh = nil
			hedgeDone = true
			hedgeOut = out
			if out.success() {
				cancelPrimary()
				// Primary body was fully sent before hedge started; keep its progress.
				return out
			}
			if primaryDone {
				primaryCounting.rollback()
				return primaryOut
			}
		}
	}
}

func (d *Yun139) putPersonalPart(
	ctx context.Context,
	url string,
	source *personalUploadSource,
	start, length int64,
	partNumber, totalParts int,
	partCType string,
	progress *uploadProgressTracker,
	gate *uploadConnGate,
	hedgeAllowed func() bool,
) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if gate != nil {
		if err := gate.acquire(ctx); err != nil {
			return err
		}
		defer gate.release()
	}

	ctype := strings.TrimSpace(partCType)
	if ctype == "" {
		ctype = uploadCTypeOctStream
	}
	modes := make([]uploadHeaderMode, 0, 2)
	if ctype == uploadCTypeJpeg {
		modes = append(modes, uploadHeaderMode{setCT: true, ct: ctype})
	} else {
		modes = append(modes, uploadHeaderMode{setCT: false})
		modes = append(modes, uploadHeaderMode{setCT: true, ct: ctype})
	}
	closeAfter := partNumber > totalParts-uploadTailNearParts
	client := d.uploadHTTPClient(uploadPartReadTimeout(length))

	var lastErr error
	lastStatus := 0
	permanent := false
	tries := uploadPartTries
	for attempt := 0; attempt < tries; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		lastStatus = 0
		for modeIdx, mode := range modes {
			if err := ctx.Err(); err != nil {
				return err
			}
			outcome := d.doPersonalPartAttempt(
				ctx, client, url, source, start, length, mode.ct, mode.setCT,
				closeAfter, progress, gate, hedgeAllowed,
			)
			if outcome.success() {
				return nil
			}
			if outcome.err != nil {
				lastErr = outcome.err
				break
			}
			lastStatus = outcome.status
			bodyText := outcome.body
			lastErr = fmt.Errorf("HTTP %d %s", outcome.status, bodyText)
			if isPartOrderText(bodyText) {
				permanent = true
				break
			}
			low := strings.ToLower(bodyText)
			signatureCTError := ctype != uploadCTypeJpeg && modeIdx == 0 &&
				(outcome.status == 400 || outcome.status == 403) &&
				containsAnyFold(low, "signature", "accessdenied", "invalidargument", "content-type", "contenttype")
			if signatureCTError {
				continue
			}
			if !isRetryableUploadStatus(outcome.status) {
				permanent = true
			}
			break
		}
		if permanent {
			break
		}
		if attempt < tries-1 {
			baseDelay := math.Min(4.0, 0.5*math.Pow(2, float64(attempt)))
			delay := time.Duration((baseDelay + rand.Float64()*0.3) * float64(time.Second))
			if !sleepWithContext(ctx, delay) {
				return ctx.Err()
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if lastErr == nil {
		if lastStatus != 0 {
			lastErr = fmt.Errorf("HTTP %d", lastStatus)
		} else {
			lastErr = errors.New("分片请求未返回")
		}
	}
	hint := ""
	if strings.Contains(lastErr.Error(), "10053") {
		hint = "（连接被中止，请降低分片并发或连接数）"
	} else if isPartOrderText(lastErr.Error()) {
		hint = "（服务端不接受并行分片，将转串行重试）"
	}
	log.Warnf("[139] 分片上传失败 offset=%d size=%d: %v%s", start, length, lastErr, hint)
	if isPartOrderText(lastErr.Error()) {
		return &personalPartOrderError{msg: lastErr.Error()}
	}
	return lastErr
}

// ---------------------------------------------------------------------------
// 和谐检测辅助
// ---------------------------------------------------------------------------

func (d *Yun139) auditResultForID(id string) int {
	v, ok := personalAuditMap.Load(personalAuditKey{d: d, id: id})
	if !ok {
		return 0
	}
	audit, _ := v.(int)
	return audit
}

// trashPersonalFileByID 将指定 139 文件移入回收站。
func (d *Yun139) trashPersonalFileByID(ctx context.Context, fileID string) error {
	if strings.TrimSpace(fileID) == "" {
		return errors.New("empty file id")
	}
	_, err := d.personalPostCtx(ctx, "/recyclebin/batchTrash", base.Json{"fileIds": []string{fileID}}, nil)
	return err
}

// deleteExistingTargetForWash 洗码重传前删除目标目录内同名旧文件,
// 避免 139 /file/create 因同名返回 exist 而不真正上传洗码后的内容。
func (d *Yun139) deleteExistingTargetForWash(ctx context.Context, dstDir model.Obj, names ...string) {
	if dstDir == nil || dstDir.GetID() == "" {
		return
	}
	items, err := d.personalGetFiles(dstDir.GetID())
	if err != nil {
		log.Warnf("[139] 洗码重传：列出目标目录失败，跳过删除同名旧文件: %v", err)
		return
	}
	for _, obj := range items {
		if obj.IsDir() {
			continue
		}
		for _, name := range names {
			if name == "" || !strings.EqualFold(obj.GetName(), name) {
				continue
			}
			if err := d.trashPersonalFileByID(ctx, obj.GetID()); err != nil {
				log.Warnf("[139] 洗码重传：删除同名旧文件 %q(id=%s) 失败: %v", obj.GetName(), obj.GetID(), err)
			} else {
				log.Infof("[139] 洗码重传：已移除同名旧文件 %q(id=%s)", obj.GetName(), obj.GetID())
			}
			break
		}
	}
}

// findHarmonizedTarget 在目标目录中查找同名且 auditResult==3 的文件。
func (d *Yun139) findHarmonizedTarget(dstDir model.Obj, names ...string) (found bool, fileID, sha string, size int64) {
	if dstDir == nil || dstDir.GetID() == "" {
		return
	}
	items, err := d.personalGetFiles(dstDir.GetID())
	if err != nil {
		log.Debugf("[139] harmony pre-check list failed: %v", err)
		return
	}
	for _, obj := range items {
		if obj.IsDir() {
			continue
		}
		if d.auditResultForID(obj.GetID()) != harmony.AuditResultHarmonized {
			continue
		}
		for _, name := range names {
			if name != "" && strings.EqualFold(obj.GetName(), name) {
				return true, obj.GetID(), obj.GetHash().GetHash(utils.SHA256), obj.GetSize()
			}
		}
	}
	return
}

// hashSeekableRange 通过 Range 读取计算 SHA256 与分片检查点。
// 适配官方最新版 stream API：用 RangeRead 顺序读取替代旧 fork 的并发预取
// （DirectRangeOptions/ReadRangeDirectSequential 在新版已移除），功能一致。
func (d *Yun139) hashSeekableRange(ctx context.Context, ss *streampkg.SeekableStream, size int64, hasher io.Writer, up driver.UpdateProgress) error {
	if size <= 0 {
		return nil
	}
	blockSize := int64(8 * utils.MB)
	lastProgress := int64(-1)
	var off int64
	for off < size {
		length := blockSize
		if remain := size - off; remain < length {
			length = remain
		}
		r, err := ss.RangeRead(http_range.Range{Start: off, Length: length})
		if err != nil {
			return err
		}
		data, err := io.ReadAll(r)
		if closer, ok := r.(io.Closer); ok {
			_ = closer.Close()
		}
		if err != nil {
			return err
		}
		if _, err := hasher.Write(data); err != nil {
			return err
		}
		if up != nil {
			done := off + int64(len(data))
			pct := int64(100)
			if size > 0 {
				pct = done * 100 / size
			}
			if pct != lastProgress {
				lastProgress = pct
				up(float64(pct))
			}
		}
		off += int64(len(data))
		if len(data) == 0 {
			break
		}
	}
	return nil
}

// ---------------------------------------------------------------------------
// personalPut entry
// ---------------------------------------------------------------------------

func (d *Yun139) personalPutUpload(ctx context.Context, dstDir model.Obj, stream model.FileStreamer, up driver.UpdateProgress) (model.Obj, string, error) {
	if up == nil {
		up = func(float64) {}
	}
	origName := stream.GetName()
	opts := d.personalUploadOptionsFor(ctx, origName)
	partSize := d.getUploadPartSize()
	if partSize <= 0 {
		partSize = defaultUploadPartSize
	}
	_, isWash := harmony.Wash(ctx)
	skipCheck := !isWash && harmony.SkipEnabled() && !isCASName(origName)

	if isWash && !isCASName(origName) {
		// 洗码重传：先删除目标目录同名旧文件（通常是已和谐的旧版本），确保真正上传新内容
		d.deleteExistingTargetForWash(ctx, dstDir, opts.targetName, opts.uploadName)
	}

	// 上传前先看目标目录同名文件是否已和谐：命中则直接跳过，避免把整个源文件再读一遍。
	if skipCheck {
		if found, fileID, sha, size := d.findHarmonizedTarget(dstDir, origName, opts.targetName); found {
			reason := "目标同名文件已和谐"
			harmony.RecordSkipWithContext(ctx, origName, sha, fileID, size, reason)
			return nil, "", harmony.NewSkipError(reason)
		}
	}

	origSize := stream.GetSize()
	var cached model.File
	var hasher *checkpointSHA256
	var totalParts int
	effectiveSize := origSize + int64(len(opts.trailer))
	rangeSS, isRange := stream.(*streampkg.SeekableStream)
	if !isRange || rangeSS == nil || rangeSS.GetFile() != nil || origSize < 0 {
		isRange = false
	}
	var rangeRead func(start, length int64) (io.ReadCloser, error)
	if isRange {
		// 适配官方 stream API：RangeReadDirect → RangeRead（返回 io.Reader，包装成 ReadCloser）
		rangeRead = func(start, length int64) (io.ReadCloser, error) {
			r, err := rangeSS.RangeRead(http_range.Range{Start: start, Length: length})
			if err != nil {
				return nil, err
			}
			if rc, ok := r.(io.ReadCloser); ok {
				return rc, nil
			}
			return io.NopCloser(r), nil
		}
	}

	var origHash string
	if origSize < 0 {
		f, err := stream.CacheFullAndWriter(&up, nil)
		if err != nil {
			return nil, "", err
		}
		cached = f
		origSize = stream.GetSize()
		if origSize < 0 {
			if seeker, ok := cached.(io.Seeker); ok {
				if end, seekErr := seeker.Seek(0, io.SeekEnd); seekErr == nil {
					origSize = end
					_, _ = seeker.Seek(0, io.SeekStart)
				}
			}
		}
		if origSize < 0 {
			return nil, "", errors.New("unknown stream size")
		}
		effectiveSize = origSize + int64(len(opts.trailer))
		totalParts = int((effectiveSize + partSize - 1) / partSize)
		if totalParts < 1 {
			totalParts = 1
		}
		hasher = newCheckpointSHA256(partSize, totalParts)
		hashUp := model.UpdateProgressWithRange(up, 0, 50)
		var hashReader io.Reader = io.NewSectionReader(cached, 0, origSize)
		if origSize > 0 {
			hashReader = io.TeeReader(hashReader, driver.NewProgress(origSize, hashUp))
		}
		if _, err := io.Copy(hasher, hashReader); err != nil {
			return nil, "", err
		}
		up = model.UpdateProgressWithRange(up, 50, 100)
		origHash = hasher.Hex()
	} else {
		totalParts = int((effectiveSize + partSize - 1) / partSize)
		if totalParts < 1 {
			totalParts = 1
		}
		hasher = newCheckpointSHA256(partSize, totalParts)
		if isRange {
			// 远端可 Range 流：顺序 Range 读取计算哈希，不调用 CacheFullAndWriter，避免整文件落盘/占用大内存
			hashUp := model.UpdateProgressWithRange(up, 0, 50)
			if err := d.hashSeekableRange(ctx, rangeSS, origSize, hasher, hashUp); err != nil {
				return nil, "", err
			}
			up = model.UpdateProgressWithRange(up, 50, 100)
			origHash = hasher.Hex()
		} else {
			f, err := stream.CacheFullAndWriter(&up, hasher)
			if err != nil {
				return nil, "", err
			}
			cached = f
			origHash = hasher.Hex()
		}
	}
	if len(opts.trailer) > 0 {
		if _, err := hasher.Write(opts.trailer); err != nil {
			return nil, "", err
		}
	}
	fullHash := hasher.Hex()

	// 哈希已知后再按已知和谐记录（SHA256 优先，其次文件名）判断是否跳过。
	if skipCheck {
		if matched, reason := harmony.MatchKnown(origName, origHash); matched {
			harmony.RecordSkipWithContext(ctx, origName, origHash, "", origSize, reason)
			return nil, "", harmony.NewSkipError(reason)
		}
		if matched, reason := harmony.MatchKnown(opts.targetName, origHash); matched {
			harmony.RecordSkipWithContext(ctx, origName, origHash, "", origSize, reason)
			return nil, "", harmony.NewSkipError(reason)
		}
	}
	source := &personalUploadSource{
		file:      cached,
		rangeRead: rangeRead,
		origSize:  origSize,
		trailer:   opts.trailer,
		size:      effectiveSize,
	}
	progress := newUploadProgressTracker(effectiveSize, up)
	workers := d.getUploadPartWorkers()
	hasCtx := hasher.hasAllContexts() && (totalParts <= 1 || partSize%64 == 0)
	wantParallel := hasCtx && workers > 1
	forceSerial := !wantParallel
	gate := d.getUploadGate()

	var lastErr error
	for round := 0; round < 3; round++ {
		if err := ctx.Err(); err != nil {
			return nil, "", err
		}
		if round > 0 && !sleepWithContext(ctx, 800*time.Millisecond) {
			return nil, "", ctx.Err()
		}
		if err := ctx.Err(); err != nil {
			return nil, "", err
		}
		created, err := d.createPersonalUploadTask(
			ctx, dstDir, opts.uploadName, effectiveSize, fullHash,
			opts.disguise, wantParallel, forceSerial, partSize, totalParts, hasher.contexts,
		)
		if err != nil {
			lastErr = err
			if ctx.Err() != nil {
				return nil, "", ctx.Err()
			}
			if round < 2 {
				continue
			}
			return nil, "", err
		}
		if wantParallel && !forceSerial && !created.parallel {
			forceSerial = true
		}
		resp := created.resp
		fileID := resp.Data.FileId
		uploadID := resp.uploadID()

		if resp.Data.Exist {
			if isWash && fileID != "" {
				if round < 2 {
					if err := d.trashPersonalFileByID(ctx, fileID); err != nil {
						log.Warnf("[139] 洗码重传：移除已存在同名文件 %q(id=%s) 失败: %v", opts.targetName, fileID, err)
					}
					lastErr = errors.New("洗码重传：目标同名旧文件仍存在，重试上传")
					if !sleepWithContext(ctx, 500*time.Millisecond) {
						return nil, "", ctx.Err()
					}
					continue
				}
				return nil, "", errors.New("洗码重传失败：目标目录仍存在同名文件 " + opts.targetName)
			}
			if opts.disguise && fileID != "" {
				_ = d.finalizePersonalUploadName(ctx, dstDir, resp, fileID, opts.uploadName, opts.targetName, true)
			} else if resp.Data.FileName == "" {
				resp.Data.FileName = opts.targetName
			}
			progress.Complete()
			if isWash {
				harmony.MarkWashed(origName, origHash)
			}
			return d.personalObjFromUploadResp(resp, opts.targetName, effectiveSize, fullHash), fullHash, nil
		}
		if resp.Data.RapidUpload && len(resp.Data.PartInfos) == 0 {
			if opts.disguise && fileID != "" {
				_ = d.finalizePersonalUploadName(ctx, dstDir, resp, fileID, opts.uploadName, opts.targetName, true)
			} else if resp.Data.FileName == "" {
				resp.Data.FileName = opts.targetName
			}
			progress.Complete()
			if isWash {
				harmony.MarkWashed(origName, origHash)
			}
			return d.personalObjFromUploadResp(resp, opts.targetName, effectiveSize, fullHash), fullHash, nil
		}
		if uploadID == "" || fileID == "" {
			lastErr = errors.New("create upload response missing fileId/uploadId")
			if round < 2 {
				continue
			}
			return nil, "", lastErr
		}

		urls, err := d.collectPersonalUploadURLs(
			ctx, fileID, uploadID, resp.Data.PartInfos, created.parallel,
			effectiveSize, partSize, totalParts, hasher.contexts,
		)
		if err != nil {
			lastErr = err
			if ctx.Err() != nil {
				return nil, "", ctx.Err()
			}
			if round < 2 {
				continue
			}
			return nil, "", err
		}

		partCType := created.ctype
		if partCType == "" {
			partCType = uploadCTypeOctStream
		}
		if created.parallel {
			partCType = uploadCTypeOctetStream
		}
		progress.Reset()
		uploader := &personalPartUploader{
			d:          d,
			ctx:        ctx,
			source:     source,
			urls:       urls,
			totalParts: totalParts,
			partSize:   partSize,
			partCType:  partCType,
			progress:   progress,
			gate:       gate,
		}
		err = uploader.run(created.parallel && !forceSerial, workers)
		if err != nil {
			lastErr = err
			if ctx.Err() != nil {
				return nil, "", ctx.Err()
			}
			if isPartOrderText(err.Error()) {
				forceSerial = true
			}
			if round < 2 {
				continue
			}
			return nil, "", err
		}
		if err := d.completePersonalUpload(ctx, fileID, uploadID, fullHash); err != nil {
			lastErr = err
			if ctx.Err() != nil {
				return nil, "", ctx.Err()
			}
			if round < 2 {
				continue
			}
			return nil, "", err
		}

		actualName := resp.Data.FileName
		if actualName == "" {
			actualName = opts.uploadName
		}
		if actualName != opts.targetName {
			if err := d.finalizePersonalUploadName(ctx, dstDir, resp, fileID, actualName, opts.targetName, opts.disguise); err != nil {
				lastErr = err
				if ctx.Err() != nil {
					return nil, "", ctx.Err()
				}
				if round < 2 {
					continue
				}
				return nil, "", err
			}
		} else if resp.Data.FileName == "" {
			resp.Data.FileName = opts.targetName
		}
		progress.Complete()
		if isWash {
			harmony.MarkWashed(origName, origHash)
		}
		return d.personalObjFromUploadResp(resp, opts.targetName, effectiveSize, fullHash), fullHash, nil
	}
	if lastErr == nil {
		lastErr = errors.New("upload failed")
	}
	return nil, "", lastErr
}
