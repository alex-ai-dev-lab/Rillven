# 2026-12 上游与同类网关复审

基线为主分支 `01ca1ffeb636ae00eb179974ebfeb71eff32bc7a`。核查时间为 2026-12-05 08:27:17–09:27:30 UTC，共 60 分 13 秒。

按固定源码版本比较了 NewAPI、Sub2API、CLIProxyAPI 等 63 个去重实现仓库。固定源码、对照结果、性能测量口径和待评估候选见[源码对照](../../docs/audits/2026-12-upstream-and-peer-review.md)及[处置表](../../UPSTREAM_PORTS.md)。

## 本地验证

- 按发布工作流的列表检查 98 个 Git 跟踪 Go 包目录，`go test -count=1`、`go vet`、`go build` 均通过。工作流规定的 TLS、控制器和协议适配器 race 检查，加上本次修改涉及的扫描器、Claude 结算与转换、错误处理、账号路由和正常目录请求的 race 检查均通过。
- 242 项 Bun 测试、类型检查、语义 lint、变更文件 ESLint/Prettier/版权检查、冻结锁文件安装及前端生产构建通过。
- Playwright Chromium 连接本地编译的 Go 应用、一次性 SQLite 和合成 HTTP 上游。三个标签页完成 A→B→A 登录，A 成功流式应答恢复、B 普通请求及参数独立、未归属旧记录未加载、模型/分组/聊天请求头为当前账号，且切换后两种旧请求的上游连接均关闭。三页未记录页面或控制台错误。首次脚本使用超出长度的测试账号、从没有页脚的页面验证旧页脚以及未给 B 充值，分别修正测试条件；最终测试使用真实路由和认证。
- `go mod verify` 通过。Windows Git 把模块文件工作区换行为 CRLF，原始 `go mod tidy -diff` 因此打印换行差异；将模块文件复制为 Git 索引的 LF 格式后，`go mod tidy -diff -modfile` 无改动。变更的 `gofmt`、JSON 边界检查和 `actionlint` 通过。
- 额外的整包 `go test -race -count=1 ./service` 默认环境运行超过 60 秒后，基线与修改后的代码均有同样的 17 条任务计费测试报告 SQLite `no such table: users`。测试使用的单连接内存库受默认 60 秒连接寿命影响。仅针对本地测试设置 `SQL_MAX_LIFETIME=0` 后，修改后的整包 race 检查通过（94.9 秒）；生产配置和测试代码不调整。
- SQLite 实际迁移及账本等本地测试通过；限流槽测试使用 miniredis。常规 `/v1/responses` 的 429 后切换到 SSE、Anthropic `/v1/models` 的空和非空游标、Claude/OpenAI 转换和计量、旧成功与账号路由快照均做了定向回归。启用本地四版本外部数据库矩阵所需的 Docker、数据库客户端/服务和 WSL 发行版不在本机；未验收真实 Redis、生产渠道或 GitHub Actions 发布门禁。

本次交付本地 `main` 源码。GitHub 的 `main` 推送会启动预发行构建和上传；本轮未推送、发布或部署。
