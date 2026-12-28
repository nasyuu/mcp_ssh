# Phase 03 · 连接

按[任务规则](README.md)记录责任人、测试、证据和提交。每个 AT 对应同号 Q。

<a id="t03a"></a>
## 03a 主机与目标

依赖 02c,02d。初始状态 计划中。

**验证**　覆盖组继承、网段冲突、临时 IP、篡改标签和多目标歧义。

- [AT-7](../requirements/decisions.md#q7)　临时 IP 可按凭据引用登录，默认不登记
- [AT-8](../requirements/decisions.md#q8)　多级分组、标签和自定义属性支持组合检索
- [AT-9](../requirements/decisions.md#q9)　连接参数按本次、主机、组、全局依次取值，不能扩大权限
- [AT-10](../requirements/decisions.md#q10)　Agent 可授权管理主机，改目标、扩权或批量删除需审批
- [AT-12](../requirements/decisions.md#q12)　IP、CIDR、主机名取最具体匹配，歧义停止，禁止轮试密码
- [AT-228](../requirements/decisions.md#q228)　统一主机、会话、容器、集群、服务、组目标解析

<a id="t03b"></a>
## 03b 凭据与锁定

依赖 03a。初始状态 计划中。

**验证**　锁定后拒绝取密，旋转后新连接只用新引用，扫描输出无明文。

- [AT-11](../requirements/decisions.md#q11)　密码与私钥独立于主机，一次更新供后续连接使用
- [AT-13](../requirements/decisions.md#q13)　原生安全存储优先，离线加密库可备选，隐藏输入
- [AT-14](../requirements/decisions.md#q14)　Agent 只能查授权元数据和引用，不能读写凭据明文
- [AT-134](../requirements/decisions.md#q134)　凭据绑定实际目标、用户及认证阶段，可编辑标签不得扩权
- [AT-136](../requirements/decisions.md#q136)　凭据库支持空闲、锁屏、挂起锁定，无人值守授权独立

<a id="t03c"></a>
## 03c 传输连接

依赖 03b。初始状态 计划中。

**验证**　逐跳验指纹并验证同域复用、异域分离，失败不回退弱认证。

- [AT-21](../requirements/decisions.md#q21)　连接池仅复用相同目标、身份、路径和权限，健康检查与限流
- [AT-135](../requirements/decisions.md#q135)　逐跳验指纹，首连人工或预置信任，变更阻断，支持 known_hosts 和主机 CA
- [AT-137](../requirements/decisions.md#q137)　密码、私钥、加密私钥、SSH Agent、证书、交互及 MFA，Agent 转发默认关
