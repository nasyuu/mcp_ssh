# Phase 13 · 发行

按[任务规则](README.md)记录责任人、测试、证据和提交。每个 AT 对应同号 Q。

<a id="t13a"></a>
## 13a 多平台发行

依赖 12b,10d,10c,06c。初始状态 计划中。

**验证**　六架构运行标准和便携模式，离线核验无非必要连接。

- [AT-4](../requirements/decisions.md#q4)　Windows、macOS、Linux 客户端操作 Linux 目标
- [AT-171](../requirements/decisions.md#q171)　单可执行文件内置模板、帮助、迁移及 Skills，运行数据独立
- [AT-172](../requirements/decisions.md#q172)　Windows、macOS、Linux × AMD64、ARM64 六包
- [AT-173](../requirements/decisions.md#q173)　默认标准安装，可显式便携，便携凭据独立解锁
- [AT-176](../requirements/decisions.md#q176)　常驻可选，支持用户级启动、停止、状态、日志及移除
- [AT-192](../requirements/decisions.md#q192)　离线运行，非必要外联默认关闭，更新、遥测和同步不可自行启动

<a id="t13b"></a>
## 13b 迁移与回退

依赖 13a。初始状态 计划中。

**验证**　升级失败还原配置和数据，核对发布包清单与签名。

- [AT-184](../requirements/decisions.md#q184)　配置、项目、数据、完整及独立凭据备份，恢复前快照
- [AT-185](../requirements/decisions.md#q185)　配置和库迁移可预览，重大变更确认，失败恢复，旧版禁写
- [AT-193](../requirements/decisions.md#q193)　验证离线及可选在线升级、备份、健康检查、兼容回退
- [AT-194](../requirements/decisions.md#q194)　语义版本、六包、签名、校验、SBOM、变更说明、示例和升级文档
- [AT-241](../requirements/decisions.md#q241)　允许隔离自用通过阶段验收的内部版，全量通过才发正式版
