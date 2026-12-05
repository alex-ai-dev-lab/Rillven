# Changelog

## Unreleased

## v1.7.0 - 2026-12-05

- 渠道测试弹窗默认启用流式，支持关闭。普通渠道测试复用实际 HTTP 转发的协议转换和出站身份准备，不扣费。
- 模型定价编辑器在标题栏提供单模型保存，整页保存独立。单模型保存保留其他模型和未提交草稿，发现当前模型已被修改时提示冲突。
- Playground 聊天记录、配置和参数开关按账号保存，切换账号时取消旧请求。升级前没有账号归属的本地记录不会自动恢复。
- 修复 Claude 纯缓存用量在流回退和结算中被遗漏，以及 Chat 转 Claude 时同一帧的思考与正文丢失。
- 统一 SSE 媒体类型识别，限制非成功上游响应的错误体并确保关闭。在途流的下游阻塞不再被记为上游空闲，暂存路径减少重复分类。
- 修复 Anthropic 模型目录在授权账号没有可用模型时返回 500 的问题；减少内存候选路由对相同渠道设置的重复解析。
- 新增可配置的原生 HTTPS，在原业务端口加载证书和私钥；完善 Secure Cookie、证书验证健康检查、显式代理信任配置及历史静态分包目录支持。
- 新增 per_account 共享订阅账号身份和逐 grant 加密凭据 vault；同账号跨渠道/凭据轮转保持安装身份，成员会话独立，保留旧模式兼容。
- 将固定官方 Codex 的 model-facing ID 生成逻辑适配到 Go，持久保存 UUIDv7 关联和模型窗口分配；统一实际 HTTP/原生 WS/compact/维护出站身份。
- 新增默认 Codex 额度窗口、共享 probe/半开准入、耗尽账号过滤及 multi-key 选号；禁用凭据不参与刷新，迟到结果不能覆盖新额度或 credential。
- 收紧历史前缀、工具/私有引用/affinity 的 owner 和账号校验，保留大整数参数；加入上下文预算和 HTTP/WS owner 范围幂等结果重取，未知结果不重新生成。
- 新增会话删除记录、批量删除、备份恢复前导入及状态重加密接口；显式客户端画像升级保持安装 ID 和线程映射，身份重置独立管理。
- 修复 settlement/reconcile 短锁冲突重试及错误保留、普通请求初始化空指针和 managed timeout 错误交付。源码隔离测试不替代真实账号/生产故障验收，详见账号池验收记录。

## v1.6.0 - 2026-11-15

- 项目改名为 Rillven，仓库迁至 `alex-ai-dev-lab/Rillven`；统一界面、默认名称、CLI、导出文件及后续镜像/发布命名。保留旧配置别名、程序入口、会话/加密标识、历史产物和自定义站点名，详见 ADR-024。
- 修复模型定价编辑器保存按钮不可达、顶部保存漏掉当前编辑的问题；统一保存快照，保留零价格与失败草稿，增加重名保护和重复提交防护。
- 合法 Responses namespace/custom/deferred 工具遇到默认协议无法表达时，按渠道能力回退原生 Responses；malformed 请求和显式端点约束保持严格处理。
- 新增按渠道/凭据持久独立身份、管理预览和版本化修改；统一 HTTP/WS/维护的身份与严格出口策略。
- 新增可选加密托管 Responses 上下文，支持 HTTP/SSE/WS 已知完整历史及工具结果跨渠道恢复；整轮缓冲与既有账本提交协调，重启恢复不重复生成或扣费。
- 新增 OAuth 共享 grant journal、加密刷新结果和配置版本 CAS；可选同账户 FIFO/租约及分层额度冷却，修复迟到成功清除新冷却的问题。
- 新功能启用需要独立状态密钥并按渠道灰度；私有资源、未知旧历史、实时已交付输出及目标自动重压缩的边界见实施文档。

## v1.5.1 - 2026-10-28

- 加密推理历史校验失败时提示新建对话后重试；此类错误不累计渠道或渠道模型失败次数，不触发自动禁用或全局渠道冷却，保留已有兼容故障切换和管理员原始诊断。
- 修复 Claude Messages 请求含 Responses 不支持的扩展字段时被 `SkipRetry` 阻止渠道切换的问题；符合条件的 Anthropic 渠道回退原生 Messages，协议不兼容不污染渠道健康，最终错误返回明确的 400 提示并保留管理员诊断。

## v1.5.0 - 2026-10-17

