# OpenList 三层增强架构（enhance/）

这个目录是给你现有仓库 `liufurusu/OpenList` 增加的**增强层**。设计目标是：
**官方 OpenList 继续原样升级，增强功能不跟它抢同一份代码**。

## 目录结构

```
enhance/
├── README.md                     ← 本文件
├── member-service/               ← 独立会员服务（Go 标准库，无第三方依赖）
│   ├── main.go                   配置、HTTP 服务、CORS
│   ├── store.go                  JSON 原子存储（邀请码/卡密/工单/公告/审计/会话/下载日志）
│   ├── openlist.go               OpenList API 客户端（用户增删改禁用、验密码、/api/me）
│   ├── api.go                    全部 HTTP 接口 + 未匹配请求自动转发给官方 OpenList
│   ├── Dockerfile
│   └── config.example.json
├── web/dist/static/              ← 会员中心前端（从广雅盘 fork 原样搬来）
│   ├── member_panel.html         会员中心主面板（308KB）
│   ├── member_panel.js
│   ├── register.html             注册页
│   ├── session_manager.html      会话管理
│   ├── download_admin.html       下载统计管理
│   ├── harmony_admin.html        139 和谐文件管理
│   ├── sync_admin.html           目录同步管理
│   └── qrcode.min.js / ol_kicked_guard.js / session_menu.js
├── patches/
│   ├── apply_patches.py          幂等补丁脚本（官方已内置驱动/CAS 时自动跳过）
│   ├── drivers/guangyapan/       广雅盘驱动参考版（官方已内置更新版，不会覆盖）
│   ├── drivers/cas_reference/    旧 fork 的 CAS 文件（仅存档，官方已内置 CAS 秒传）
│   └── hooks/README.md           可选内核钩子（到期拦截、下载统计）的精确插入代码
├── deploy/
│   ├── docker-compose.yml        官方 OpenList + 会员服务 +  nginx 网关
│   └── nginx.conf                路径分发规则
└── .github/workflows/sync-upstream.yml
                                  官方发新版后自动验证补丁可打、能编译
```

## 三条线怎么分工

| 层 | 谁负责 | 升级时怎么办 |
|---|---|---|
| 官方内核 | 根目录 OpenList 源码 / 官方镜像 | `git pull upstream main` 或换镜像 tag，增强层目录完全不受影响 |
| 增强层 | `enhance/` 全部内容 | 你自己维护，跟着仓库走 |
| 会员数据 | `deploy/member-data/member.json` | 独立文件，官方数据库迁移碰不到 |

## 已实现的功能

- 邀请码 / 卡密：生成、启停、列表、删除、注册兑换、到期续费
- 用户：注册（用码）、创建、编辑、删除、批量续期、同步到期状态、重置密码、最大设备数
- 工单：用户提交、管理员回复/关闭/删除
- 公告：创建、编辑、置顶、启停、删除
- 审计：登录日志、活动记录、会话列表/踢出/删除
- 下载统计：内部记录接口 + 管理端查询/清空（需要钩子 B 才有数据）
- 前端：会员中心、注册页、会话管理、下载/139/同步管理页全部就位
- 广雅盘驱动：官方新版已内置且更新，补丁脚本自动跳过，不会降级覆盖
- CAS 秒传：官方新版已内置（`seed_rapid.go` / `RapidUploadByHashes`），
  旧 fork 的 CAS 文件只作存档参考，**不要覆盖**官方实现

## 明确没做 / 需注意

1. **不存明文密码**。广雅盘 fork 把用户明文密码存进数据库用于"我的会员"页展示，
   这里是安全债，独立服务没有迁这个字段。用户需要自己保存密码。
2. **下载限流硬拦截**没做（只做了统计）。要拦截需要在 `server/handles/down.go`
   加钩子，见 `patches/hooks/README.md`。
3. **会员到期自动禁用**默认靠管理员点「同步到期状态」；要自动拦截见钩子 A。
4. `download_*` 的一批高级接口（IP 封禁、按套餐拦截）目前返回空/成功占位，
   不影响页面打开，但不会真的拦截。
5. 前端 `member_panel.html` 是从旧 fork 原样搬来的，调用的接口路径已对齐本服务；
   如果官方前端升级后样式错乱，只需替换 `web/dist/` 里的官方部分，不用动 HTML。

## 当前工作目录

`D:\文档\代码\openlist\OpenList-main` —— 已经是你 GitHub 仓库
`liufurusu/OpenList` 的 **git clone**（`origin` 已配好，main 分支，
含官方完整历史）。enhance/ 已放好，等待提交推送。

GitHub 连接问题已处理：你本机装了 Clash Verge（系统代理 `127.0.0.1:7897`），
但 git 没配代理导致直连超时。已执行：

```bash
git config --global http.proxy http://127.0.0.1:7897
git config --global https.proxy http://127.0.0.1:7897
```

实测 `git clone --depth 1 https://github.com/liufurusu/OpenList.git` 成功
（HTTP 200，1035 个文件）。以后换代理软件/端口时，改这两条配置即可；
不用代理时执行 `git config --global --unset http.proxy` 和
`git config --global --unset https.proxy` 取消。

## 部署步骤

```bash
# 在 OpenList 管理后台拿 admin token，写进 .env
cd /d/文档/代码/openlist/OpenList-main/enhance/deploy
printf 'OPENLIST_ADMIN_TOKEN=你的token\n' > .env

# 启动
docker compose up -d --build

# 打开 http://服务器IP/ ，会员中心入口在 /static/member_panel.html
```

