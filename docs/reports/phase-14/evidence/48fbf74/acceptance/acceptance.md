# Phase 14 验收执行报告（开发自测）

- 生成时间：2026-12-29T23:35:12+08:00
- 提交：`48fbf74a041b83ba43414c4f71c8e1b01803722d`（分支 `feature/qa-final`，工作树干净）
- 环境：darwin/arm64，go1.27.5
- 命令：`mssh-acceptance -suite all`

## 汇总

| 套件 | 状态 | 通过 | 失败 | 跳过 | 耗时(s) | 说明 |
|---|---|---|---|---|---|---|
| ssh | PASS | 235 | 0 | 0 | 11.23 |  |
| session | PASS | 741 | 0 | 0 | 38.57 |  |
| transfer | PASS | 672 | 0 | 3 | 145.57 |  |
| log | FAIL | 580 | 2 | 5 | 164.31 | 2 failing test(s) |
| container | PASS | 839 | 0 | 3 | 143.51 |  |
| k8s | PASS | 863 | 0 | 3 | 139.77 |  |
| mcp | PASS | 224 | 0 | 2 | 6.04 |  |
| security | PASS | 861 | 0 | 3 | 6.35 |  |
| performance | PASS | 0 | 0 | 0 | 5.04 |  |

- 套件：9，通过 8，失败 1，跳过 0
- 用例：5036（通过 5015，失败 2，跳过 19）
- 环境限制未验证项：11（不计入通过）

## log 失败用例

- `mssh/internal/app` <package> package test binary failed
- `mssh/internal/app` TestNewSessionAppliesLoginProfile 

## performance 基准输出

```
BenchmarkRedactText-10            	     100	     52113 ns/op	    1001 B/op	      12 allocs/op
BenchmarkLogsourceParseText-10    	     100	   2959192 ns/op	  23.32 MB/s	 3540867 B/op	   64031 allocs/op
BenchmarkTaskRingAppend-10        	     100	        44.58 ns/op	22969.94 MB/s	     655 B/op	       0 allocs/op
BenchmarkQueryCompressedWindows-10    	     100	  12673435 ns/op	26884161 B/op	  115074 allocs/op
BenchmarkQueryLinePages-10            	     100	  14407907 ns/op	29902187 B/op	  155854 allocs/op
```

## 环境限制未验证项（UNVERIFIED）

| Q | 项目 | 原因 |
|---|---|---|
| Q205 | 远端 Linux/Windows 原生运行与多 Shell 矩阵 | 本机为 macOS 隔离夹具；未接入真实 Linux/Windows 主机与多 Shell 目标 |
| Q205 | Docker/Podman/containerd 原生守护进程与真实运行时 | 容器测试使用隔离假 Runner/CLI；未接入真实 daemon |
| Q209 | 真实 Kubernetes/Helm/Kustomize 集群部署失败与回滚 | 使用隔离假 kubectl/helm 夹具；未接入真实集群 |
| Q212 | RC 连续 72 小时稳定性与资源趋势 | 72 小时连续运行超出本次开发会话时长；仅提供可重复的短期压测入口 |
| Q215 | 20GB 文件/日志、10,000 文件目录与百万记录大数据量 | 隔离环境磁盘与时长限制；仅执行小规模基准与限额测试 |
| Q216 | 六客户端原生兼容矩阵 | 仅测试配置生成与标准 MCP 客户端接入；未逐一安装运行六种客户端 |
| Q217 | 至少 50 条自然语言 Agent 评测用例 | 未配置固定模型版本与付费模型调用；不伪造模型评测通过 |
| Q218 | 预设/输出模式/上下文消耗对比评测 | 依赖 Q217 的模型评测环境 |
| Q219 | 系统钥匙串（macOS/Linux/Windows 原生钥匙串） | 仅验证文件凭据库与模拟钥匙串接口 |
| Q220 | 真实平台用户级服务注册、正式签名私钥与在线升级服务器 | 本机无真实服务管理器权限与正式签名/发布基础设施 |
| Q199 | 四平台原生编译器与多 Shell 实测 | 完成六目标交叉编译与隔离测试；未在六平台真机原生运行 |

> 本报告是开发者自测证据，最终验收结论由独立验收 Agent 复跑后填写。
