# 事件目录

候选事件携带 event_id、stream_id、seq、time、kind、request_id、target_id、关联 ID 与脱敏 payload。按流递增，不以跨节点时钟推断因果。

|类别|事件|消费者与处理|
|---|---|---|
|task|started、progress、completed、failed、cancelled、unknown|任务查询是最终状态依据|
|session|connected、disconnected、takeover、released|操作前重验控制权|
|approval|requested、approved、rejected、expired、revoked|重新检查有效策略|
|log / capture|log.triggered、capture.completed|读取检查点和缺口|
|transfer|progress、completed、failed|复核完整性和进度|
|system|gap|慢订阅者丢失或游标失效标记；消费者须按快照或检查点补读|

消费者按最后处理的游标续读，用 event_id 去重。游标失效返回缺口及新快照入口，禁止静默跳过。慢订阅者可以合并进度，终态必须可查。每次订阅及续读重新校验权限。审计持久化独立于通知。
