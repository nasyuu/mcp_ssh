# 领域模型

[统一术语](../../GLOSSARY.md)约束 UI 和文档。以下为概念关系，不规定数据库表。

```mermaid
erDiagram
    CLIENT ||--o{ SESSION : owns
    CONNECTION ||--o{ SESSION : carries
    SESSION ||--|{ LAYER : tracks
    SESSION ||--o| LEASE : grants
    SESSION o|--o{ TASK : runs
    TASK ||--o{ EVENT : emits
    PLAN ||--o{ APPROVAL : requests
    CAPTURE ||--o{ WATCH : groups
    CAPTURE ||--o{ MARK : records
```

## 解析和绑定

1. Target 接受 Host、Session、Container、Kubernetes、Service、Group。将服务名展开为实际资源，把组解析成去重且排序稳定的快照。选择器不唯一时查询可聚合，交互与变更需明确选择。
2. 从目标和登录流程得到实际路径、用户、凭据引用和信任记录。会话层保留实测主机、用户、cwd、运行时、可用能力以及最后验证时刻。改变层级后重新核验。
3. Execution Context 由 Daemon 绑定 request_id、认证客户端、操作者、目标版本、有效身份、策略版本、时限、审批、任务、采集和取消信号。客户端提交的 identity 只作请求，不能证明授权。
4. 写入前复核稳定资源 ID、版本及租约。集群同名 Pod 替换、文件外部改动或旧连接被回收时重新解析，拒绝沿用原审批。

**边界例**　一个连接可同时有日志终端和部署终端。人工接管部署终端不改变日志任务的归属。重连替换连接后会话记录可保留，但原进程必须单独证明仍然存在。
