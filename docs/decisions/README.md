# Architecture Decision Records

ADR files preserve durable reasons and compatibility constraints. Do not
rewrite accepted historical decisions. When a decision changes, create a new
ADR that supersedes the old one and leave the old record intact.

Current decisions:

- [ADR-027：Playground 账号边界与上游流读取期限](027-playground-accounts-and-relay-read-lifecycle.md)
- [ADR-026：原生 HTTPS 入口](026-native-https.md)
- [ADR-001: Independent RenewAPI versioning](001-versioning.md)
- [ADR-002: Selective upstream synchronization](002-upstream-sync-policy.md)
- [ADR-003: Build metadata and release channels](003-build-metadata-release-channels.md)
- [ADR-004：shadow 计费补偿](004-shadow-billing-reconciliation.md)
- [ADR-005：Responses compaction 能力路由](005-responses-compaction-capability-routing.md)
- [ADR-006：请求级 Failover 与首语义提交](006-channel-failover-and-semantic-commit.md)
- [ADR-007：渠道测试提示词与自动恢复筛选](007-channel-test-prompt-profiles.md)
- [ADR-008：Options 实际主键迁移](008-options-primary-key-migration.md)
- [ADR-009：Responses WebSocket 与逐轮隔离](009-responses-websocket.md)
- [ADR-010：统一检查与 Releases 离线镜像分发](010-releases-only-distribution.md)
- [ADR-015：默认前端唯一构建与语义色边界](015-default-frontend-and-semantic-colors.md)
- [ADR-018：Responses 工具输出与首语义识别](018-responses-tool-output.md)

- [ADR-020：审计修复的授权、支付与状态边界](020-audit-repair-boundaries.md)
- [ADR-021：请求复制、限流存储与长流生命周期](021-relay-performance-and-stream-lifecycle.md)
- [ADR-022：Claude 扩展字段的协议兼容与渠道故障切换](022-claude-protocol-failover.md)
- [ADR-023：网关托管上下文与客户端无感渠道切换（源码已实施）](023-managed-conversation-recovery.md)
- [ADR-024：Rillven 命名与升级兼容](024-rillven-rename.md)
