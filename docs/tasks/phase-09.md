# Phase 09 · 容器

按[任务规则](README.md)记录责任人、测试、证据和提交。每个 AT 对应同号 Q。

<a id="t09a"></a>
## 09a 运行时适配

依赖 08b。初始状态 计划中。

**验证**　检查权限与可用性分离，容器内执行和挂载路径反查可核对。

- [AT-98](../requirements/decisions.md#q98)　Docker、Compose、Podman、containerd、K8s、K3s、RKE2 及 OpenShift 基础兼容
- [AT-99](../requirements/decisions.md#q99)　按需只读检测工具、服务、版本、权限、Context，缓存结果
- [AT-100](../requirements/decisions.md#q100)　远端 CLI 优先，本地原生 API 独立授权，不复制远端集群凭据
- [AT-101](../requirements/decisions.md#q101)　主机、容器、集群、Namespace、Pod 通过统一目标寻址
- [AT-102](../requirements/decisions.md#q102)　容器查询、创建、运行、启停、暂停恢复、重启、删除、改名受策略控制
- [AT-103](../requirements/decisions.md#q103)　容器内 Exec、持久 Shell、用户、目录、环境、交接与退出层级
- [AT-104](../requirements/decisions.md#q104)　资源、进程、重启、退出、OOM、健康快照和采样，缺数据标明
- [AT-105](../requirements/decisions.md#q105)　挂载反查、网络、端口、镜像、启动参数、标签与环境脱敏展示
- [AT-140](../requirements/decisions.md#q140)　容器高权限和集群 RBAC 单独约束，特权、敏感挂载及 Secret 默认拒绝

<a id="t09b"></a>
## 09b 镜像与 Compose

依赖 09a。初始状态 计划中。

**验证**　离线导入摘要一致，单服务重启不误删卷。

- [AT-106](../requirements/decisions.md#q106)　镜像查询、拉推、打标签、导入导出、删除、历史、摘要比较与离线分发
- [AT-107](../requirements/decisions.md#q107)　Compose 项目发现、配置校验、服务依赖、聚合日志及生命周期
