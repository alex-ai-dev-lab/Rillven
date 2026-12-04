# 部署

镜像仅通过 [GitHub Releases](https://github.com/alex-ai-dev-lab/Rillven/releases)
分发。先按 [Releases 分发说明](release-distribution.md) 下载、校验并在服务器
运行 `docker load`，再使用该 Release 对应的 `RILLVEN_IMAGE`。

`SQL_DSN` 为空时使用 SQLite，Compose 保留 `/data`、`/app/logs`、`/app/public`
三个挂载目录。已有安装保留原配置和数据，在切换前完成与当前数据库对应的
备份及迁移验证。

## 首次安装与数据库初始化

完整下载和配置命令见 [README](../README.md#快速部署)。在保存了 `.env` 与
`compose.yaml` 的部署目录中，先初始化数据库，再启动服务：

```bash
docker compose -f compose.yaml run --rm --no-deps new-api /app/new-api migrate --up
docker compose -f compose.yaml run --rm --no-deps new-api /app/new-api migrate --check
docker compose -f compose.yaml up -d
docker compose -f compose.yaml ps
```

启动过程只检查迁移是否完成，不会自动建表或升级旧结构。镜像入口需要完整
程序路径 `/app/new-api`，不能将 `migrate` 直接作为容器启动命令。
默认访问 `http://服务器地址:3002`，按页面完成管理员初始化。

`.env` 中的变量通过 Compose 的 `environment` 映射传入容器；使用额外环境
参数时，需同步检查 `compose.yaml` 中是否已声明该参数。
`docker-compose.yml` 是单服务兼容入口，仍随 Release 提供；选择一个文件后
始终通过 `-f` 使用同一份配置。

## 原生 HTTPS

设置 `TLS_CERT_FILE` 和 `TLS_KEY_FILE` 后，主服务使用 Go 标准库在原 `PORT`
上提供 HTTPS。两者均为空时继续使用 HTTP；只配置一项、文件不可读、PEM 错误
或证书与私钥不匹配时会明确报错并以非零状态退出。证书在进程启动时加载。

保留公网 `https://router.108848.xyz:1443` 的 `.env` 示例：

```dotenv
RILLVEN_HOST_PORT=1443
PORT=3000
TLS_CERT_FILE=/etc/rillven/tls/fullchain.pem
TLS_KEY_FILE=/etc/rillven/tls/privkey.pem
TLS_HEALTHCHECK_HOST=router.108848.xyz
```

在现有配置旁保存 `compose.https.yaml`，与原 Compose 文件一同使用：

```yaml
services:
  new-api:
    volumes:
      - /etc/ssl/router.108848.xyz:/etc/rillven/tls:ro
    environment:
      TRUSTED_PROXIES: ""
```

```bash
docker compose -f compose.yaml -f compose.https.yaml up -d
docker compose -f compose.yaml -f compose.https.yaml ps
```

该示例映射宿主机 `1443` 到容器 `3000`，证书目录只读挂载。容器运行身份
`PUID`/`PGID` 必须能够遍历目录并读取证书及私钥；保持私钥的最小读取权限。
挂载目录可以跟随续期程序的原子文件替换；若使用跨目录符号链接，还需只读挂载
链接指向的目录。`TLS_HEALTHCHECK_HOST` 必须在证书 SAN 中，健康检查使用
`--cacert` 验证证书并固定连接容器本机，不依赖公网 DNS 或代理。

原生 HTTPS 默认使用 Secure 会话 Cookie，现有 `COOKIE_SECURE` 显式覆盖仍有效。
系统设置中的服务器地址仍应填写完整公网 URL（包括 `:1443`），OAuth/支付回调
使用该地址。HTTP 不会自动跳转到 HTTPS；同一业务端口只提供一种协议。

`TRUSTED_PROXIES` 未设置时保持既有 Gin 代理信任行为。直连公网应按示例显式
置空，以使用 TCP 对端地址并忽略伪造的 `X-Forwarded-For` / `X-Real-IP`。
反向代理部署可以显式填写真实代理 IP/CIDR 的逗号分隔列表；不要填写所有地址。
该配置需在 Compose `environment` 中声明，错误的 IP/CIDR 会阻止启动。

证书续期完成后重启应用加载新证书：

```bash
docker compose -f compose.yaml -f compose.https.yaml restart new-api
```

重启会执行既有优雅退出流程；停止宽限期应覆盖 `SHUTDOWN_TIMEOUT_SECONDS`
和需要排空的请求时间。迁移 Caddy 前还需核对[入口行为差异](reverse-proxy.md#切换到原生-https)。

## 已有安装升级

改名升级沿用部署目录与 Compose 项目名；不要为更名另建数据目录。
`RILLVEN_*` 的非空值优先于旧 `NEWAPI_*`，两者并存时务必更新优先变量。
状态 keyring 改名须整组复制已有密钥；不要重新生成或混用新旧前缀。
原有会话、渠道身份、密文和自定义站点名保持兼容，见 [ADR-024](decisions/024-rillven-rename.md)。

1. 记录当前镜像、Compose 文件、配置与挂载路径，备份数据库及必要文件。
2. 在服务器下载并校验新 Release，导入镜像；保留原 `.env`，只更新所需的
   `RILLVEN_IMAGE` 和明确新增的配置，不覆盖会话密钥或数据目录。
3. 先在隔离的数据库副本验证迁移，再按部署维护窗口或已有切换流程对实际
   数据库执行上方 `migrate --up`、`migrate --check`。
4. 使用同一份 Compose 配置启动新镜像，检查容器健康、页面和实际 API。

数据库发生迁移后的回滚必须同时考虑数据库兼容性，不能只替换镜像标签。

有既有反向代理的部署应先读取实际容器标签、端口和 Compose 项目，不能只依赖
旧连接记录。新容器在独立本机端口预热，通过健康、数据及配置验证后再热切换
上游，并在旧连接排空后停止原容器。对已有浏览器页面，需保留旧哈希静态分包，
避免切换后懒加载失败；代理配置语法应按服务器实际版本验证。

蓝绿实例必须同时使用独立的 Compose project、container name 和本机端口。
只修改容器名称仍会让 `compose up` 重建同一 project/service 的旧实例。
启动前比对旧容器的 `com.docker.compose.project` 标签，显式传入新的 `-p`，
并执行 `docker compose --dry-run ... up`，确认计划不会停止或重建旧容器。
从候选启动之前就持续监测原入口；出现失败立即停止启动操作并恢复旧服务。

SQLite WAL 数据库应使用在线 backup API 制作一致副本，不直接复制运行中的
单个 `.db` 文件。隔离副本的属主须与容器 PUID/PGID 一致。还需检查现有
`VERSION` 环境变量是否覆盖二进制版本，升级时保持其与产品版本一致。
v1.0.0 的实际部署及回退限制见[部署归档](../tasks/archive/2026-10-deploy-v1.0.0.md)。

## 部署助手

如果使用现有 Windows 部署助手，服务器必须已经导入镜像：

```powershell
.\scripts\deploy-server.ps1 -Image $ReleaseImage -Mode local -DryRun
.\scripts\deploy-server.ps1 -Image $ReleaseImage -Mode local
```

`$ReleaseImage` 取自 Release 的 `build-info.json` 或随附环境示例。助手不再
执行镜像拉取；旧 `pull` 模式会明确失败。`tar` 是历史加载模式的兼容名称，
同样要求事先导入镜像，不会上传或下载归档。

已有回滚助手继续使用服务器保留的旧本地镜像。不要在新版本验证和回滚窗口
结束前清除服务器本地镜像、数据库备份或数据卷。发布工作流不会运行部署助手。