- 修复 HTTP 客户端重建并发竞态和长窗口限流预算提前清理；并发槽绑定请求并幂等释放，为 Redis 长请求续租，避免故障回退及过期替换时释放其他请求的槽位。
- 优化大请求 RawMessage 深拷贝、Responses 无修改输入/推理内容清理、Claude 工具历史查找，以及本地限流按需存储和空闲清理；保持请求隔离和预留取消语义。
- 为 HTTP/2 长流增加可关闭的连接探活；关闭 HTTP 上游响应前先取消当前请求，减少断连等待，保留失败重试及 WebSocket 会话复用。
- 修复旧 Session 降权失效、请求及视频日志泄漏凭据、Stripe Webhook 失败丢单、报价/折扣/权益不一致和订阅待支付限购竞争；增加订单快照和管理员渠道核实入口。
- 修复跨页误选、服务端状态筛选、历史搜索同步、详情加载覆盖编辑、批量创建部分成功和错误通知/重试/超时；改善浮条布局及额度可访问名称。
- 限制日志删除事务和用户日志计数，合并重复总览聚合、修正全时段趋势及 PostgreSQL 正则参数冲突；减少大请求重复分配、限制上游响应和测试捕获、按需加载语言资源。
- 日志列表改为双向游标，支持前后翻页、历史恢复及筛选重置，旧 API 的深 OFFSET 明确提示改用游标；off 新请求复用既有持久账本恢复，修复异步任务重复扣退。MJ 图片按确认的公开分享契约保留匿名访问。

## v1.4.2 - 2026-10-15

- 统一 SSE 多行 JSON 与 event 类型解析，覆盖流式转发和 Responses/compact 聚合；补齐终态工具调用与参数，修复 Chat 转 Messages 混合输出丢失，保留缓存选项并明确拒绝不能等价转换的参数。
- 修复 Responses 命名空间工具转 Messages 时声明丢失及名称映射缺失；渠道重试前重置转换状态、工具映射和防投毒契约，避免失败尝试污染下一渠道。
- 修复 Responses 自定义工具及客户端操作工具流被误判为空流、混合文本与函数调用时丢失工具，以及 SSE 聚合时调用 ID 错配、自定义输入和完成参数丢失。
- 修复认证布局类名拼接缺少空格导致深色样式失效、Passkey 登录按钮白底白字的问题。

## v1.4.1 - 2026-10-11

- 修复自动生成的 Codex 缓存键超过上游 64 字符限制，避免 `string_above_max_length`；保持用户、渠道、会话隔离与客户端自带缓存键。

## v1.4.0 - 2026-10-11

- 增加独立 Codex 请求规范及转换后参数覆盖：三种文本入口在发送前补全 include、缓存键、instructions 等字段，保留支持的输出上限，并为非流式客户端聚合 SSE 响应。
- 修复 Chat 缓存字段丢失、Claude 工具失败语义与原生扩展字段保留；不支持的跨协议执行/状态字段明确报错，管理员日志记录字段处理动作。
- 模型不存在/不可用、RenewAPI 余额/额度及本地参数错误不再统一显示容量不足；未知上游故障继续隐藏内部详情。
- 恢复渠道模型列的厂商图标，优先 OpenAI/Claude，支持键盘/点击展开；修复切换列可见性后表格行未同步刷新的问题。
- 修复数据看板成功率数字对比度、密钥复制按钮与分组设置图标按钮/内联输入的可访问名称，并校正兑换码创建按钮中文文案。

## v1.3.0 - 2026-10-08

- 增加三种文本端点整流模式：Chat Completions、Responses、Messages 按模型默认端点互转，保留客户端返回格式。
- 直接适配 Messages/Responses 请求，保留混合内容、图片、思考意图、工具历史、并行开关与输出预算。
- 修复首块多工具丢失、Responses 布尔/工具参数解析、跨渠道重试沿用旧转换状态；账务与首语义提交保护继续生效。
- 恢复渠道路由预览，展示实际端点尝试链和管理员真实错误；无候选请求也进入关联日志。

## v1.2.0 - 2026-10-05

- 修复界面语言标记、预设与语义色、默认密度、强制颜色焦点、输入边界与通知主题；完成状态文字色迁移并增加检查规则。
- 图表统一分类配色并增加线型/符号冗余，过期设计验收文档移入历史归档。
- 按授权移除 classic 旧前端及其构建依赖；旧配置自动使用默认前端，常用旧地址保持兼容跳转。

## v1.1.3 - 2026-10-05

- 为状态和分类标签增加独立的明暗文字色，保证小字号标签在画布、卡片、弹窗和选中背景上的可读性；标签文字不再直接使用图表颜色。
- 统一状态标签在主内容区与弹窗中的颜色规则，分组、头像、用量状态及 Codex 配额数值复用文字色。
- 加深浅色预设中过淡的 chart-3/4/5，并提高深色控制台低亮度图表灰阶的可见性，保留图表分类色相和 Canvas 配色。
- 发布门禁新增真实组件 markup 与生产 CSS 的全预设对比度回归。

## v1.1.2 - 2026-10-05

