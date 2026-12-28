# Phase 10 · 集群

按[任务规则](README.md)记录责任人、测试、证据和提交。每个 AT 对应同号 Q。

<a id="t10a"></a>
## 10a 集群定位

依赖 09a,07c。初始状态 计划中。

**验证**　跨两个 Namespace 同名目标不会串用，多副本变更无随机选择。

- [AT-92](../requirements/decisions.md#q92)　主机、容器、Pod 共用文件接口，只读挂载和缺工具显式报告
- [AT-108](../requirements/decisions.md#q108)　多集群、Context、Namespace 每次显式绑定，不改共享当前值
- [AT-109](../requirements/decisions.md#q109)　get/list/describe/watch 支持选择器、分页、常用资源及 CRD
- [AT-110](../requirements/decisions.md#q110)　按工作负载、Service 或标签找副本，写入和交互禁随机选
- [AT-111](../requirements/decisions.md#q111)　多容器 Pod 的 Exec、终端、接管及无 Shell 降级
- [AT-112](../requirements/decisions.md#q112)　当前、上次、Init、Sidecar、多副本日志，保留 UID、重启序号及缺口

<a id="t10b"></a>
## 10b 部署与配置

依赖 10a,08c。初始状态 计划中。

**验证**　测试失败发布及可用回滚，验证 Secret 隐藏。

- [AT-113](../requirements/decisions.md#q113)　Apply、Diff、Patch、Edit、Scale、Restart、发布状态、历史、回滚、Delete 和 Wait
- [AT-114](../requirements/decisions.md#q114)　ConfigMap 编辑、比较、引用、回滚，Secret 默认仅元数据
- [AT-120](../requirements/decisions.md#q120)　Helm 查询、Values、模板、离线安装、升级、卸载、历史及回滚
- [AT-121](../requirements/decisions.md#q121)　多文档 YAML、Kustomize、Diff、dry-run、发布检查和失败采集

<a id="t10c"></a>
## 10c 诊断与巡检

依赖 10a。初始状态 计划中。

**验证**　三种已知异常给出事件与资源依据，缺 Metrics 不报告正常。

- [AT-115](../requirements/decisions.md#q115)　异常诊断收集事件、退出、历史日志、探针、资源、挂载和节点证据
- [AT-116](../requirements/decisions.md#q116)　Ingress 至后端及配置、存储、节点关系可追溯
- [AT-117](../requirements/decisions.md#q117)　授权范围巡检副本、Ready、重启、告警、存储、资源、端点，标未检查项
- [AT-204](../requirements/decisions.md#q204)　模块化容器和轻量 K8s 集成环境

<a id="t10d"></a>
## 10d 端口转发

依赖 10a。初始状态 计划中。

**验证**　默认仅回环，超时撤销后无残留监听，未授权高级转发拒绝。

- [AT-118](../requirements/decisions.md#q118)　SSH 本地及 K8s Pod/Service 转发默认回环，限目标、端口和有效期
- [AT-119](../requirements/decisions.md#q119)　远程转发与 SOCKS5 首版提供，默认禁用，人工限定范围
