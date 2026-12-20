# falconPulse

面向团队（~10 台服务器规模）的轻量级服务器探针工具。**Go + Vue 3 + SQLite（WAL）**，单二进制交付，零外部数据库依赖。

[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](LICENSE)
[![build](https://github.com/gebaolei/FalconPulse/actions/workflows/build.yml/badge.svg)](https://github.com/gebaolei/FalconPulse/actions/workflows/build.yml)

## 核心特性

- **实时监控看板**：WebSocket 秒级推送，展示 CPU 使用率与核心数、内存、**多挂载点磁盘**、内网/公网 IP、实时网速与累计流量。
- **内置本机自监控**：Server 默认开启本机指标采集（复用 `collector`，无需额外启动 Agent），可通过 `-self-monitor=false` 关闭。
- **跨境弱网防护**：Agent 10s Ping + Server 35s 读超时防半开连接，断线指数退避 + 随机抖动重连。
- **双层历史图表（可配置）**：
  - `30s` 原始表：默认保留 **7 天**（后台可调）
  - `5m` 聚合表：默认保留 **90 天**（后台可调）
  - 查询 `1h / 6h / 24h / 7d` 自动走原始表，`30d / 90d` 自动走聚合表。
- **团队告警与通知**（全部在「告警中心」一个页面里闭环：事件流水 / 告警规则 / 通知通道）：
  - **离线告警默认宽限期 `60s`**（告警中心 → 告警规则 里滑块调整；**境外为主的部署建议调到 `120s`**，见下文「离线抖动」）
  - CPU / 内存 / 磁盘阈值告警（连续 N 次防抖），支持弹窗**新增 / 编辑 / 删除**规则
  - 通知渠道：**飞书**（支持加签）、**企业微信群机器人**、**企业微信应用消息**（自建应用 gettoken + message/send）、通用 Webhook、Telegram；逐个渠道可点「发送测试」直接看 code / errmsg，推送失败会写进事件流水。通知正文统一是**逐行 emoji 字段**（节点 / 详情 / 状态 / 时间 / 面板链接 / 来源），微信和企业微信里都能直接看；企业微信应用消息还可切成图文卡片或 markdown，飞书走富文本 post、Telegram 走 HTML，都在告警中心调
- **极简团队权限**：`admin`（增删节点、规则、系统设置、成员管理）与 `viewer`（只读查看，可再按**分组粒度**限定可见节点）；账号支持自助改用户名/密码，管理员可重置成员密码。
- **一键安装 Agent**：后台添加节点后生成 `curl ... | sudo bash -s -- <TOKEN>` 安装命令。
- **Agent 版本管理与一键升级**：看板 / 表格 / 详情页直接显示每台机器的 Agent 版本与构建时间，版本落后会出现「升级」按钮（也可「升级全部」）。**升级完全手动**——服务端不自动升级也不自动回滚，点了才下发；Agent 自己下载、校验 sha256、备份 `.bak`、原子替换并重启，结果写入告警中心。
- **开箱即用的构建与发版**：GitHub Actions 跑格式检查 / `-race` 测试 / 前端构建，并直接拿产物二进制起服务做冒烟测试；推 `v*` tag 自动发布 Linux amd64 / arm64 的 Server 与 Agent 二进制（附 `manifest.json` 与 `sha256sums.txt`，直接扔进 `data/bin/` 就能用界面升级）。
- **页面结构**（与 `prototype.html` 对齐）：
  - **告警中心** `/pulse/alerts`：4 项 KPI（近 24h 严重 / 预警、启用规则、已接入通道）+ 三个子标签，`?tab=events|rules|channels` 可直接分享链接；
  - **系统设置** `/pulse/settings`：左侧分组导航「存储与保留 / 采集与网络 / 成员与权限 / 系统信息」，`?section=` 深链；告警规则与通知通道已上到告警中心，本页只留基础设施配置。

## 快速开始

```bash
# 1. 安装前端依赖并构建（输出到 cmd/server/dist）
npm --prefix web install
npm --prefix web run build

# 2. 编译 Server（已内嵌前端）与 Agent
make build

# 3. 启动 Server（首次默认管理员：admin / admin123，可通过参数或环境变量覆盖）
./bin/falconpulse-server -addr :8080 -db ./data/falconpulse.db
```

### 交叉编译 Linux Agent（供一键安装脚本下载）

```bash
make build-agents
```

生成的二进制位于 `data/bin/falconpulse-agent-linux-{amd64,arm64}`，同时生成版本清单 `data/bin/manifest.json`；Server 会自动在 `/downloads/` 下提供分发。

已接入的节点后续升级只需重跑同一条命令（脚本会先下载临时文件、`mv -f` 原子替换二进制再 `systemctl restart`，不会触发 `Text file busy`）：

```bash
curl -fsSL http://<SERVER>:8080/pulse/install.sh | sudo bash -s -- <NODE_TOKEN>
```

> **Agent 从哪儿下载（脚本自动选）**：跨境链路实测只有 2~8KB/s，6.5MB 的二进制从国内服务器要下十几到几十分钟，还会中途 RST；GitHub Release 有 CDN，境外反而快得多。所以脚本按这个顺序解析来源：
>
> 1. `FP_AGENT_URL=...` —— 你指定了就只用它（**不做 sha256 比对**，自己保证来源可信）；
> 2. `FP_SOURCE=server` —— 只用自己服务器（境内机器一般这个最快，MB/s 级）；
> 3. `FP_SOURCE=github` —— 只用 GitHub Release，拉不通就直接退出（不静默回落）；
> 4. 默认 `auto` —— **先探 GitHub 上的版本号**（Release 资产 `VERSION`，没有就读仓库 `main` 分支的 `VERSION`），拉到对应 Release 的 `sha256sums.txt` 比对哈希，装完前还会 `-print-version` 确认版本号一致、二进制跑得起来；任何一环不对（不通 / 太慢 / 哈希不一致 / 版本对不上）就换自己服务器兜底。
>
> 两个坑注意：
> - **境内机器 GitHub 未必更快，甚至根本不通**。在国内机器上实测：`github.com` 一两秒就有响应，但 `raw.githubusercontent.com` 的 TCP/TLS 直接卡死，Release 大文件拿到 `302` 之后卡在 `objects.githubusercontent.com` 上 0 字节；而自家服务器是 MB/s 级。所以 GitHub 这一趟带**低速熔断**：低于 30KB/s 持续 8s、或总时长超过 `FP_GH_MAX_TIME`（默认 120s）立刻认输换服务端，且不重试（重试只留给服务端那条有断点续传的路径）。实测国内机器上整个 GitHub 试探只多花 **6 秒**就落到服务端；改动前只有 `--max-time` 180s + `--retry 1`，同一台机器要干等 **360 秒**；
> - **`main` 的 `VERSION` 可能领先于已发布的 Release**（比如 VERSION 提交先合、tag 还没打），这时 `releases/download/v<新版本>/...` 会 404 —— 脚本拿不到 `sha256sums.txt` 就自动回落服务端，不会装错包。`make dist` 会把 `VERSION` 一起当 Release 资产发（内容取构建时的版本号，不读文件，避免 tag 覆盖 VERSION 时错位），所以新版本起走的是「和二进制同源的 VERSION」。
>
> 脚本环境变量一览（都是 `sudo FP_XXX=... bash` 这样传）：
>
> | 变量 | 默认 | 作用 |
> | :--- | :--- | :--- |
> | `FP_AGENT_URL` | 空 | 钉死下载地址（镜像 / 内网分发），优先级最高 |
> | `FP_SOURCE` | `auto` | `auto` / `server` / `github` |
> | `FP_GH_REPO` | `gebaolei/FalconPulse` | GitHub 来源的仓库，fork 后改成自己的 |
> | `FP_GH_MAX_TIME` | `120` | GitHub 单次尝试总时长上限（秒）；另有「低于 30KB/s 持续 8s 就放弃」的低速熔断 |
> | `FP_DRY` | `0` | `1` 时只解析来源 + 下载校验，不写 `/opt/falconpulse`、不动 systemd，先验一把很好用 |
>
> 探测版本号只发两个小请求（`connect` 4s / 总 6s），探不着就当 GitHub 没戏；服务端路径的弱网兜底也都在：失败重试 6 次 + `Range` 断点续传（实测下载端点返回 `206`✓）+ 连续 60s 低于 2KB/s 就断开重来；GitHub 这条路径整体限时，服务端那条路径才有断点续传（压缩流上的 `Range` 偏移不可靠，所以两边都不带 `--compressed`）。
>
> ```bash
> # 境外机器：默认就会先走 GitHub，一般什么都不用加
> curl -fsSL https://<domain>/pulse/install.sh | sudo bash -s -- <NODE_TOKEN>
>
> # 想指定某个具体版本 / 内网镜像（这条路径不做哈希比对）
> curl -fsSL https://<domain>/pulse/install.sh | sudo FP_AGENT_URL=https://github.com/gebaolei/FalconPulse/releases/download/v0.6.2/falconpulse-agent-linux-arm64 bash -s -- <NODE_TOKEN>
>
> # 境内机器嫌 GitHub 探测浪费时间
> curl -fsSL http://<SERVER>:8080/pulse/install.sh | sudo FP_SOURCE=server bash -s -- <NODE_TOKEN>
>
> # 先看会装哪一份，不动机器
> curl -fsSL http://<SERVER>:8080/pulse/install.sh | sudo FP_DRY=1 bash -s -- <NODE_TOKEN>
> ```
>
> 界面上的「一键升级」同样照弱网改过：Agent 下载超时 3 分钟 → **30 分钟**，服务端确认窗口 5 分钟 → **30 分钟**（两边对齐，否则慢链路下必然误报“未完成”）。Agent 走的是服务端 `manifest.json` 里的地址（版本、哈希都由服务端说了算），境外嫌慢就用上面这条 `install.sh` 命令重装，效果一样。

## 统一 URL 前缀（默认 `/pulse`）

Server 把**前端页面、`/api`、WebSocket、`install.sh`、`/downloads` 整套挂到前缀下**，方便在 nginx 里用单个 `location` 与同域其他服务共存：

```bash
./bin/falconpulse-server -base-path /pulse        # 默认值
FP_BASE_PATH=/team/pulse ./bin/falconpulse-server # 两级前缀也可
FP_BASE_PATH= ./bin/falconpulse-server            # 挂到根路径（独占域名时）
```

行为说明：

- 访问 `/` 与 `/pulse` 均 **302 跳转到 `/pulse/`**；
- 前缀外的根路径（如 `/api/nodes`）一律 **404**（带提示文案），不保留兼容别名 —— 升级后已部署的 Agent 需改用带前缀的地址：`-server http://<SERVER>:8080/pulse`（重跑一次新版 `install.sh` 即自动写入）；
- 前缀在**服务端注入**到 `index.html`（`<base href="/pulse/">` + `window.__FP_BASE__`），前端产物与路径无关，**切换前缀无需重新构建前端**；
- 前端开发服务器（`npm --prefix web run dev`）默认按 `/pulse` 访问并代理到 `:8080`，可用 `FP_BASE_PATH` 覆盖。

## 前端路由与深链

Vue 3 + vue-router（HTML5 history 模式，按路由懒加载分包）。Server 已内置 SPA fallback，前缀下任意非静态文件路径都会回退到 `index.html`，无需额外配置。

| 路由（默认前缀 `/pulse`） | 页面 | 可用 Query |
| :--- | :--- | :--- |
| `/pulse/nodes` | 节点看板（卡片 / 密集表格） | `layout=table`、`group=<分组名>`、`q=<关键字>` |
| `/pulse/nodes/:id` | 节点详情与历史曲线 | `range=1h\|6h\|24h\|7d\|30d\|90d`、`mounts=/,/data`（可见挂载点白名单） |
| `/pulse/alerts` | 告警策略与事件流水 | — |
| `/pulse/settings` | 保留策略、通知与成员管理 | — |

示例：`http://<SERVER>:8080/pulse/nodes/3?range=7d&mounts=/,/data` 可直接分享给同事复现同一视图；刷新、浏览器前进后退均不丢失状态。

## 账号与分组权限

角色只有两种：`admin`（全部读写 + 成员管理）与 `viewer`（只读）。**Viewer 默认可见全部分组**（升级后行为不变），管理员可在「系统设置 → 成员与权限」（`/pulse/settings?section=users`）里按分组收窄。

| 能力 | 入口 | 接口 |
| :--- | :--- | :--- |
| 改自己的用户名 / 密码 | 右上角头像菜单 → **修改密码**（改密码需填原密码，保存后当前登录不掉线） | `PUT /api/users/me` |
| 重置成员密码 | 成员卡片 → **重置密码**（弹窗输入两次；重置他人会清除其会话，需重新登录） | `PUT /api/users/{id}` `{"password":"..."}` |
| 切换成员角色 | 成员卡片 → 管理员 / 只读 分段按钮（不能取消自己的管理员角色，避免锁死） | `PUT /api/users/{id}` `{"role":"admin\|viewer"}` |
| 分组查看授权 | 成员卡片 → 「可查看的分组」多选 chips（`全部` / 各分组 / 全不选 = 看不到节点） | `PUT /api/users/{id}` `{"allow_all_groups":false,"allowed_groups":["海外"]}` |

权限在**服务端强制**，不靠前端隐藏，覆盖：节点列表、节点详情与历史曲线（越权 `403`）、告警事件流水、WebSocket 推送（首帧快照与周期广播均按连接所属用户的授权过滤）。受限账号在 `/pulse/nodes` 顶部会看到一条「按分组授权」提示。

细节说明：

- 授权**对 HTTP 请求立即生效**；已建立的 WS 连接按连接时的身份下发，刷新页面即切换到新范围；
- 空分组名统一归一为 `默认`，授权列表按分组名精确匹配（自动去重）；
- Agent Token 仅对 `admin` 下发（`viewer` 拿到的快照不含 token）；
- 旧库自动迁移：`users` 表新增 `allow_all_groups`（默认 1）与 `allowed_groups`（JSON 数组）两列，无需手工处理。

## 告警通知渠道

告警中心 → 通知通道（`/pulse/alerts?tab=channels`）按渠道卡片分区，**填完直接点「发送测试」，不必先保存**（接口会用输入框里的值覆盖已存配置去试发）；改完要点卡片上的「保存」才会用于真实告警，未保存时卡片上方会显示 `● 有未保存的修改`。

| 渠道 | 获取地址 | 必须注意 |
| :--- | :--- | :--- |
| **飞书** | 群设置 → 群机器人 → 添加「自定义机器人」→ 复制 Webhook（`https://open.feishu.cn/open-apis/bot/v2/hook/xxx`） | 安全设置三选一：选**签名校验**→ 必须把密钥填入「签名密钥」（会自动带 `timestamp` + `sign`，否则 19002 / 19021）；选**自定义关键词**→ 关键词请填 `falconPulse`（否则 19024）；选 IP 白名单→ 把服务器公网 IP 加入。限流 100 次/分钟、5 次/秒；请求体 ≤ 20KB。国际版 Lark 域名为 `open.larksuite.com` |
| **企业微信（群机器人）** | 群聊 → 右上角 → 群机器人（新版叫「消息推送」）→ 添加 → 复制 Webhook（`https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=xxx`） | 无加签，key 即凭证（别泄露）。**20 条/分钟**（超出 `errcode 45009`）；单条文本 ≤ 2048 字节，超长自动截断 |
| **企业微信（应用消息）** | 管理后台 → 应用与小程序 → 应用 → **自建**：取 `AgentId` + `Secret`；企业 ID（corpid）在「我的企业」页。填四个框：企业 ID / Secret / AgentId / 接收成员 userid（默认 `@all`，多人用 `\|` 分隔） | 走 `gettoken` + `message/send`（与 falcon-cert 里的 `services/sms.go` 同一路径）。两个必踩坑：① 应用详情页的**企业可信 IP** 必须包含服务器公网 IP，否则 `60020`（配完约 1 分钟生效）；② 接收人 userid 必须在应用**可见范围**内，否则 `81013`，或 errcode=0 但带 `invaliduser`（会回显在测试结果里）。access_token 按有效期进程内缓存（提前 5 分钟刷新，40001/40014/42001 自动重取重试），保存设置时会主动清一次缓存 |
| **通用 Webhook** | 自建 relay / 钉钉等其他机器人 | 报文含 `title` `message` `node_name` `kind` `severity` `created_at`，并带 `msgtype` + `text.content`、`msg_type` + `content.text` 兼容字段；响应体里带 `code` / `errcode` 也会拿来判失败 |
| **Telegram** | BotFather 取 token；Chat ID 可用 `@userinfobot` 查询（群为 `-100…`） | 服务器需能访问 `api.telegram.org` |

关键实现细节：

- **飞书与企业微信失败时也返回 HTTP 200**，错误藏在响应体里，因此发送后会解析 `code` / `errcode`（飞书新版 `{"code":0,"msg":"success"}`，旧版 `{"StatusCode":0}`），非 0 一律判失败；
- 失败原因带**中文可操作提示**，例如：`企业微信 45009 — api freq out of limit — 超出频率限制：每个群机器人 20 条/分钟`；
- 推送失败会作为一条 `NOTIFY`（warning）事件写入「告警中心」（node 列显示 `通知渠道`），不再只落在 `server.log`；同一渠道同一错误码 **10 分钟内只记一次**，避免刷屏；
- 保存时会自动去除地址 / 密钥的尾部空格（多了空格会导致加签默默失败）。

**离线抖动**（境外节点常见）：跨境链路断个 60~90 秒很普遍，宽限期 60s 时告警中心会出现「离线 → 5 秒后恢复」的成对刷屏（一次抖动两条推送）。两层处理：

- **Agent 重连更快**：断线先**立即重试一次**，失败才退避 `0.5 → 1 → 2 → 4 → 8 → 10s` 封顶（加最多 1/3 随机抖动，最坏 14s），并且**会话撑过 30s 就把退避归零**。旧实现退避封顶 30s 且永不归零，跑久了每次抖动都要等 30s（加抖动最长 45s）才重试，等于把恢复时间拖过离线宽限期。
- **服务端重启不再补发**：离线状态原本只在内存里，进程一重启就归零，于是早已离线的节点会被补一对通知（一次重启实测补了 8 条，其中一条写着「已连续 559 秒未收到心跳」）。现在启动时按 `last_seen` 把它们标成「已告警」，只有真正的「上线后又断开」才会推。
- **`last_seen` 跟心跳走**：库里这个字段原本只在「连接建立」时写一次，节点连续在线几小时后它就严重过期。服务端一重启，快照拿这个过期值把健康节点判成「已连续 559 秒未收到心跳」，还会顺带补发离线 + 恢复。现在 `flushRawMetrics` 顺手把心跳落库（最快 30s 一次），重启后的判断才准。
- **宽限期调到 120s**：跨境为主的部署建议在「告警中心 → 告警规则」里调大。面板会先显示 `unstable`（黄），只是不那么快推送；代价是真宕机晚 60 秒收到通知。想彻底不刷屏还可以再做「抖动抑制」（短暂恢复只记一条 jitter 事件、不推送）。

排版（默认**逐行字段 + emoji**，一行一个值；类型和开关在「告警中心 → 通知通道」顶部）：

```text
💾 磁盘容量超阈值 · 官网

👤 节点: 官网
📢 详情: 磁盘 /data 使用率 93.7% 超过阈值 90%（连续 3 次）
🚨 状态: 严重

🕐 时间: 2026-12-20 11:41:07
🔗 面板: https://your.domain/pulse/nodes/7
📮 来源: falconPulse
```

| 通道 | 报文格式 | 排版 |
| :--- | :--- | :--- |
| 企业微信应用消息 | `text`（默认）/ `news` / `markdown` 三选一 | 默认就是上面那种逐行文本（微信、企业微信都能看）；`news` 是整卡可点的图文卡片（微信里也能看）；`markdown` 排版最强（详情与状态橙红、已恢复绿色）但只有企业微信 App 认 |
| 企业微信群机器人 | `text` | **始终纯文本**：markdown 消息里 @ 成员不生效，这条通道就是用来 @ 值班群的 |
| 飞书 | `post` 富文本 | title 承载级别，正文逐行 + 可点链接（富文本本身没有颜色能力，所以用 emoji 表达级别） |
| Telegram | `HTML` | 加粗标题与节点名、斜体时间、可点链接 |
| 通用 Webhook | JSON | 结构化字段原样给出，自建中转自行渲染 |

三条平台限制：微信端（微信插件 / 微工作台）**只渲染纯文本与图文卡片**，发 markdown 在微信里就是一句「暂不支持此消息类型，请在企业微信中查看」；企业微信 markdown 上限 **2048 字节**（超长会在正文里自动截断，不会整条被拒）、markdown 消息**不支持 @ 成员**（`mentioned_list` 只对 text 生效）、**微信客户端（微工作台）不渲染 markdown** —— 主要在手机微信里看通知就把富文本关掉。富文本被平台以业务错误（`errcode` / `code` 非 0）拒掉时会自动改用纯文本重发一次；传输层超时或断连不重发，避免重复告警，结果里会写明「已退回纯文本」。富文本正文末尾固定留 `falconPulse` 字样，这样飞书机器人配「自定义关键词」时不会被 19024 拦下。

**面板外链** `notify_panel_url`：填 `https://你的域名/pulse` 后消息末尾带「打开监控面板」，带节点的告警直达该节点详情页（留空则不带链接，结尾多余的 `/` 会自动去掉）。

接口（仅 admin）：`POST /api/notify/test`，body `{"channel":"feishu|wecom|wecom_app|webhook|telegram", …}`；除 `channel` 外均为可选覆盖项（传空字串表示清空）：`url` / `secret`（飞书）、`corp_id` / `corp_secret` / `agent_id` / `to_user`（企业微信应用消息）、`token` / `chat_id`（Telegram）、`rich_text` / `panel_url`（排版，对所有通道生效）；返回 `{"ok":true|false,"code":"60020","detail":"…","rich_text":true}`。只允许 `http` / `https` 地址。

排查顺序建议：先点「发送测试」→ 看 detail 里的错误码 → 再去群里确认机器人安全设置。以前“配了但收不到”基本都卡在飞书的加签 / 关键词上。

## Agent 版本与手动升级

版本号写在仓库根目录的 `VERSION` 文件里（单一来源，`make version` 查看），没走 `git describe`：发版号由你手工控制，不随分支漂。
`make build` 通过 `-ldflags -X` 把版本号与构建时间注入 Server 和 Agent，Agent 连接时随 `hello` 上报，界面因此能显出每台机器的版本。

| 项目 | 位置 / 命令 |
| :--- | :--- |
| 版本来源 | 根目录 `VERSION` 文件（`make version` 查看） |
| 发布产物 | `make build-agents` → `data/bin/falconpulse-agent-linux-{amd64,arm64}` + `manifest.json` |
| 版本清单 | `data/bin/manifest.json`（版本号、构建时间、协议版本；sha256 由服务端按磁盘内容实时计算，清单过期也不会校验错） |
| 查询接口 | `GET {base}/api/agent/releases`（界面据此判断“可升级”） |
| 下发接口 | `POST {base}/api/nodes/{id}/upgrade`、`POST {base}/api/agent/upgrade-all`（仅 admin） |
| 节点自查 | `falconpulse-agent -print-version` |
| 手动回滚 | `falconpulse-agent -rollback` 后用 systemd / 安装命令重启进程 |
| GitHub 兜底 | 系统设置 → 采集与网络 → 「Agent 升级的 GitHub 兜底仓库」（`agent_github_repo`，默认 `gebaolei/FalconPulse`，留空 = 只从自己服务器下载） |

升级流程（**一步都不是自动的**）：

1. 看板 / 表格 / 节点详情显示 Agent 版本：已是最新（默认色）/ 落后（橙色，带「升级」按钮）/ `旧版`（不上报版本的早期 Agent）。**判定看版本与构建时间两件事**：版本落后要升；版本号没变、但服务器上的二进制是更新编译的（平时改代码没 bump `VERSION` 就属于这种），也会给出升级按钮（详情页按钮写成「重刷新构建」）。
2. 点「升级」（单节点）或「升级全部 (N)」（逐个下发、间隔 5 秒，避免所有机器同时拉二进制打爆出口）。服务端只给站内路径 `/downloads/falconpulse-agent-<os>-<arch>`，由 Agent 用自己的 `-server` 基址拼接——内网直连和走反代域名都不会拼错；同时带上同一个 Release 资产的 GitHub 地址当兜底。
   同节点重复点会被拒（`409`：「该节点已有一次升级在进行中……已等待 X 分 Y 秒」）—— 跨境机器拉 6.8MB 本来就要几分钟到几十分钟，那不是卡死。
3. Agent 在自己机器上按 **自己服务器 → GitHub Release → 自己服务器（不设熔断）** 的顺序下载：境内拉自己服务器是 MB/s 级，第一发就中；境外拉国内服务器实测只有 2~8KB/s（6.8MB 要 4~7 分钟），20 秒内平均速度低于 50KB/s 就换 GitHub CDN（那边是 MB/s 级）。三段上限 2 / 4 / 20 分钟，加起来仍在服务端 30 分钟确认窗口内。
   sha256 **始终按服务端清单校验**：GitHub 上的资产和清单对不上时（比如 `data/bin` 是本地编译的）自动换回服务端，不会装错包。
4. 拿到之后：校验 sha256 + 大小 → 同目录 rename 备份 `xxx.bak` → 替换 → 重启（systemd 托管时直接退出等 `Restart=always` 拉起，`nohup` / 前台跑时用 `execve` 自举）。
5. 服务端等“节点重连后上报的版本与构建时间 = 目标”，**30 分钟**内确认即成功（成功只落库、不推 IM）；超时只是没能确认，会推 IM 并写一条带排查提示的 warning 事件，不做第二次下发、也不自动回滚。

失败与安全性：

- 下载中断、大小不符、sha256 不符、架构不符、目录无写权限 → **不覆盖正在运行的二进制**，旧版本继续采集，本次升级判定失败（可在界面重点一次）。
- 替换失败会把 `.bak` 放回原位，不会出现“机器上没有可执行的 Agent”；磁盘上只保留最近一个备份。
- 升级期间该节点的离线告警会被抑制（进程必然重启几十秒），不刷群。
- 所有来源都失败才判失败，Agent 日志会把每个来源的失败原因逐条列出来（`太慢：N 秒只下了 X 字节` / `sha256 校验失败` / `超过 4m0s 还没下完`），一眼看出是链路问题还是包不对。
- 境外机器嫌界面一键升级慢，可以直接用安装命令重装一次（`install.sh` 会自己优先挑 GitHub），之后界面升级也就快了：

  ```bash
  curl -fsSL https://<domain>/pulse/install.sh | sudo bash -s -- <NODE_TOKEN>
  ```
- 不会自动降级：节点上报版本比服务器发布的新时不下发；版本与构建时间完全一致时也不下发。
- 版本号或构建时间缺一方时宁可什么都不做（直接 `go build` 的产物没注入版本，界面会提示走一键安装命令）。
- `Makefile` 里的 `BUILD_TIME` 只展开一次，保证同一次 `make build` 产出的二进制与 `manifest.json` 时间戳一致，不会出现“同版本伪落后”。
- 手动回滚：`sudo /opt/falconpulse/falconpulse-agent -rollback && sudo systemctl restart falconpulse-agent`。

**旧版 Agent 的首次升级仍需重装**：协议版本 2 之前的 Agent 既不上报版本、也不认识 `upgrade` 指令，界面上显示为 `旧版` 且没有升级按钮。这类节点请在机器上重跑一次一键安装命令（节点卡片 / 详情页里可复制命令），之后就能在界面上点升级了。

`data/bin` 可以手动放别人编译的二进制：版本号取 `manifest.json`（没有则退回当前编译版本），sha256 按磁盘内容现算。下载端点 `{base}/downloads/<file>` 是公开的（只有二进制，不含凭据）。

## 环境变量

| 变量 | 默认值 | 说明 |
| :--- | :--- | :--- |
| `FP_ADDR` | `:8080` | Server 监听地址 |
| `FP_DB` | `./data/falconpulse.db` | SQLite 数据库路径 |
| `FP_BASE_PATH` | `/pulse` | 统一 URL 前缀（UI / API / install.sh / downloads 全部生效）；置空或 `/` 则挂到根路径 |
| `FP_ADMIN_USER` | `admin` | 初始管理员用户名 |
| `FP_ADMIN_PASS` | `admin123` | 初始管理员密码 |
| `FP_BIN_DIR` | `./data/bin` | Agent 二进制下载目录 |
| `FP_SELF_MONITOR` | `true` | 是否开启服务端内置本机自监控 |
| `FP_SELF_NAME` | 本机 hostname | 内置自监控节点的默认显示名称 |
| `FP_PUBLIC_IP_URL` | 空 | **Agent** 专用：公网 IP 探测地址，留空则按内置候选列表逐个试（对应 `-public-ip-url`） |

## 公网 IP 探测（可选）

节点的公网 IP 优先取反向代理透传的真实 IP（`CF-Connecting-IP` / `X-Real-IP` / `X-Forwarded-For`）；取不到时才会低频外呼探测（成功后缓存 6 小时）。

- **候选源按顺序逐个试**：`api.ipify.org` → `ipv4.icanhazip.com` → `ipinfo.io/ip` → `myip.ipip.net`，谁先返回合法地址就用谁。国内机器上 `api.ipify.org` 经常直接连不通，会自动落到后面的源，**不用配置**。
- 想用自己的服务：系统设置 → 采集与网络（`/pulse/settings?section=network`）里的「公网 IP 探测地址」，填了排第一（比如内网自建的 `http://10.0.0.5/ip`）；旁边的开关可以彻底关闭外呼。**这两项都要重启服务才生效。** Agent 侧对应 `-public-ip-url` / `FP_PUBLIC_IP_URL` 与 `-probe-public-ip=false`。
- 只认公网单播地址：响应里的私网 / 回环 / 链路本地地址会被拒掉（内网里某些源会回 `10.x`）；`当前 IP：1.2.3.4 来自：…` 这类混排文本也能识别。
- 成本控制：单源 2.5s、整轮 7s 封顶；全部失败时不会每个采集周期重试，10 分钟后才再试一轮（否则会变成每 2 秒白打一次外网）。

## Nginx 反向代理（前缀共存 + WebSocket）

```nginx
# 关键：proxy_pass 末尾【不带】斜杠，保留 /pulse 前缀原样转发，因此无需任何 rewrite
location /pulse/ {
    proxy_pass http://127.0.0.1:8080;
    proxy_http_version 1.1;
    proxy_set_header Host $host;
    proxy_set_header X-Real-IP $remote_addr;
    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
    proxy_set_header X-Forwarded-Proto $scheme;
    proxy_set_header Upgrade $http_upgrade;
    proxy_set_header Connection "upgrade";
    proxy_read_timeout 3600s;
    proxy_send_timeout 3600s;
}
```

> ⚠️ 若把 `proxy_pass` 写成 `http://127.0.0.1:8080/;`（末尾带斜杠），nginx 会剥掉 `/pulse` 前缀，而本版本不回读 `X-Forwarded-Prefix`，会导致 SPA 路由与 API 全部失配。
>
> 独占域名 / 子域名时更简单的写法：`FP_BASE_PATH=` 挂到根路径，然后 `location / { proxy_pass http://127.0.0.1:8080; ... }`。

## 持续集成与发版（GitHub Actions）

预编译二进制：<https://github.com/gebaolei/FalconPulse/releases>（Linux amd64 / arm64，`make dist` 同一套产物）。

`.github/workflows/build.yml` 干两件事：

| 触发 | 做什么 |
| :--- | :--- |
| push 到 `main` / 提 PR | gofmt 检查 → `go vet` → `go test -race ./...` → 前端 `check` + `build` → `make dist` → 校验 sha256 → **冒烟：直接拿产物二进制起服务**，验证内置 UI / `install.sh` / releases 接口都在；产物作为 Artifacts 保留 7 天 |
| 推 `v*` tag | 上面全跑一遍后，用 tag 里的版本号重新构建，并自动创建 GitHub Release：`falconpulse-server-linux-{amd64,arm64}`、`falconpulse-agent-linux-{amd64,arm64}`、`manifest.json`、`sha256sums.txt` |

发版只有两步：

```bash
# 1. 版本号写进 VERSION 并提交（tag 与文件不一致时，Action 会在运行摘要里提醒）
echo 0.6.0 > VERSION && git commit -am "chore: v0.6.0"
# 2. 打 tag 推送 → Actions 自动构建并发布
git tag v0.6.0 && git push origin main --tags
```

- 版本号以 tag 为准（workflow 会传 `make dist VERSION=<tag>`）；tag 带 `-rc1` 这类后缀时自动标成预发布。
- Release 里的 `manifest.json` 与两个 Agent 二进制直接放进 Server 的 `data/bin/`，界面就会出现「升级」按钮（见上面「Agent 版本与手动升级」）。
- 只用官方 action（checkout / setup-go / setup-node / upload-artifact）加 Runner 自带的 `gh`，不引入第三方发布 action。
- **tag 上的运行只用 tag 那个提交里的 `build.yml`**。刚改完 workflow 就重推 tag 是不够的，得让 tag 指向改完的提交：`git tag -f -a v0.6.0 && git push origin --delete v0.6.0 && git push origin v0.6.0`。
- Go 步骤必须在前端构建之后：`cmd/server` 里是 `//go:embed all:dist`，没有 `cmd/server/dist` 时 `go build` / `go vet` / `go test` 会直接报 `pattern all:dist: no matching files found`（workflow 里已按这个顺序排，本地同理：先 `make web`，或者直接 `make build` / `make dist`）。
- 本地想要同样的产物：`make dist`（或 `make dist VERSION=0.6.0 BUILD_TIME=2026-01-01T00:00:00Z`）。

## 开源协议

[MIT](LICENSE) —— 随便用、随便改、可以闭源商用，保留版权声明即可。

```
Copyright (c) 2026 gebaolei
```

依赖也都以宽松许可为主（Vue / Vue Router / Vite / Tailwind 为 MIT，ECharts / TypeScript 为 Apache-2.0，
gorilla/websocket、golang.org/x/crypto、modernc.org/sqlite 等为 BSD / MIT 类），与 MIT 兼容，不影响闭源商用。
发布前想逐个核对依赖版本：

```bash
go list -m all                  # Go 依赖与版本
npm --prefix web ls --depth=0   # 前端依赖与版本
```

数据与隐私：本工具不向外部上报任何指标。只有三处主动出网——通知推送（你配的飞书 / 企业微信 / Telegram）、
可选的公网 IP 探测（内置四个候选源逐个试，全不通会自动换；可在系统设置里关掉或换成自己的地址）、Agent 升级时从你自己服务器下载二进制。
