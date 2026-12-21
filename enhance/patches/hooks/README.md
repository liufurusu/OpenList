# 内核钩子（可选，只有需要"硬拦截"时才打）

会员中心 90% 的功能（注册/卡密/邀请码/工单/公告/审计/用户列表）都在独立服务里，
**不需要改 OpenList 一行代码**。只有下面两类需求必须进内核，因为请求已经到了
OpenList 的下载/鉴权链路，外部服务拦不住：

1. 会员到期后禁止使用（鉴权拦截）
2. 下载次数/流量统计与超限拦截（下载链路埋点）

## 设计原则

- 钩子只做一件事：带用户信息来问会员服务一句"能不能放行"。
- 会员服务提供两个内部接口：
  - `GET /api/internal/user/status?username=xxx&client_id=xxx` → `{"expired":bool,"kicked":bool}`
  - `POST /api/internal/download/record` → 记录一次下载
- 建议在内网里调用，并在会员服务设置里配 `internal_hook_secret`，钩子请求带
  `X-Internal-Secret` 头。
- 每个钩子都包在 `// >>> enhance` / `// <<< enhance` 标记之间，官方升级后
  用 `grep -n ">>> enhance"` 一分钟就能找到并重新插入。

## 钩子 A：鉴权拦截（到期 / 设备踢出）

文件：`server/middlewares/auth.go`

在 `Auth(...)` 里，**`common.GinAppendValues(c, conf.UserKey, user)` 之前**（且
`user.Disabled` 检查之后）插入：

```go
	// >>> enhance: member status check
	if u, ok := c.Request.Context().Value(conf.UserKey).(*model.User); ok && !u.IsAdmin() && !u.IsGuest() {
		resp, err := http.Get("http://127.0.0.1:5260/api/internal/user/status?username=" +
			url.QueryEscape(u.Username) + "&client_id=" + url.QueryEscape(common.ClientID(c)))
		if err == nil {
			var st struct {
				Code int `json:"code"`
				Data struct {
					Expired bool `json:"expired"`
					Kicked  bool `json:"kicked"`
				} `json:"data"`
			}
			_ = json.NewDecoder(resp.Body).Decode(&st)
			resp.Body.Close()
			if st.Data.Expired {
				common.ErrorStrResp(c, "会员已到期，请续费", 401)
				c.Abort()
				return
			}
			if st.Data.Kicked {
				common.ErrorStrResp(c, "该设备已被踢下线，请重新登录", 401)
				c.Abort()
				return
			}
		}
	}
	// <<< enhance
```

需要 import：`encoding/json`、`net/http`、`net/url`。

> 如果官方版本里 `common.ClientID(c)` 不存在，把 `client_id` 参数去掉即可
> （只保留到期拦截，设备踢出功能自动失效，不影响其他功能）。

## 钩子 B：下载统计

文件：`server/handles/down.go`，在 `Down` / `Proxy` 成功返回文件之前插入：

```go
	// >>> enhance: record download to member service
	go func() {
		body, _ := json.Marshal(map[string]any{
			"username": user.Username, "ip": c.ClientIP(),
			"path": path, "name": file.GetName(),
			"size": file.GetSize(), "play_size": file.GetSize(),
		})
		req, _ := http.NewRequest(http.MethodPost,
			"http://127.0.0.1:5260/api/internal/download/record", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		_, _ = (&http.Client{Timeout: 3 * time.Second}).Do(req)
	}()
	// <<< enhance
```

需要 import：`bytes`、`encoding/json`、`net/http`、`time`。

> 超时只是丢一条日志，绝不能影响正常下载。所以这里用 `go func()` 异步调用。

## 不打钩子的后果

- 不做钩子 A：会员到期后账号不会被自动禁用，需要管理员在会员中心点
  「同步到期状态」手动禁用（会员服务里已实现）。
- 不做钩子 B：下载统计页面为空，其他功能全部正常。

**建议**：先不打钩子跑一周，确认会员中心稳定，再逐个加钩子。
