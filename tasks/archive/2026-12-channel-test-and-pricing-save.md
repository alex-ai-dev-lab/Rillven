# 渠道测试与模型定价保存修复

状态：已发布并部署。完成日期：2026-12-05。

基线为本地 `0891fa97818dacc9fc25bc8e7f5f09bbc33d49a7` 和远端
`01ca1ffeb636ae00eb179974ebfeb71eff32bc7a`。上一轮复审与本轮修复一并进入远端 `main`。

- 渠道管理的模型测试弹窗默认开启流式。手动调用 `GET /api/channel/test/:id` 时，
  显式 `stream=false` 优先。未传参数的全量测试和自动调度继续读取现有 `stream_mode`
  配置。端点能否流式仍由后端判断，嵌入、重排和同步图像端点使用非流式。
  常规渠道测试复用实际 HTTP 转发的协议转换、出站请求头与 `install_id` 替换。
  按渠道配置处理合成客户端请求头的透传和占位符，全局请求头规则仍尊重「渠道测试也套用」开关。
  管理端请求头、令牌和 Cookie 与测试请求隔离。内部 compaction 保留独立路径，常规测试不进入原生
  Responses WebSocket、不扣费、不创建账本记录。
- 标题栏的单模型保存只提交目标模型，整页保存入口独立。单模型保存用打开编辑器时
  读取的价格检查同一模型冲突，保留其他模型配置和当前页面未提交的草稿。

## 本地验收

已在本地完成 98 个 Go 目录的测试、vet、构建、格式和 JSON 边界检查，以及 Go 模块
完整性、发布身份测试（4 项）和 actionlint 1.7.12。独立执行 controller 全套和
定向的 controller、model、router 竞态检查通过。以本地模拟上游对比实际 HTTP
转发和渠道测试，覆盖原生 Responses、Chat 和 Claude Messages 协议转换。原生
Responses JSON 完整匹配；兼容转换另行核对各请求生成的缓存键。常规请求计费，
渠道测试不扣余额且不创建账本记录。交互入口的 Anthropic 模拟上游验证了合成请求头的正则透传、
占位符替换，以及管理员元数据隔离。渠道测试与出站规则的定向竞态检查连续通过 3 轮。
未验证真实图像编辑或第三方 SDK 通道。

本地前端 243 个测试通过，类型、语义 lint、构建和变更文件的 ESLint、版权、格式
检查通过。实际浏览器和独立本地服务验证了测试弹窗默认流式、显式关闭、重开恢复默认、
嵌入关闭流式，以及定价的零值、单模型保存、其他草稿独立、后台刷新后的冲突、
更名暂存和窄屏保存。既有价格与恢复浏览器脚本 10 项通过，无页面错误。

## Actions 和源码 Release

