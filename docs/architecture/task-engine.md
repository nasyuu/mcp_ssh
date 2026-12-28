# 任务与执行结果

提交时按授权域、客户端、幂等键和有效期取记录，比较规范化请求、解析目标与参数。先持久化占位和任务 ID，再发往远端。同键同内容返回原任务，异参冲突。崩溃后没有可靠回执的写操作不得重放。

```mermaid
stateDiagram-v2
    [*] --> pending
    pending --> waiting_approval
    waiting_approval --> queued
    pending --> queued
    queued --> running
    running --> waiting_input
    running --> waiting_human
    running --> paused
    paused --> running
    waiting_input --> running
    waiting_human --> running
    running --> succeeded
    running --> failed
    running --> unknown
    running --> timed_out
    running --> cancelled
    unknown --> succeeded : 有可验证回执
    unknown --> failed : 有可验证回执
```

图示主路径。任何未派发的请求可取消，审批拒绝返回 denied 决策及失败原因。派发后要确认停止才能报 cancelled。超时单列 remote_state。interrupt、terminate、kill、detach 和关闭会话分别鉴权，脱离观察不等于结束。

- 传输模式 Exec 或持久 Shell，调度 sync、async、auto。等待窗口结束返回任务引用，远端执行期限独立。PTY 不可分离的输出标为 merged，拿不到退出码置空。静默不是完成证据。
- 初始上限 50 连接、30 个运行任务、每主机 5 个、传输 5 个、每客户端 15 个。可调，父任务等待子任务时不得耗尽执行配额。
- 批量任务保存目标快照。按并行、串行、滚动、灰度或分组派发，达到数量或比例阈值停止新派发，分别报告成功、失败、未执行、未知。只对已知可安全重试的步骤重试。
- Workflow 支持条件、结果引用、等待、限次重试和失败分支。回滚自身也记录结果。长任务统一报告进度、游标、采集上限及实际支持的暂停恢复能力。
