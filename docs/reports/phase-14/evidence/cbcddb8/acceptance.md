# Phase 14 验收执行报告（开发自测）

- 生成时间：2026-12-29T22:05:48+08:00
- 提交：`cbcddb8c34350ee428eed47045e9a08e5d97e16a`（分支 `qa/v1-acceptance`，工作树干净）
- 环境：darwin/arm64，go1.27.5
- 命令：`mssh-acceptance -suite all`

## 汇总

| 套件 | 状态 | 通过 | 失败 | 跳过 | 耗时(s) | 说明 |
|---|---|---|---|---|---|---|
| ssh | FAIL | 142 | 2 | 0 | 10.00 | 2 failing test(s) |
| session | PASS | 518 | 0 | 0 | 23.38 |  |
| transfer | PASS | 227 | 0 | 3 | 104.31 |  |
| log | PASS | 355 | 0 | 5 | 102.37 |  |
| container | PASS | 340 | 0 | 3 | 100.05 |  |
| k8s | FAIL | 322 | 3 | 3 | 100.46 | 3 failing test(s) |
| mcp | PASS | 95 | 0 | 2 | 4.41 |  |
| security | PASS | 517 | 0 | 3 | 4.54 |  |
| performance | PASS | 0 | 0 | 0 | 4.82 |  |

- 套件：9，通过 7，失败 2，跳过 0
- 用例：2540（通过 2516，失败 5，跳过 19）
- 环境限制未验证项：11（不计入通过）

## ssh 失败用例

- `mssh/internal/login` <package> package test binary failed
- `mssh/internal/login` TestRunSwitchesUserWithPasswordAndMFA 

## k8s 失败用例

- `mssh/internal/app` <package> package test binary failed
- `mssh/internal/app` TestSessionAsyncUploadLeaseEpoch 
- `mssh/internal/app` TestSessionAsyncUploadLeaseEpoch/cancel-running 

## performance 基准输出

```
BenchmarkRedactText-10            	     100	     51280 ns/op	    1001 B/op	      12 allocs/op
BenchmarkLogsourceParseText-10    	     100	   2859210 ns/op	  24.13 MB/s	 3542405 B/op	   64031 allocs/op
BenchmarkTaskRingAppend-10        	     100	        44.17 ns/op	23183.16 MB/s	     655 B/op	       0 allocs/op
BenchmarkQueryCompressedWindows-10    	     100	  12089085 ns/op	26877712 B/op	  115073 allocs/op
BenchmarkQueryLinePages-10            	     100	  13845721 ns/op	29904408 B/op	  155854 allocs/op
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