- 修复模型可用性与供应商展示的接口适配，个人资料显示真实密码状态，未知充值/限流数据不再伪装为零或无限。
- 恢复改密码、Passkey 管理和两步验证入口；本人资料更新仅写入显式允许的字段，保留角色、分组、余额和绑定信息。
- 统一侧栏与命令面板的权限过滤，显示任务分组，补齐新账号接入引导、日志标题与充值/订阅命名。
- 管理员套餐页面改用安全合规摘要，配置读取失败不再解释为未确认；模型定价配置仍仅超级管理员可访问。
- 补齐首屏、路由及懒加载弹窗的加载/重试反馈，修复登录对比度、模型广场顶栏重叠、手机页脚、Logo 回退、文档品牌与漏翻译。
- 增加本地一次性数据库的浏览器回归，覆盖密码保存与取消、两步验证、Passkey、权限、明暗/手机布局和资源加载故障。
- 补齐模型缺字段和空可用分组的状态处理、模型目录分类开关一致性、套餐加载/失败时关闭与重试，以及手机导航 Logo 回退；浏览器测试后端不再继承外部数据库连接。

## v1.1.1 - 2026-10-03

- 修复 SnowAPI 样式强制压黑、压白或反色站点 Logo 的问题，首页、侧栏、认证与公共页面均保留配置图片的原色。

## v1.1.0 - 2026-10-03

### SnowAPI 界面

- 默认前端整体采用 SnowAPI 的 Snowflake 首页、Astryx 导航与控制台、表格和弹窗风格，替代此前的 Obsidian 界面。默认明亮；首次加载统一旧配色与布局偏好，保留明暗选择。
- 保留 RenewAPI 的认证、两步验证、找回密码、角色与菜单权限、渠道配置、模型映射 v2 和 CAS 保存规则，以及支付方式、多个订阅和扣费优先级。
- 套餐价格、额度、有效期和权益使用本站真实配置；不启用演示数据、专有邀请码规则、升级抵扣或五小时订阅额度。
- 补齐表格查询失败重试、公告展示、配置深链和管理员真实错误链；保留 New API 与 SnowAPI 来源署名。

### 兼容与修复

- 增加日志多类型与兑换码状态筛选，保持分页总数准确；流向图和账户 Token 汇总直接读取已有消耗记录，并按权限裁剪数据。
- 修复事务内另取数据库连接读取时间导致的 SQLite 订阅购买等待；余额扣减、购买次数限制与失败回滚规则不变。

## v1.0.1 - 2026-10-02

此界面方案已取消，未上线；后续由 v1.1.0 的 SnowAPI 界面替代。保留既有标签及开发记录。

### 界面

- 默认外观改为明亮主题，采用白色内容区、中性浅灰背景和深色主操作；保留手动深色及跟随系统偏好。
- 重做紧凑分组侧栏：清晰分隔、细幅选中标记、折叠图标对齐和账户信息区，移除额外绿色铺底及重复的总览分组标题。
- 首页不再写入固定深色浏览器主题色，主题色跟随当前外观。

## v1.0.0 - 2026-10-02

### 界面与菜单

- 默认前端采用 Obsidian Control 界面，重做首页、认证、控制台、数据分析和管理页面；支持深浅主题、移动端和减少动效偏好。
- 默认首页提供配置驱动的 API 地址、可复制请求示例及请求路径动效，保留自定义 Markdown/URL 内容、注册与文档开关。
- 菜单按接入调试、用量排障、资金账户、模型渠道、用户运营和系统管理分类；角色权限及旧菜单开关继续有效，新分类有独立排序配置。

### 混合模型映射

- 支持多对多直达规则、重复来源与目标、显式启停；优先级数字越大越先尝试，同优先级遵循行顺序。
- 修复新增映射需要点击两次、父组件回显丢失未完成草稿的问题，首次添加立即显示并聚焦。
- 候选切换接入真实转发链路，遵守统一调用预算、流输出与计费边界；日志可查看实际发送模型及规则 ID。
- 旧链式映射保持兼容，升级须显式预览确认；拒绝旧客户端静默覆盖新版规则及并发旧快照覆盖。
- 固定模型参数覆盖和高级 operations 配置保守关闭同渠道候选切换，避免重复调用最终相同的上游模型。详见 [模型映射说明](docs/MODEL_MAPPING.md)。

### 发布

- 首个正式版名称为 `RenewAPI v1.0.0`，产品标签 `renewapi-v1.0.0`，镜像 `renewapi:1.0.0`；通过统一 Actions 检查后分发 amd64/arm64 离线镜像。
- 修复改动文件的 React 状态检查问题与版权头/格式检查冲突；浏览器检查适配新版首页，并保留无截图的功能及可访问性证据。

### 新增

