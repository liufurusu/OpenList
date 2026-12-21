package _139cas

import (
	"github.com/OpenListTeam/OpenList/v4/internal/driver"
	"github.com/OpenListTeam/OpenList/v4/internal/op"
)

type Addition struct {
	//Account       string `json:"account" required:"true"`
	Authorization string `json:"authorization" type:"text" required:"true"`
	Username      string `json:"username" required:"true"`
	Password      string `json:"password" required:"true" secret:"true"`
	MailCookies   string `json:"mail_cookies" required:"true" type:"text" help:"Cookies from mail.139.com used for login authentication."`
	driver.RootID
	Type                   string `json:"type" type:"select" options:"personal_new,family,group,personal" default:"personal_new"`
	CloudID                string `json:"cloud_id"`
	UserDomainID           string `json:"user_domain_id" help:"ud_id in Cookie, fill in to show disk usage"`
	CustomUploadPartSize   int64  `json:"custom_upload_part_size" type:"number" default:"0" help:"上传分片大小（字节），0 为自动（5MB，与官方 PC 客户端一致）"`
	UploadPartWorkers      int    `json:"upload_part_workers" type:"number" default:"10" help:"分片上传并发数（0 为默认 10，可任意设置）"`
	UploadConnLimit        int    `json:"upload_conn_limit" type:"number" default:"16" help:"同一存储最大上传连接数（0 为默认 16，可任意设置）"`
	DisguiseUpload         bool   `json:"disguise_upload" type:"bool" default:"false" help:"伪装 .jpg 上传：以 image/jpeg 创建上传任务，完成后自动改回原文件名（免容量照片通道）"`
	AntiHashCode           string `json:"anti_hash_code" help:"洗码(AntiHash)：上传内容末尾追加该文本以改变 SHA256；留空关闭，例如 AntiHash"`
	AntiHashSuffix         string `json:"anti_hash_suffix" help:"洗码时上传文件名追加的后缀（可选，如 .iso；留空不改文件名）"`
	ReportRealSize         bool   `json:"report_real_size" type:"bool" default:"true" help:"Enable to report the real file size during upload"`
	UseLargeThumbnail      bool   `json:"use_large_thumbnail" type:"bool" default:"false" help:"Enable to use large thumbnail for images"`
	GenerateCAS            bool   `json:"generate_cas" help:"上传后，在同目录生成同名的 .cas 元数据文件"`
	DeleteSource           bool   `json:"delete_source" help:"生成 .cas 文件后，删除已上传的源文件并清空回收站项"`
	RestoreSourceFromCAS   bool   `json:"restore_source_from_cas" help:"下载时从 .cas 元数据还原出真实源文件"`
	CASRestoreUsePCHeaders bool   `json:"cas_restore_use_pc_headers" type:"bool" default:"true" help:"通过 SHA256 还原 .cas 时使用 PC 端请求头，对大于 50GiB 的文件启用快速还原"`
	CASExtAllowlist        string `json:"cas_ext_allowlist" help:"CAS 扩展名白名单。留空表示允许所有扩展名。示例：mp4,mkv,iso,zip"`
	CASDownloadRestore     bool   `json:"cas_download_restore" help:"开启后，通过 /d/* 下载 .cas 文件时自动还原真实文件（而不是返回原始 CAS 元数据）"`
}

var config = driver.Config{
	Name:             "139Yun-CAS",
	LocalSort:        true,
	ProxyRangeOption: true,
}

func init() {
	op.RegisterDriver(func() driver.Driver {
		d := &Yun139{}
		d.ProxyRange = true
		return d
	})
}
