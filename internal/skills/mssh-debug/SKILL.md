---
name: mssh-debug
description: 故障排查：组合会话、命令执行和人工接管定位服务异常，保留证据并给出结论。
---

# 故障排查流程

目标：在最小权限下定位问题，不改变线上状态，必要时交给人工。

## 步骤

1. `mssh_discover` 确认模式（readonly/debug/operations）和可用主机。
2. `mssh_connect` 打开目标主机会话，purpose 写明排查原因。
3. 优先只读命令：`systemctl status`、`journalctl -n 200`、`ss -lntp`、`df -h`、`ps aux`。
4. 需要重启或修改时：operations 模式下可能自动放行；debug 模式会返回 APPROVAL_REQUIRED，交由人工审批，不要重复提交。
5. 需要人工输入（交互式命令、二次验证）时用 `mssh_handover`（action=request，写明 reason）。
6. 结论中列出：现象、证据（命令与输出片段）、影响范围、建议动作。

## 禁止

- 不要在排查中使用 `rm`、`kill -9`、修改配置文件等破坏性操作，除非任务明确要求且已获审批。
- 不要将输出中的敏感信息（密钥、令牌）复制到结论中；MSSH 已自动脱敏。
