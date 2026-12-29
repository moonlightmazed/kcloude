# P7 Webhook 规则对照（进行中）

Rancher v2.11.0 rancher-webhook v0.7.0 共 27 条校验/变更规则；Kcloude 不使用 webhook，改为在对应服务的创建/更新校验中实现。本表记录已落位的校验与对应测试，尚未逐条对齐的规则保留在 `docs/PENDING_ACCEPTANCE.md`。

| 领域 | Kcloude 实现位置 | 已覆盖校验 | 测试/验收 |
|---|---|---|---|
| RoleTemplate | `kcloude-auth/cmd/server/rbac_resources.go` | context 必填且不可改、name 不可改、builtin 不可改/删、locked 不可删、hidden/labels/creatorDefault 类型校验 | `kcloude-auth/cmd/server` 单测与 API 验收 |
| GlobalRole / Binding | `kcloude-auth/cmd/server/rbac_resources.go` | 名称必填、内置角色不可改/删、主体至少一个、绑定字段不可变 | `kcloude-auth/cmd/server` 单测 |
| CRTB / PRTB | `kcloude-auth/cmd/server/rbac_resources.go` | projectId/cluster/roleTemplate 校验、主体至少一个（用户/组/ServiceAccount）、绑定字段不可变 | PRTB ServiceAccount OrbStack 验收 |
| Project / Namespace | `kcloude-auth/cmd/server/project_resources.go`、`kcloude-common/k8s/namespace_validation.go` | Project 保留名、所属集群不可改、命名空间名合法、默认资源限制 request ≤ limit | C12/C10 验收与单测 |
| 下游 RBAC 保护 | `kcloude-cluster/cmd/server/generic_resources.go` | 拒绝通用接口修改/删除/Apply `kcloude.io/managed=true` 的 RBAC 资源 | OrbStack 403 验收 |
| 集群接入 | `kcloude-cluster/cmd/server/registration.go`、`registration_routes.go` | Agent manifest 必填参数、TLS 模式与 CA 证书 PEM、Production wss 校验 | `agent_tls_test.go`、`registration_test.go` |

> 27 条规则的逐条 Rancher 源码对照表尚未完成，已记录为 P7 待办；不在本文虚构规则编号。
