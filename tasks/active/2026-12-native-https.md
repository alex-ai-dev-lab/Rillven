# 原生 HTTPS 实现与部署

Status: in progress
Created: 2026-12-03

基线 `main@1c9f5c5`，生产 `rillven:sha-2817712a52ed`，Caddy `:1443` 转发
本机 3030。交付范围为标准库 HTTPS、兼容配置、测试、Actions 镜像和服务器
代理下载后的平滑切换。实际完成与验收结果在发布和切换后更新。

配置及兼容约束见 [ADR-026](../../docs/decisions/026-native-https.md)、
[部署说明](../../docs/deploy.md#原生-https)和[入口行为](../../docs/reverse-proxy.md#切换到原生-https)。
