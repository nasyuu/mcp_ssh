# MSSH 最终合并复验与 D16 修复（10a97db）

- 日期：2026-12-30；验收与修复人：Codex；分支 `main`，开工工作树干净；固定候选 `10a97db3196efcafd2ae0ba5e6cd89fbf8714563`。
- 环境：darwin/arm64、Go 1.27.5，受管理沙箱；仅合成夹具，无真实主机、凭据、容器或集群调用，无远程推送或正式发布。
- 历史独立验收：[3497bad](independent-acceptance-3497bad.md)。`git diff 3497bad HEAD -- cmd internal scripts Makefile go.mod go.sum` 无差异，合并增量仅文档和证据。历史验收不能替代本轮执行，也不覆盖 D16 修复。
- 原始执行输出暂存 `/tmp/mssh-final-10a97db/`，仓库证据仅保留可公开的合成测试结果/脱敏摘要，见 [evidence/10a97db-final](evidence/10a97db-final/)。

## 结论

**正式发布未签收（NOT READY）；最终合并复跑受环境限制（BLOCKED）。** 上一候选隔离验收结论仍有效于其固定范围。本次发现 D16 验收工具误判，已红绿修复并完成受影响包普通/race/vet，尚需独立复验；未发现其他已确认的产品缺陷。全仓测试中存在大量禁止绑定回环与 IPC 的错误及系统进程探测限制，剩余失败必须在允许隔离夹具的环境重跑后判定，不可把全部失败归为代码缺陷或声称通过。

## 门槛与证据

| Q/AT | 检查项与命令 | 本次实测 | 结论 |
|---|---|---|---|
| Q199/Q201/Q206–211/Q219 | `go test -count=1 -coverprofile=... ./...` | exit 1，53 个包 ok、20 个包失败；典型错误 `bind: operation not permitted`；覆盖率输出不完整 | BLOCKED，不能重新签收 Q201 |
| Q199/Q219 | `go test -race -count=1 ./...` | exit 1，53 个包 ok、20 个包失败；日志未出现 DATA RACE，但失败场景未充分执行 | BLOCKED |
| Q199/Q222 | `gofmt -s -l cmd internal`、`git diff --check` | 无输出、exit 0 | PASS |
| Q199/Q222 | `go vet ./...`、`go build ./...`、`staticcheck ./...`、`golangci-lint run ./...` | 默认用户缓存被沙箱限制；设临时 `GOCACHE`、`STATICCHECK_CACHE`、`GOLANGCI_LINT_CACHE` 后均 exit 0，lint 0 issues | PASS |
| Q223 | `ACCEPTANCE_OUT=... make acceptance`（修复前） | make exit 2（子命令 exit 1），8 套件失败、1 性能微基准通过；11 项环境未验；未把套件重叠用例作为独立数 | BLOCKED |
| Q223 | D16 两条定向红绿测试、`go test -race -count=1 ./cmd/mssh-acceptance`、CLI 假 Go 全跳过 | 修复前两条测试均 FAIL；修复后整包、race、vet 均 exit 0；CLI 输出 SKIP、exit 1；`make test-performance` 产生 5 项基准测量、exit 0 | 开发侧 PASS，待独立复验 |
| Q193/Q194/Q205/Q220/Q224 | `VERSION=1.0.0 COMMIT=10a97db DIST=dist/rc-10a97db SIGNING_KEY= ./scripts/release.sh` | 旧 `dist` manifest 为 dff4019；新目录六包 + SBOM + manifest + SHA256SUMS，交叉构建 exit 0，全部 SHA256SUMS 和 manifest 大小/哈希与 SBOM 哈希匹配；macOS arm64 `mssh version` 输出 `mssh 1.0.0` | 本地候选构建 PASS；非正式签名、其他平台原生运行 NOT VERIFIED |
| Q212–218/Q205/Q209/Q219/Q220 | 72h、混合并发、真实平台/容器/集群/钥匙串、原生客户端、模型评测、真实签名/在线发布 | 本次没有对应隔离环境及完整运行时间；不得计为通过；参见历史独立报告的未验清单 | NOT VERIFIED |

## D16（P2）：验收门禁误报

- 位置：`cmd/mssh-acceptance/main.go` 的 `runSuite`。当所有用例跳过、子命令正常退出时，原判断只在跳过数为零时返回 SKIP，因此全跳过被记为 PASS；性能专用套件即使没有任何基准测量结果，只要有普通测试通过也会返回 PASS。
- 最短复现：`go test -count=1 ./cmd/mssh-acceptance -run 'TestRunSuite(DoesNotPass|RequiresActual)'`，先新增公开命令执行路径的假 Go 流 fixture，观察两条失败（`d16-red.log`）。
- 修复：全部跳过与无测量的性能套件明确 SKIP；保留部分跳过但有成功测量/用例的现有语义以及真实失败优先逻辑。命令入口原本对 SKIP 返回非零，因此不会再给出整体通过。无产品 SSH、权限、协议、持久化、运行时行为变化。
- 自测：受影响包普通与 race 测试、vet、格式、diff check；CLI 在仅输出跳过事件的隔离脚本下生成 Markdown/JSON/JUnit，套件标为 SKIP，进程退出 1。正常性能套件也已复跑通过（5 个测量结果）。见 `d16-green.log`、`d16-cli.log`、`performance-fixed.md`。修复为本地工作树修改，待独立复验，不自行标记关闭。

## 发布物

原 `dist/` 包保留，不覆盖；新本地候选 `dist/rc-10a97db/`，版本仍为 1.0.0，manifest 指向已合并产品源码 10a97db；D16 仅涉及不打包的验收命令和测试。六平台交叉编译不等同于六平台原生验证。未使用签名私钥，未上传/推送，不得当作正式发行包。

## 下一步（解除阻断）

在允许隔离 TCP/Unix IPC 和进程探测的受控开发机上，从修复后的代码固定候选复跑：

```sh
gofmt -s -l cmd internal
go vet ./...
staticcheck ./...
golangci-lint run ./...
go test -count=1 ./...
go test -race -count=1 ./...
go test -count=1 -p 1 -coverprofile=/tmp/mssh-final.cover ./...
ACCEPTANCE_OUT=/tmp/mssh-final-acceptance make acceptance
```

按测试计划核对 Q201 分模块/估算行、全量与分套件报告、D16 正反回归，并追加独立签收证据。另按发布门槛补齐 72 小时、真实平台与环境、模型评测和签名，不在本轮替代。测试只使用隔离夹具，临时证据及二进制解压目录可在复验结束后清理。
