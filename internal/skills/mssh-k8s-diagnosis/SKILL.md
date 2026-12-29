---
name: mssh-k8s-diagnosis
description: Kubernetes 诊断：通过已授权主机或集群工具检查 Pod、事件、日志与节点状态。
---

# 集群诊断流程

通过 MSSH 的 MCP 工具完成集群诊断；所有查询都受调用方授权与脱敏约束。遵循主 Skill `../mssh/SKILL.md` 中的目标绑定、审批及结果核验。

1. 用 `mssh_discover` 确认集群工具（mssh_k8s）是否可用。
2. 显式确认 kubectl 所在 host、context 和 namespace，再用 get/pods、events、logs、describe 查询；多容器 Pod 必须明确 container，必要时查看 previous 日志。
3. 按 workload 找到副本，不要随机选择 Pod。
4. 需要改资源配置、重启或扩缩容时先明确用户委派范围，预览差异、固定唯一目标，按实际策略审批，变更后核对 rollout、事件与健康状态。
5. 输出：异常 Pod、事件摘要、最近日志片段、关联节点与建议。