OpenList 的 `config.json` 需要设置（或直接挂载 `web/dist` 到 `/opt/openlist/dist`）：
```json
{ "dist_dir": "/opt/openlist/dist" }
```

## 官方升级流程

这份源码要求 Go 1.26.10 / toolchain go1.27.4（沙箱里下载工具链被网络拦截，
本机暂时编不了官方后端；会员服务是独立 module，用现有 Go 1.23 即可编译）。

```bash
# 根目录同步官方（增强层不会被碰）
git remote add upstream https://github.com/OpenListTeam/OpenList.git
git fetch upstream
git merge upstream/main

# 验证增强层还能用（脚本会跳过官方已内置的驱动/CAS）
python3 enhance/patches/apply_patches.py .
cd enhance/member-service && go build ./... && go vet ./...

# 换官方镜像 tag 并重启
cd ../deploy
docker compose pull openlist && docker compose up -d openlist
```

## 自动构建 Release（和官方一样）

`.github/workflows/release.yml` 已改成**增强版**，触发方式和官方一致：
**在 GitHub 上点 Release → 发布（published）就自动构建**。官方原版备份在
`.github/workflows/release.yml.upstream`。

它会做三件事：

1. **构建 OpenList 全平台包**（完全复用官方 `build.sh release` 的 5 个 matrix：
   默认 / android / freebsd / linux_musl / linux_musl_arm），产出和官方一样的
   56 个 assets（linux/darwin/windows/arm/loong 等）。
2. **注入会员中心页面**：构建前跑 `enhance/patches/inject_dist.py` 给 `build.sh`
   打补丁，在官方前端 dist 解压后把 `enhance/web/dist/static/` 的会员中心、
   注册页、会话管理等 HTML 拷进 `public/dist/static/`，一起编进二进制。
   所以下载的增强版开箱就带会员中心页面。
3. **构建会员服务二进制**：`enhance/member-service` 交叉编译出 9 个平台
   （linux amd64/arm64/arm、windows amd64/arm64、darwin amd64/arm64、freebsd amd64），
   作为 `member-service-<os>-<arch>` assets 上传到同一个 Release。

### 怎么发版

```bash
# 1. 本地打 tag 并推送
cd /d/文档/代码/openlist/OpenList-main
git tag v4.2.10-enh.1
git push origin v4.2.10-enh.1

# 2. 到 GitHub 仓库 → Releases → Draft a new release
#    选这个 tag，填 release notes，点 Publish release
# 3. Actions 自动跑，完成后 Release 里出现全部二进制（含 member-service-*）
```

> 注意：tag 名建议带 `-enh.N` 后缀（如 `v4.2.10-enh.1`），和官方版本区分开。
> `build.sh` 用 `git describe` 取版本号，带后缀不影响构建。

另一个工作流 `enhance/.github/workflows/sync-upstream.yml` 会在官方发新版后
验证补丁是否还能打、能否编译；失败就说明要手工 rebase 补丁，不会悄悄放坏版本。

## 关于 GitHub 账号

git 代理已配好（`http://127.0.0.1:7897`），凭证已由 Git Credential Manager 缓存，
clone / push 都已实测通过。以后换代理端口改这两条即可：

```bash
git config --global http.proxy http://127.0.0.1:新端口
git config --global https.proxy http://127.0.0.1:新端口
```

## CAS 秒传驱动（移动 139 / 天翼 189）

从广雅盘 fork 移植了 CAS 能力，作为**新驱动**加入，官方驱动保持不变：

- `139Yun-CAS` —— 中国移动 139 云盘（含 CAS 秒传 / 恢复、个人洗码和谐）
- `189CloudPC-CAS` —— 天翼云盘 PC（含 CAS 秒传 / 自动恢复 / 预览 / 清理）

添加存储时在驱动列表里选带 `-CAS` 后缀的即可。CAS 文件解析核心在
`internal/casmeta`，天翼的和谐记录表 `harmony_records` 会自动迁移建表。

配套新增包：`internal/casmeta`、`internal/harmony`、`internal/liveconfig`、
`internal/model/harmony.go`。这些驱动跟随官方升级时不会冲突（独立目录）。

## Windows 开箱即用（不需要 Docker）

Release 里提供 `openlist-windows-amd64-cas.zip`（含 CAS 驱动的主程序 + 会员服务 +
一键启动脚本）以及单独的 `member-service-windows-amd64.exe`。按下面步骤 5 分钟搞定：

1. 到本仓库 Release 下载 `openlist-windows-amd64-cas.zip`，解压到一个文件夹
2. 双击 `一键启动.bat`，看到 Started 后打开：
   - OpenList 主程序 http://127.0.0.1:5244
   - 会员中心 http://127.0.0.1:5260

> 一键启动脚本是纯英文的（避免 Windows 命令行中文乱码）。日志写在 `data\`
> 目录。首次使用在文件夹里运行 `openlist.exe admin` 查看管理员密码，
> 到 http://127.0.0.1:5244 管理后台 → 设置 → 令牌 复制 token，
> 建 `config.json` 填 `{"admin_token":"你的token"}` 后重启即可管理会员。

（若只想用官方主程序，也可从 https://github.com/OpenListTeam/OpenList/releases/latest
下载 `openlist-windows-amd64.zip`，再单独下载本仓库的会员服务 exe，但那样不含 CAS 驱动。）
