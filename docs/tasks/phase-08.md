# Phase 08 · 文件

按[任务规则](README.md)记录责任人、测试、证据和提交。每个 AT 对应同号 Q。

<a id="t08a"></a>
## 08a 文件编辑

依赖 05d。初始状态 计划中。

**验证**　保留注释、权限和编码，外部并发修改返回冲突，校验失败可恢复。

- [AT-77](../requirements/decisions.md#q77)　目录、属性、创建、读写追加、复制移动、删除、权限属主、链接、校验与大小
- [AT-78](../requirements/decisions.md#q78)　名称、类型、大小、时间、权限、内容搜索，限制深度和软链接，支持分页
- [AT-79](../requirements/decisions.md#q79)　头尾、行范围、字节段、上下文及二进制预览，识别编码和换行
- [AT-80](../requirements/decisions.md#q80)　精确、多处、正则、插入、追加、删行、Patch 和覆盖，意外匹配数停止
- [AT-81](../requirements/decisions.md#q81)　YAML、JSON、TOML、INI、Properties、XML、env 结构化编辑，格式变化预览
- [AT-82](../requirements/decisions.md#q82)　原版复核、Diff、备份、临时写入、验证、原子替换及元数据保护
- [AT-83](../requirements/decisions.md#q83)　可查历史、对比、恢复指定版本，敏感备份默认远端受保护
- [AT-84](../requirements/decisions.md#q84)　写前语法及写后授权业务校验，失败按策略回滚
- [AT-96](../requirements/decisions.md#q96)　本地远端分别检查授权路径、实际链接、读写与传输限额

<a id="t08b"></a>
## 08b 传输

依赖 08a。初始状态 计划中。

**验证**　切用户后读写身份正确，续传复核前缀，最终校验一致。

- [AT-39](../requirements/decisions.md#q39)　授权本地脚本可经 stdin 或临时文件执行，清理残留
- [AT-85](../requirements/decisions.md#q85)　SFTP 优先，SCP、Exec 流、tar、rsync、容器通道按可用及授权能力选择
- [AT-86](../requirements/decisions.md#q86)　递归、通配符、排除、空目录、隐藏文件、时间权限与链接策略
- [AT-87](../requirements/decisions.md#q87)　流式分块、重试、限速、空间检查、续传前复核、SHA-256 和完成后改名
- [AT-88](../requirements/decisions.md#q88)　异步传输记录字节、速度、预计时间及校验，声明暂停续传能力
- [AT-89](../requirements/decisions.md#q89)　一对多、多对一和远程互传，默认 Daemon 流式中转，直传另授权
- [AT-90](../requirements/decisions.md#q90)　ssh_user、current_session、specified_user 明确区分，禁静默提权
- [AT-91](../requirements/decisions.md#q91)　逐跳验证传输能力，无授权通道须停止

<a id="t08c"></a>
## 08c 同步与计划

依赖 08b。初始状态 计划中。

**验证**　预览无写入，源变化需重批，镜像删除受控，归档不越界。

- [AT-93](../requirements/decisions.md#q93)　本地、远端、历史版本间做文本与结构化差异，敏感值仅示变化
- [AT-94](../requirements/decisions.md#q94)　目录比较、增量、远程复制、dry-run、mirror，默认不删，无自动双向
- [AT-95](../requirements/decisions.md#q95)　tar、gz、bz2、xz、zip、可选 7z，检查越界、链接和空间
- [AT-97](../requirements/decisions.md#q97)　计划支持预览、审批、执行、取消，执行前复核版本范围及权限
