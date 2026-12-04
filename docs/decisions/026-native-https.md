# ADR-026：原生 HTTPS 入口

Status: accepted
Date: 2026-12-03

主业务 `http.Server` 根据 `TLS_CERT_FILE` / `TLS_KEY_FILE` 选择 HTTP 或标准库
HTTPS，复用端口、路由、中间件和退出流程。证书在监听前加载，成对配置及
加载错误必须导致非零退出；重启加载更新后的文件。

原生 TLS 默认启用 Secure Cookie；显式 `COOKIE_SECURE` 和代理部署的公网地址
配置保持兼容。容器健康检查验证证书链和 `TLS_HEALTHCHECK_HOST`，连接固定到
本机。`TRUSTED_PROXIES` 未设置时保留现有行为，显式空值关闭代理 IP 信任，
直连公网部署使用该值，避免把客户端转发头当作真实 IP。

保留旧浏览器懒加载分包需要现有静态中间件补充读取 `WEB_ASSETS_DIR` 的
`/static/`、`/assets/` 文件，内嵌前端优先。Caddy 的探测端点和路径修正规则
不是业务协议，迁移时按[入口行为说明](../reverse-proxy.md#切换到原生-https)
调整探测及客户端 base URL。
