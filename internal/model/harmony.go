package model

import "time"

// HarmonyRecord 139 个人云和谐文件记录（auditResult == 3）。
// 既用于上传前跳过（按文件名/SHA256 命中），也用于“洗码并重传”以及和谐扫描结果展示。
type HarmonyRecord struct {
	ID          uint       `gorm:"primaryKey" json:"id"`
	StorageMp   string     `gorm:"index" json:"storage_mp"` // 目标存储挂载路径，如 /139
	FileId      string     `gorm:"index" json:"file_id"`    // 139 文件 ID（扫描/跳过时可得）
	Name        string     `gorm:"index" json:"name"`
	Path        string     `json:"path"`        // 目标完整路径（OpenList 虚拟路径）
	TargetDir   string     `json:"target_dir"`  // 目标目录（OpenList 虚拟路径），用于洗码重传
	SourcePath  string     `json:"source_path"` // 复制/上传来源的 OpenList 源文件路径（用于洗码重传）
	Size        int64      `json:"size"`
	SHA256      string     `gorm:"index" json:"sha256"`
	AuditResult int        `json:"audit_result"`
	Harmonized  bool       `gorm:"index" json:"harmonized"`
	Reason      string     `json:"reason"` // 命中的跳过原因 / 扫描来源说明
	WashedAt    *time.Time `json:"washed_at"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
}

func (HarmonyRecord) TableName() string { return "harmony_records" }