- 请求级渠道 Failover：初始渠道加最多五次备用切换，同一 Channel ID 不重复尝试；继续遵守模型、Enabled、priority 和 weight 规则。
- Channel Test Prompt Profile 管理、每渠道提示词、默认回退和引用拒删；增加默认关闭的“自动测试仅 AutoDisabled”模式。两套前端均可配置。
- 独立 Responses WebSocket Relay，支持逐轮鉴权、限流、计费、lane 隔离、取消、有限历史恢复和连接容量限制。默认 HTTP/SSE 桥接，渠道可启用原生 WS 上游。

### 修复

- 修复没有调用记录时仪表盘遍历空趋势数据崩溃的问题；统计接口统一返回空数组，前端兼容旧接口的 null 集合。
- 首页不再把预设或模拟指标显示为实时数据；展示实际服务状态、版本和启动时间，接口故障时明确提示不可用。
- 首页注册、模型广场、文档和政策入口跟随实际配置；补齐中文文案、示例模型占位符、代码标签页键盘操作和复制失败提示。
- 修复首页深色主题下导航与代码块文字不可读、部分文字对比度不足、重复跳转主内容入口及移动端图示无法键盘滚动。
- 会话校验遇到临时故障保留登录状态并允许重试；列表查询失败保留当前页面；初始化检查失败后不再永久跳过重查。
- 不支持的渠道测试返回正常错误，取消测试会终止上游请求；预检失败不覆盖上游健康和延迟。异常恢复不向客户端泄露内部信息，也不向已提交流追加 JSON。
- 原首字节超时升级为默认 15 秒首语义输出期限；keepalive、response.created 和协议前导不解除超时。提交前暂存失败可安全切换，提交后不拼接其他渠道的输出。
- Relay 客户端和用户错误日志统一 capacity 文案；管理员保留真实错误及完整尝试链，前序失败独立参与健康度判断。清理错误事件额外 debug/metadata，修正 WS 事件关联和真实错误状态记录。
- Anti-Poison 在管理员测试提示词后追加 nonce，保留原测试语义；修复自动测试读取失败后的运行锁与错误恢复边界。
- 修复渠道模型选择器 light/dark 背景和 dialog 打开时 dropdown 自动展开。
- 保留 shadow 已有持久化余额事务；off 退款改为同步原子资金/Token 事务，失败可重试。补齐计费终态幂等、失败补偿、进程恢复和 Failover 成功渠道用量归属。
- Responses 缺失或 null 的 terminal usage 使用内容估算，完整终态输出不会与 delta 重复相加；保留原生显式零及缓存、推理明细。补齐跨协议 usage 请求、工具参数 done 去重与管理员返回模型诊断。

### 配置与兼容

- 新增 `channel-test-prompts:v1` 和 `options-primary-key:v1` 迁移；旧提示词继续回退，旧 Options 配置保留，已有主键无需重建。
- `RELAY_FIRST_BYTE_TIMEOUT` 沿用原配置键；`BILLING_LEDGER_MODE` 默认继续为 shadow，enforce 切换条件和真实数据库验证见 `docs/billing-ledger-enforce.md`。
- 新增 WS 连接容量配置及渠道 `setting.responses_websocket` 开关。`generate:false` 仅预热本地输入；不支持 mid-turn steering，`store=false` 断线后需要完整 input 恢复。详见 `docs/responses-websocket.md`。

## v1.0.0-rc.2 - 2026-08-15

### Changed

- RequestGuard observe workers now start and stop with the server process,
  resize with configuration, and drain through a bounded shutdown path.

### Fixed

- Built-in OAuth and WeChat account binding no longer risks overwriting
  concurrent quota, status, group, or profile updates.
- Editing an existing redemption code in either frontend preserves its exact
  stored quota unless the amount or native quota is intentionally changed.
- Request replay now has regression coverage for concurrent readers,
  multipart bodies, and large disk-backed payloads.
- Async task refunds, concurrent recharge callbacks, and fallback repricing
  are covered by exactly-once billing invariants.

### Security

- Token regeneration and affiliate quota transfer now have isolated per-user
  critical rate limits.
- RequestGuard inspects bounded Responses and Claude tool-result text while
  excluding binary media, and blocked or fail-closed requests stop before
  routing, pricing, billing, channel selection, or upstream dispatch.
- Protected fetches reject redirects from a public URL to a private network
  target before issuing the redirected request.

## v1.0.0-rc.1 - 2026-08-15

### Changed

- Product versions became pure RenewAPI SemVer values; product Git tags use
  the `renewapi-` namespace while upstream raw `v*` tags remain untouched.
- The independent RenewAPI prerelease sequence was established at
  `v1.0.0-rc.1` under the product tag `renewapi-v1.0.0-rc.1`.

Release notes are maintained at the product-version level. Do not copy every
commit into this file; use Git history for implementation detail and record
only user-visible behavior, configuration, compatibility, security, migration,
and breaking changes here.
