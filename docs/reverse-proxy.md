# 长流反向代理

Caddy 2.11.6 代理 RenewAPI 时，应显式处理入站请求体读取期限，避免已上传完成的请求在响应期间被一分钟期限取消。详见 [ADR-019](decisions/019-caddy-long-stream-deadline.md)。以下全局配置应合并进已有全局块，并将监听地址替换为实际入口：

```caddyfile
{
    servers :1443 {
        max_header_size 1MiB
        timeouts {
            read_body_idle -1s
        }
    }
}
```

该指令与版本相关，应用前使用服务器实际二进制执行 `caddy adapt` 和 `caddy validate`；不要向不支持它的旧版直接复制。数值 0 表示采用默认值，负值才会跳过该期限包装。保留响应写入空闲保护；不需要全局关闭其他站点的超时。

反代应立即刷新流，按部署需要保留重载时的连接保护，例如：

```caddyfile
reverse_proxy 127.0.0.1:3023 {
    flush_interval -1
    stream_close_delay 5m
    transport http {
        read_timeout 0
        write_timeout 0
    }
}
```

上游传输期限与入站请求体期限是不同层次，以上 transport 设置不能替代 read_body_idle。变更后对照容器直连、本机 TLS 和公网入口，验证超过 60 秒的真实 SSE 请求收到 Responses 的 response.completed 或 Messages 的 message_stop；仅检查状态接口、HTTP 200 或短工具调用不足以验收长流。

## 切换到原生 HTTPS

原生 HTTPS 配置见[部署说明](deploy.md#原生-https)。主服务保持原来的路由、
认证、SSE 刷新、请求取消和优雅退出；`ReadTimeout` / `WriteTimeout` 继续为 0，
不会新增整段响应期限。Responses WebSocket 和 Realtime 使用同一 HTTPS
端口进行 WSS 升级。现有代理部署可以继续保留。
原生入口提供 HTTP/1.1 和 HTTP/2；使用过 Caddy HTTP/3 的浏览器会使用支持的协议重新连接。

现有 `:1443` Caddy 配置与应用行为的对应关系：

| Caddy 行为 | 原生入口行为与迁移要求 |
| --- | --- |
| `GET/HEAD /v1`、`/v1/` 返回 200 探测 JSON | 这些地址不是应用的探测路由：`/v1` 返回 404；`GET /v1/` 由既有路由重定向到 `/v1` 后返回 404，`HEAD /v1/` 返回 404。健康探测改用 `GET /healthz` 或 `/api/status`。 |
| `/v1/v1/*` 去掉一次 `/v1` | 应用不修正重复前缀，返回 404；客户端 base URL 使用 `https://router.108848.xyz:1443/v1`，请求路径避免再次添加 `/v1`。 |
| `flush_interval -1`、上游读写超时 0、`read_body_idle -1s` | 应用流式处理已有刷新和请求取消；原生入口没有该 Caddy 请求体期限包装，保留现有应用超时设置。 |
| `stream_close_delay 5m` | 属于 Caddy reload 连接保护；原生进程重启通过现有 `http.Server.Shutdown` 和 Responses WebSocket 清退处理，部署时先切新连接再排空旧实例。 |
| 多套历史 `/static/*`、`/assets/*` | 当前资源来自镜像内嵌前端；旧标签页需要保留历史分包，可汇总既有目录并只读挂载，设置 `WEB_ASSETS_DIR`。 |

`WEB_ASSETS_DIR` 只补充内嵌前端缺失的 `/static/`、`/assets/` 文件，不会暴露
目录内其他路径。例如将汇总目录挂载为 `/app/public:ro`，并在 `.env` 中设置
`WEB_ASSETS_DIR=/app/public`。保留文件原有 URL 路径，切换前抽样验证旧分包。

公网端口仍为 1443，需先预热并验证新实例，再移交该端口和排空旧连接。Caddy
同时服务其他端口时，只移除本服务的站点块和对应监听设置，保留其他站点。