首轮 [Actions 47515441071](https://github.com/alex-ai-dev-lab/Rillven/actions/runs/47515441071)
在 `61c48def42df` 通过 Go、前端、四版本数据库和
Secondary Surfaces 浏览器检查。Settings Wave 2 脚本仍寻找旧的整页保存按钮，
点击超时，工作流因此跳过镜像和发布。修订只更新该脚本的两个按钮定位；本地完整
Settings Wave 2 已通过，保留无效 JSON 不提交和有效整页保存的验证。四版本数据库
证据均包含定价选项事务更新和账号路由回归实际通过的记录。

第二轮 [Actions 47516395393](https://github.com/alex-ai-dev-lab/Rillven/actions/runs/47516395393)
在 `478fa425a7b1` 通过两套浏览器和四版本数据库。质量任务中的 `TestHTTPSResponsesSSEFlushAndCancel`
出现一次第二帧释放前流已结束，镜像和发布被跳过。定向检查 275 次普通运行、40 次竞态运行及一次
完整 Windows controller 测试通过。另做 10 轮同进程 controller 诊断，发现渠道故障切换、空流计费和
WebSocket 限额的重复运行状态问题，未复现该 HTTPS 失败。HTTPS 用例保留，单次失败的根因未确定。

最终源码 `c5d509d276473a55c8ded6cca1d014a6beb450ed` 已推送 `main`。
[Actions 47523962851](https://github.com/alex-ai-dev-lab/Rillven/actions/runs/47523962851)
的 11 个任务全部通过，包括质量、发布身份、两套真实后端浏览器、MySQL 5.7/8.4、
PostgreSQL 9.6/16、amd64/arm64 镜像构建和发布。公开源码预发行已发布，Git 标签指向该 SHA，
产品版本为 v1.6.0。[源码 Release](https://github.com/alex-ai-dev-lab/Rillven/releases/tag/rillven-build-c5d509d27647-47523962851)

从公开 Release 完整下载 13 个附件并逐一校验文件大小及 SHA256，清单条目与 GitHub API 的摘要一致。

| 镜像归档 | GitHub 公布的 SHA256 |
| --- | --- |
| Linux amd64 | `d91ae62710919b1799a0288fd7e82559dd898be6f0f9c2050626a0f4cbbb9d9b` |
| Linux arm64 | `ecf2f6fdba20173bc25e7857e8b13471d5b96f6244216133c34c0ef0b5e0345f` |

## 隔离部署验收

服务器代理下载在首个 2 MiB 分段连续超时三次，随后通过 SFTP 传输已校验的 Linux amd64
镜像归档。服务器复验全部 44,674,328 字节的 SHA256，核对 OCI manifest `6000ee322cf4…`
与加载后的 Docker config `fc11fccb1423…`。

候选实例使用生产 SQLite 一致性快照，`quick_check` 和 20 项迁移记录通过检查。私有 HTTPS
通过证书校验；7 个新版入口资源和 9 个旧版资源通过检查，旧版资源按字节核对摘要。共保留
3,629 个历史资源文件，其中补入 3 个原先未留存的切换前版本资源。

候选镜像上，Chromium 验证零定价可单独保存且保留另一模型的值，也验证独立的整页保存。
渠道测试弹窗默认勾选流式，手动取消可发非流式请求。本地模拟上游核对了普通客户端与渠道测试的
解析结果、渠道和全局请求头规则，并确认原生 Responses 请求使用配置的 `install_id`。

## 生产切换

2026-12-05 13:37:02.424 UTC 向旧实例发出 SIGTERM。后台任务排空及最后一次 outbox 刷新至
13:42:32.425 耗尽原有退出期限，旧实例于 13:42:32.604 以退出码 0 结束。新容器于
13:42:36.841 启动，`:1443` 于 13:42:37.530 就绪。公网从最后一次旧实例探测成功至新实例
首次成功间隔 335.761 秒，990 次探测中 897 次连接遭拒。本机直连间隔 335.760 秒，1,012 次
探测中 917 次遭拒。拒绝均发生在切换间隔内；该次切换发生了约 5 分 36 秒的入口中断。

生产 `rillven:sha-c5d509d27647` 严格 TLS 校验通过，容器健康、重启 0 次，生产数据仅由该实例
读写挂载。切换前后 users/tokens/channels/options/schema_migrations 分别为 21/65/114/86/20。
SQLite `quick_check` 通过，未处理的 outbox 项为 0。服务目录的 `.env` 与 Compose 已同步到
新项目及镜像，旧服务保留以供回退。

工作站严格 TLS 访问公网 `/healthz`、`/api/status`、`/sign-in` 均成功。公网 9 个旧版资源的字节
摘要匹配，Chromium 新开会话加载了登录页和 7 个新版入口资源，共 13 个公网静态请求成功，页面
错误为 0。单模型保存和渠道测试请求内容由隔离候选实例验收。

现场证据保留在服务器的
`/home/ken/services/new-api/releases/rillven-build-c5d509d27647-47523962851/`。
