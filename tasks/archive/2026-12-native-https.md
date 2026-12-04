# 原生 HTTPS 实现与部署

Status: complete
Created: 2026-12-03
Completed: 2026-12-04

基线 `main@1c9f5c5`，生产 `rillven:sha-2817712a52ed`，Caddy `:1443` 转发
本机 3030。交付范围为标准库 HTTPS、兼容配置、测试、Actions 镜像和服务器
代理下载后的平滑切换。

配置及兼容约束见 [ADR-026](../../docs/decisions/026-native-https.md)、
[部署说明](../../docs/deploy.md#原生-https)和[入口行为](../../docs/reverse-proxy.md#切换到原生-https)。

## 实现和发布

源码 `4698816ff1c481e1e231c750cac4efd04e3081ad` 已推送 main。
[Actions 47292632205](https://github.com/alex-ai-dev-lab/Rillven/actions/runs/47292632205)
的综合检查、两套浏览器、四版本数据库及双架构构建全部成功。
[源码 Release](https://github.com/alex-ai-dev-lab/Rillven/releases/tag/rillven-build-4698816ff1c4-47292632205)
已发布，产品版本仍为 v1.6.0。

- `main.go` / `server_tls.go` 复用主 `http.Server` 和优雅退出；证书成对加载，
  错误阻止启动，原生 TLS 默认 Secure Cookie，启动日志显示实际协议。
- 增加显式 `TRUSTED_PROXIES`；未设置保留现有行为，公网直连部署使用空值。
- Docker、两套 Compose、环境示例和部署文档支持 HTTPS 及验证证书的健康检查。
- 复用原静态中间件补充 `WEB_ASSETS_DIR` 的历史 `/static/`、`/assets/` 文件。
  探测端点、重复 `/v1` 前缀、SSE 和 HTTP 协议差异见入口说明。

本地 Go 1.25.1 全仓测试、vet、build 和 Linux amd64 构建通过；前端冻结安装、
240 项测试、类型/语义检查和构建通过。Actions 另外通过原生 HTTPS 专项 race。
临时证书测试覆盖 HTTP 兼容、证书链验证、单边/错误/不匹配配置、HTTP/2 和请求
排空；真实 Relay 的本地模拟上游验证 Responses SSE 分段输出及取消、Chat、
Claude Messages 和 Responses WSS。Windows 浏览器验证登录、Secure/HttpOnly/
SameSite Cookie、会话刷新和后台页面；未调用收费上游。

Linux 独立进程验证 HTTP/HTTPS 的 SIGTERM 退出码 0；单边配置、错误 PEM 和
缺失文件均退出 1 且无监听。实际发布镜像在隔离数据库上 migrate --check、
HTTPS 证书、页面、历史资源和退出码 0 验证通过。

## 生产切换

服务器通过本机 3067 HTTP 代理下载 amd64 归档，44,648,220 字节，SHA256
`a27bb2dd17f909e84ca88b04c7b6cb2f7c2866a03d794c9cc6d980f4337c5008`。
整包下载在 20,754,560 字节处超时，保留前缀并按 Content-Range 分段完成续传。
Release digest、CHECKSUMS、源码、Config 和 RootFS 全部验证通过。CI 使用 OCI
manifest ID，服务器使用 config ID；已沿归档 manifest 到 config 验证对应关系：
manifest `4e15eccab0d6cbb37c0f019945a31f69cbd2f125b8be0cfc65b08f42ed7601a6`，
config `3912135b744217b6f36cadab801222146f556850c554b9967be14c7c084944e8`。

在线 SQLite 备份和 quick_check 通过；会话密钥、状态 keyring、生产环境及挂载
保持一致。保留 13 套历史资源中的 3,626 个文件，10 个历史分包逐字节通过，
新旧前端 7 个入口资源哈希相同。候选、隔离和正式实例均使用独立 Compose project。

2026-12-04 08:27:20 UTC 完成原生 HTTPS 接管。新连接先经临时端口转移，Caddy
只移除当前配置中的 :1443 站点及其专属监听设置；正式实例取得端口后移除全部
临时 IPv4/IPv6 规则。Caddy 的 :18443 站点保留。原有 HTTPS 下载持续 104.46 秒、
6,824,901 字节，跨切换后完成并通过摘要校验；该证据是静态传输，不是生产 API SSE。

本机固定地址 TLS / 正常公网 DNS 各 1,224 次探测全部成功，各含 326 次切换后
探测。工作站严格证书校验及公网 Chrome 登录页、13 个静态资源通过。伪造
X-Forwarded-For / X-Real-IP 未被采信，日志保留真实工作站 IP。

正式容器 `rillven-https-live-4698816` 使用 host network、PORT=1443，healthy、
重启 0。证书目录及历史资源只读挂载，生产数据仅由该容器持有写入挂载。
根 docker-compose.yml 和 .env 的镜像、Compose project 已同步。
切换前后 users/tokens/channels/options/schema_migrations 行数分别保持
21/65/114/86/20，migrate --check 和 quick_check 通过。

## 退出与运维

隔离和原生 HTTPS 过渡实例均退出 0。旧 HTTP 实例等待原有 330 秒退出期限，
记录 pooled work 及最后一次 outbox 刷新的 context deadline exceeded 后退出 0，
非 OOM；该旧版任务池问题未在本次改动中修复。退出后持久 outbox 未处理项为 0。

运行配置：`/home/ken/services/new-api/docker-compose.yml`；实际容器配置归档：
`/home/ken/services/new-api/releases/native-https-4698816ff1c4/live.compose.json`。
备份、监测、静态资源和跨切换结果保留在同一 Release 目录，旧镜像和已停止容器保留。
证书续期完成后执行 `docker restart --timeout 360 rillven-https-live-4698816` 加载新文件。
