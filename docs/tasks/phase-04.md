# Phase 04 · 会话

按[任务规则](README.md)记录责任人、测试、证据和提交。每个 AT 对应同号 Q。

<a id="t04a"></a>
## 04a 登录编排

依赖 03c。初始状态 计划中。

**验证**　跑 SSH-07～13，意外提示交人工，取消后无凭据残留。

- [AT-15](../requirements/decisions.md#q15)　Login Profile 参数化复用 SSH、切用户、容器等步骤
- [AT-16](../requirements/decisions.md#q16)　默认隧道跳转，可指定交互式二次 SSH
- [AT-17](../requirements/decisions.md#q17)　Expect 支持分支、超时、人工介入，敏感输入绑定可信阶段
- [AT-18](../requirements/decisions.md#q18)　分组、主机、流程可定义初始化和失败条件
- [AT-128](../requirements/decisions.md#q128)　切用户、指定 sudo、root Shell、root 凭据分别授权并限时

<a id="t04b"></a>
## 04b 终端和层级

依赖 04a。初始状态 计划中。

**验证**　双 Shell 工作目录隔离，切层身份不明时阻止写入，验证乱码处理。

- [AT-19](../requirements/decisions.md#q19)　动态进入、退出、返回指定层，每步验证主机用户目录
- [AT-20](../requirements/decisions.md#q20)　Connection、Session、Task 独立 ID 和生命周期
- [AT-23](../requirements/decisions.md#q23)　同一主机可有多个独立命名会话、标签及用途
- [AT-24](../requirements/decisions.md#q24)　客户端离开保留会话，Daemon 重启按实际能力恢复
- [AT-191](../requirements/decisions.md#q191)　UTF-8 默认，支持 GBK、GB2312、GB18030、Big5、Latin-1 及换行保真
- [AT-232](../requirements/decisions.md#q232)　复用远端命令、终端、文件、日志、转发和运行时接口
- [AT-234](../requirements/decisions.md#q234)　换层重验能力，身份不明暂停变更

<a id="t04c"></a>
## 04c 保活与恢复

依赖 04b。初始状态 计划中。

**验证**　重启客户端及服务端分别核对连接、终端和任务三种状态。

- [AT-25](../requirements/decisions.md#q25)　保活、空闲回收、固定会话均可配置，授权期限优先
- [AT-26](../requirements/decisions.md#q26)　重连逐级验证身份、上下文和原终端，未知变更不重放
- [AT-27](../requirements/decisions.md#q27)　tmux 支持 off、auto、required，默认 off，不自动安装
- [AT-235](../requirements/decisions.md#q235)　分别记录重连、上下文恢复、原终端接回和任务结果
