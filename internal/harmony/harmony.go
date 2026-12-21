// Package harmony 负责 139 个人云和谐文件的检测、记录、跳过与洗码重传上下文。
package harmony

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/OpenListTeam/OpenList/v4/internal/db"
	"github.com/OpenListTeam/OpenList/v4/internal/liveconfig"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"gorm.io/gorm"
)

// AuditResultHarmonized 139 /file/list 中表示文件已和谐的 auditResult 值。
const AuditResultHarmonized = 3

// SkipError 表示上传因命中和谐记录而被跳过。
type SkipError struct {
	Reason string
}

func NewSkipError(reason string) *SkipError {
	return &SkipError{Reason: reason}
}

func (e *SkipError) Error() string {
	if e == nil {
		return ""
	}
	if e.Reason == "" {
		return "跳过（和谐）：命中已知和谐文件"
	}
	return "跳过（和谐）：" + e.Reason
}

// IsSkipError 判断错误是否为和谐跳过。
func IsSkipError(err error) bool {
	var se *SkipError
	return errors.As(err, &se)
}

// SkipEnabled 当前是否开启“上传遇到和谐文件跳过”。
func SkipEnabled() bool {
	return liveconfig.Yun139SkipHarmony.Load()
}

// SetSkipEnabled 设置是否开启上传跳过和谐。
func SetSkipEnabled(v bool) {
	liveconfig.Yun139SkipHarmony.Store(v)
}

// ---------------------------------------------------------------------------
// 上传上下文（由复制任务注入）
// ---------------------------------------------------------------------------

type ctxKey int

const (
	ctxSourcePath ctxKey = iota
	ctxTargetInfo
	ctxWash
)

type targetInfo struct {
	storageMp string
	dir       string
}

// WashInfo 洗码重传参数。
type WashInfo struct {
	Code   string
	Suffix string
}

// WithSourcePath 记录源文件在 OpenList 中的完整路径（用于和谐跳过记录与洗码重传）。
func WithSourcePath(ctx context.Context, p string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if p == "" {
		return ctx
	}
	return context.WithValue(ctx, ctxSourcePath, p)
}

func SourcePath(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	s, _ := ctx.Value(ctxSourcePath).(string)
	return s
}

// WithTarget 记录目标存储挂载路径与目标目录的完整 OpenList 路径。
func WithTarget(ctx context.Context, storageMp, dir string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if storageMp == "" && dir == "" {
		return ctx
	}
	return context.WithValue(ctx, ctxTargetInfo, targetInfo{storageMp: storageMp, dir: dir})
}

func Target(ctx context.Context) (storageMp, dir string) {
	if ctx == nil {
		return "", ""
	}
	if t, ok := ctx.Value(ctxTargetInfo).(targetInfo); ok {
		return t.storageMp, t.dir
	}
	return "", ""
}

// WithWash 标记本次上传为“洗码并重传”：使用指定 AntiHash 码/后缀并绕过和谐跳过。
func WithWash(ctx context.Context, code, suffix string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	code = strings.TrimSpace(code)
	if code == "" {
		code = "AntiHash"
	}
	return context.WithValue(ctx, ctxWash, WashInfo{Code: code, Suffix: strings.TrimSpace(suffix)})
}

// Wash 读取洗码重传参数；ok=true 时表示需要绕过和谐跳过。
func Wash(ctx context.Context) (WashInfo, bool) {
	if ctx == nil {
		return WashInfo{}, false
	}
	w, ok := ctx.Value(ctxWash).(WashInfo)
	if !ok {
		return WashInfo{}, false
	}
	if strings.TrimSpace(w.Code) == "" {
		w.Code = "AntiHash"
	}
	return w, true
}

// ---------------------------------------------------------------------------
// 持久化记录
// ---------------------------------------------------------------------------

func activeDB() *gorm.DB {
	d := db.GetDb()
	if d == nil {
		return nil
	}
	return d
}

// MatchKnown 按已知和谐记录匹配：先按 SHA256，再按文件名（与 Python 客户端语义一致）。
// 返回 (是否命中, 原因)。
func MatchKnown(name, sha256 string) (bool, string) {
	d := activeDB()
	if d == nil {
		return false, ""
	}
	sha := strings.ToLower(strings.TrimSpace(sha256))
	var records []model.HarmonyRecord
	if err := d.Where("harmonized = ?", true).Find(&records).Error; err != nil {
		return false, ""
	}
	lowName := strings.ToLower(strings.TrimSpace(name))
	nameMatched := false
	for _, r := range records {
		rSha := strings.ToLower(strings.TrimSpace(r.SHA256))
		if sha != "" && rSha != "" && sha == rSha {
			return true, "内容命中已知和谐文件(SHA256)"
		}
		if lowName != "" && strings.EqualFold(strings.TrimSpace(r.Name), lowName) {
			nameMatched = true
		}
	}
	if nameMatched {
		return true, "内容命中已知和谐文件(文件名)"
	}
	return false, ""
}

