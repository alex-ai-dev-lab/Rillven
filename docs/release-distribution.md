# Releases 镜像分发

Rillven 仅在 [GitHub Releases](https://github.com/alex-ai-dev-lab/Rillven/releases)
发布构建产物。主分支、产品标签和手动构建都先通过统一检查，不再向 GHCR 发布。
完整的首次安装命令见 [README](../README.md#快速部署)。

## 下载与校验

以下为 Rillven 新构建命名；历史 `renewapi-*` 标签、镜像和附件保留原名。
仓库改名不改变附件内容，选择历史版本时使用该版本随附的配置及文件名。

每次发布包含：

- `rillven-<镜像标签>-linux-amd64.tar.gz`、`rillven-<镜像标签>-linux-arm64.tar.gz`。
- `CHECKSUMS.txt`、`build-info.json` 和两个架构的 `image-linux-<架构>.json`。
- `compose.yaml`、`docker-compose.yml`、`default.env.example`。
- `RELEASE_NOTES.md`、页面检查、设置检查和数据库验证的三个 QA 证据包。

在同一目录保存选定架构的镜像、校验和及配置文件，全部取自同一个 Release。
`IMAGE_ARCHIVE` 设置为实际下载的镜像文件名，校验成功后再导入：

```bash
sha256sum --ignore-missing -c CHECKSUMS.txt && docker load -i "$IMAGE_ARCHIVE"
```

`--ignore-missing` 允许只下载一个架构，仍会校验目录内已下载的配置和镜像。
`build-info.json` 记录源码 SHA、本地镜像标签、产品版本和 Actions 运行编号；
环境示例已固定该 Release 的 `RILLVEN_IMAGE`。Compose 使用 `pull_policy: never`，
未导入镜像时会直接失败。

镜像身份检查须区分 OCI manifest digest 与镜像 config digest：containerd 镜像存储
与经典 Docker 存储导入同一归档时，`docker image inspect .Id` 可能分别报告前者和
后者。若发布记录与本机 ID 不同，应先验证归档 SHA256，再核对 manifest 对 config
的引用、config 摘要与本机 ID、RootFS、版本标签及源码 SHA 的完整对应关系；不能仅
凭 ID 字符串不同判定镜像被替换，也不能跳过身份校验或覆盖发布附件。

首次安装设置随机 `SESSION_SECRET`，先执行数据库迁移，再启动服务。
已有安装保留原 `.env`、挂载目录及数据库，按[部署说明](deploy.md)完成备份、
迁移和切换。发布工作流不会部署服务器。

## 检查与发布入口

[build-release.yml](../.github/workflows/build-release.yml) 是唯一发布入口。
它运行 Go 测试、竞态检查、vet/build、默认前端测试与类型检查、默认前端构建、
MySQL 5.7/8.4、PostgreSQL 9.6/16 和两组实际浏览器检查。
全部通过后，在两个原生架构 runner 构建镜像并验证镜像身份及数据库迁移。
本地附件先通过完整性检查，再上传草稿；下载复验后才公开。

发布任务在仓库根运行 [离线验包器](../scripts/verify-release-assets.mjs)。
它按工作流声明的源码、版本、镜像和运行编号核对 12 个非空附件与
`CHECKSUMS.txt` 的一一对应、逐文件 SHA-256、两个平台的镜像描述和环境模板。
草稿下载的清单必须与本次上传前固定的清单完全一致。已公开的同一标签只读复验：
要求同一提交、产品版本和镜像名，允许保留原运行编号与原归档字节。
状态或标签来源无法确认时停止，不移动标签，不修补已公开附件。

以上检查针对完整发布目录，不改变终端用户仅下载单一架构的步骤；它不会解包
验证镜像和 QA 内容，也不替代原生架构的容器测试。离线回归无需发布令牌：
`node --test scripts/release-metadata.test.mjs scripts/verify-release-assets.test.mjs`。
Linux 上的流程测试另需 Bash 和 jq，发布命令只调用本地替身。

| 触发方式 | 发布结果 |
| --- | --- |
| 推送 `main` | `rillven-build-<SHA 前 12 位>-<运行编号>` 源码预发行包。 |
| 推送 `rillven-vX.Y.Z-rc.N` | 与 `VERSION` 一致的产品预发行版。 |
| 推送 `rillven-vX.Y.Z` | 与 `VERSION` 一致的正式版，可成为最新正式发布。 |
| 手动运行 | 默认使用源码构建身份；自定义 Release 标签须以 `rillven-build-` 或 `rillven-source-` 开头。 |

上游原始 `v*` 标签不触发产品发布。源码构建不会成为最新正式版，应从 Releases
列表选择，不能依赖 `/releases/latest` 获取最近一次源码构建。
手动运行可用 `expected_sha` 校验源码、`base_sha` 指定完整改动范围；
`image_tag` 不能使用 `edge`、`rc`、`latest` 等保留名称。

产品版本、源码 SHA、构建时间和构建渠道分别记录。已发布附件不可覆盖，
既有 Git 标签不可移动；重跑已公开的 Release 只验证原附件。
历史产物及标签清理须有用户明确授权，具体规则见 [ADR-010](decisions/010-releases-only-distribution.md)
和 [首次正式发布](decisions/013-stable-release-cleanup.md)。
本地构建使用 [local-build 脚本](docker.md)的加载模式；部署助手只使用服务器已导入的镜像。
