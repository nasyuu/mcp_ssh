# 模块职责与依赖

入口 → 应用用例 → 领域模块 → 按能力选择适配器。每个模块把顺序、失败、取消和授权条件写入公开接口，调用者无须了解终端解析或存储细节。以下为职责划分，包名可经评审调整。

|模块|对外承诺|内部负责及禁止跨越的职责|
|---|---|---|
|app / daemon / ipc|启动、认证、分发及关闭|单实例、限流、用户目录，不从请求相信管理员身份|
|host / credential|解析目标、使用凭据引用|配置继承、信任绑定、锁定。上层不能导出明文|
|policy / approval|决策、批准及复核|管理操作需可信人工；授权不可由事件或模型返回值产生|
|connection / session / terminal|打开、观察、取得写权、复核层级|连接池、PTY、回显过滤和状态判断，拒绝过期租约|
|task / execution|提交、等待、取消、查询|排队、公平限额、幂等、未知状态、输出游标|
|workflow / service|解析服务、运行已定义步骤|冻结范围，依赖任务引擎，业务推理由外部 Agent 完成|
|filesystem / transfer|读、预览、应用、校验、恢复|实际路径与身份、元数据、冲突、续传和批次进度|
|logsource / capture|发现、检查点、采集、导出|界定时间来源和缺口；原文无执行权限|
|container / kubernetes / tunnel|资源操作及授权连接|能力检测、稳定 UID、显式 Context、转发回收|
|diagnosis|聚合只读证据|给出来源、时间偏差、未检查项和候选原因|
|config / storage / platform|配置快照、状态读写、迁移|原子切换、兼容及系统差异|
|event / audit / redaction|可续读事件及脱敏记录|审计持久化不依赖实时订阅者|

复用 CommandExecutor、InteractiveTerminal、FileSystem、FileTransfer、LogReader、PortForwarder、RuntimeInspector 的实际变化点。先以真实需求确认接口，避免每个上层模块重新建连接或各自实现审批。测试从调用方公开接口进入，隔离外部时钟、身份和远端目标。
