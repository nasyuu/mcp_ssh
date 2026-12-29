---
name: mssh-k8s-diagnosis
description: Kubernetes 诊断：通过已授权主机或集群工具检查 Pod、事件、日志与节点状态。
---

# 集群诊断流程

通过 MSSH 的 MCP 工具完成集群诊断；所有查询都受调用方授权与脱敏约束。

1. 用 `mssh_discover` 确认集群工具（mssh_k8s）是否可用。
2. 只读检查顺序：Pod 状态 → 事件 → 日志 → 描述（describe）→ 节点状态。
3. 按 workload 找到副本，不要随机选择 Pod。
4. 需要改资源配置、重启或扩缩容时走审批。
5. 输出：异常 Pod、事件摘要、最近日志片段、关联节点与建议。
