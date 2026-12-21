package _189pcas

import (
	"github.com/OpenListTeam/OpenList/v4/internal/driver"
	"github.com/OpenListTeam/OpenList/v4/internal/op"
)

type Addition struct {
	LoginType    string `json:"login_type" type:"select" options:"password,qrcode" default:"password" required:"true"`
	Username     string `json:"username" required:"true"`
	Password     string `json:"password" required:"true"`
	VCode        string `json:"validate_code"`
	AccessToken  string `json:"access_token" required:"false"`
	RefreshToken string `json:"refresh_token" help:"To switch accounts, please clear this field"`
	driver.RootID
	OrderBy                     string `json:"order_by" type:"select" options:"filename,filesize,lastOpTime" default:"filename"`
	OrderDirection              string `json:"order_direction" type:"select" options:"asc,desc" default:"asc"`
	Type                        string `json:"type" type:"select" options:"personal,family" default:"personal"`
	FamilyID                    string `json:"family_id"`
	UploadMethod                string `json:"upload_method" type:"select" options:"stream,rapid,old" default:"stream"`
	UploadThread                string `json:"upload_thread" default:"3" help:"1<=thread<=32"`
	FamilyTransfer              bool   `json:"family_transfer"`
	RapidUpload                 bool   `json:"rapid_upload"`
	NoUseOcr                    bool   `json:"no_use_ocr"`
	GenerateTorrent             bool   `json:"generate_torrent" help:"上传后，生成带 CAS 扩展名的种子文件"`
	GenerateCAS                 bool   `json:"generate_cas" help:"上传后，在同目录生成同名的 .cas 元数据文件"`
	DeleteSource                bool   `json:"delete_source" help:"生成 .cas 文件后，删除已上传的源文件并清空回收站"`
	RestoreSourceFromCAS        bool   `json:"restore_source_from_cas" help:"下载时从 .cas 元数据还原出真实源文件"`
	DeleteCASAfterRestore       bool   `json:"delete_cas_after_restore" help:"从 .cas 还原源文件后，删除该 .cas 文件并清空回收站"`
	AutoRestoreExistingCAS      bool   `json:"auto_restore_existing_cas" help:"自动扫描监控目录并还原其中的 .cas 文件"`
	AutoRestoreExistingCASPaths string `json:"auto_restore_existing_cas_paths" type:"text" help:"每行一个路径，仅监控这些目录及其子目录。留空表示禁用"`
	CASExtAllowlist             string `json:"cas_ext_allowlist" help:"与本地共享的 CAS 扩展名白名单。留空表示允许所有扩展名。示例：mp4,mkv,iso,zip"`
	CASDownloadRestore          bool   `json:"cas_download_restore" help:"开启后，通过 /d/* 下载 .cas 文件时自动还原真实文件（而不是返回原始 CAS 元数据）"`
}

var config = driver.Config{
	Name:        "189CloudPC-CAS",
	DefaultRoot: "-11",
	CheckStatus: true,
}

func init() {
	op.RegisterDriver(func() driver.Driver {
		return &Cloud189PC{}
	})
}