// UpsertRecord 新增或更新一条和谐记录（按 存储+路径+文件名 去重）。
func UpsertRecord(rec *model.HarmonyRecord) error {
	d := activeDB()
	if d == nil || rec == nil {
		return nil
	}
	if rec.Name == "" && rec.Path == "" {
		return nil
	}
	now := time.Now()
	rec.UpdatedAt = now
	if rec.CreatedAt.IsZero() {
		rec.CreatedAt = now
	}
	var existing model.HarmonyRecord
	query := d.Where("storage_mp = ?", rec.StorageMp)
	if rec.Path != "" {
		query = query.Where("path = ?", rec.Path)
	} else {
		query = query.Where("name = ?", rec.Name)
	}
	err := query.First(&existing).Error
	if err == nil {
		rec.ID = existing.ID
		rec.CreatedAt = existing.CreatedAt
		if rec.SourcePath == "" {
			rec.SourcePath = existing.SourcePath
		}
		if rec.TargetDir == "" {
			rec.TargetDir = existing.TargetDir
		}
		if rec.SHA256 == "" {
			rec.SHA256 = existing.SHA256
		}
		if rec.WashedAt == nil {
			rec.WashedAt = existing.WashedAt
		}
		return d.Save(rec).Error
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return d.Create(rec).Error
	}
	return err
}

// RecordSkip 记录一次上传因和谐被跳过的文件。
func RecordSkip(name, sha256, storageMp, targetDir, fileId string, size int64, reason string) {
	targetDir = strings.TrimSpace(targetDir)
	fullPath := ""
	if targetDir != "" && name != "" {
		fullPath = strings.TrimRight(targetDir, "/") + "/" + name
	}
	rec := &model.HarmonyRecord{
		StorageMp:   storageMp,
		FileId:      fileId,
		Name:        name,
		Path:        fullPath,
		TargetDir:   targetDir,
		SourcePath:  "",
		Size:        size,
		SHA256:      strings.ToLower(strings.TrimSpace(sha256)),
		AuditResult: AuditResultHarmonized,
		Harmonized:  true,
		Reason:      reason,
	}
	_ = UpsertRecord(rec)
}

// RecordSkipWithContext 结合上传上下文保存跳过记录。
func RecordSkipWithContext(ctx context.Context, name, sha256, fileId string, size int64, reason string) {
	storageMp, targetDir := Target(ctx)
	if storageMp == "" || targetDir == "" {
		// 尝试按源路径前缀推断目标存储挂载路径
		if sp := SourcePath(ctx); sp != "" && targetDir == "" {
			// 无目标信息时仍保留记录，至少可按名称/哈希命中
			_ = sp
		}
	}
	rec := &model.HarmonyRecord{
		StorageMp:   storageMp,
		FileId:      fileId,
		Name:        name,
		Path:        "",
		TargetDir:   targetDir,
		SourcePath:  SourcePath(ctx),
		Size:        size,
		SHA256:      strings.ToLower(strings.TrimSpace(sha256)),
		AuditResult: AuditResultHarmonized,
		Harmonized:  true,
		Reason:      reason,
	}
	if targetDir != "" && name != "" {
		rec.Path = strings.TrimRight(targetDir, "/") + "/" + name
	}
	if rec.Path == "" {
		// 没有路径时用 名称+哈希 避免同存储下不同文件互相覆盖
		rec.Path = fmt.Sprintf("__skip__/%s/%s", name, rec.SHA256)
	}
	_ = UpsertRecord(rec)
}

// MarkWashed 标记记录已洗码重传（仍保留 harmonized 标记用于以后跳过原始文件）。
func MarkWashed(name, sha256 string) {
	d := activeDB()
	if d == nil {
		return
	}
	now := time.Now()
	q := d.Model(&model.HarmonyRecord{}).Where("harmonized = ?", true)
	lowName := strings.TrimSpace(name)
	sha := strings.ToLower(strings.TrimSpace(sha256))
	if lowName != "" && sha != "" {
		q = q.Where("lower(name) = ? OR sha256 = ?", strings.ToLower(lowName), sha)
	} else if lowName != "" {
		q = q.Where("lower(name) = ?", strings.ToLower(lowName))
	} else if sha != "" {
		q = q.Where("sha256 = ?", sha)
	} else {
		return
	}
	_ = q.Update("washed_at", now).Error
}

// ListRecords 列出和谐记录，可选按存储挂载路径过滤。
func ListRecords(storageMp string) ([]model.HarmonyRecord, error) {
	d := activeDB()
	if d == nil {
		return []model.HarmonyRecord{}, nil
	}
	var records []model.HarmonyRecord
	q := d.Order("updated_at DESC, id DESC")
	if strings.TrimSpace(storageMp) != "" {
		q = q.Where("storage_mp = ?", storageMp)
	}
	err := q.Find(&records).Error
	if records == nil {
		records = []model.HarmonyRecord{}
	}
	return records, err
}

// GetRecord 按 ID 获取记录。
func GetRecord(id uint) (*model.HarmonyRecord, error) {
	d := activeDB()
	if d == nil {
		return nil, errors.New("database not initialized")
	}
	var rec model.HarmonyRecord
	if err := d.First(&rec, id).Error; err != nil {
		return nil, err
	}
	return &rec, nil
}

// DeleteRecords 删除指定 ID 的记录。
func DeleteRecords(ids []uint) (int64, error) {
	d := activeDB()
	if d == nil || len(ids) == 0 {
		return 0, nil
	}
	res := d.Where("id IN ?", ids).Delete(&model.HarmonyRecord{})
	return res.RowsAffected, res.Error
}
