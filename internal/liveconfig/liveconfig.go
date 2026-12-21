// Package liveconfig 保存可在运行时热更新的并发/连接/和谐跳过配置。
// 这些值不直接绑定到某个驱动实例，修改后对所有存储立即生效（0 表示回退到存储自身配置/默认值）。
package liveconfig

import "sync/atomic"

const (
	// DefaultQuarkDownloadConcurrency 夸克/UC 默认下载分片并发数（与 Python 客户端一致）。
	DefaultQuarkDownloadConcurrency = 8
	// DefaultQuarkDownloadPartSizeMB 夸克/UC 默认下载分片大小（MB）。
	DefaultQuarkDownloadPartSizeMB = 8
)

var (
	// Yun139UploadPartWorkers 139 个人云分片上传并发数（0=使用存储配置/默认 10）。
	Yun139UploadPartWorkers atomic.Int64
	// Yun139UploadConnLimit 139 个人云最大上传连接数（0=使用存储配置/默认 16）。
	Yun139UploadConnLimit atomic.Int64
	// QuarkDownloadConcurrency 夸克/UC/QuarkOpen 下载分片并发数（0=使用存储配置/默认 8）。
	QuarkDownloadConcurrency atomic.Int64
	// QuarkDownloadPartSizeMB 夸克/UC/QuarkOpen 下载分片大小 MB（0=使用存储配置/默认 8）。
	QuarkDownloadPartSizeMB atomic.Int64
	// Yun139SkipHarmony 上传 139 时是否跳过命中和谐的文件/记录（默认开启）。
	Yun139SkipHarmony atomic.Bool
)

func init() {
	Yun139SkipHarmony.Store(true)
}

// Clamp 将 v 限制在 [minV, maxV] 内。
func Clamp(v, minV, maxV int64) int64 {
	if v < minV {
		return minV
	}
	if v > maxV {
		return maxV
	}
	return v
}
