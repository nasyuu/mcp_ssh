# 错误及退出码

错误含 code、message、retryable 和可选 suggested_action、approval_available、关联 ID。稳定英文码与本地化提示分离。查询成功只代表取到结果。

|CLI|分类和候选业务码|处理|
|---|---|---|
|0|成功|核查有无未完成的任务|
|1|普通失败、SESSION_BUSY、FILE_CONFLICT、CONFIG_CONFLICT、PLAN_NOT_FOUND、PLAN_EXPIRED、PLAN_CONFLICT、CAPABILITY_UNAVAILABLE、INTERNAL_ERROR、NOT_FOUND、UNAVAILABLE|等待、重新读版本或查看降级能力；过期或冲突的计划需重新创建|
|2|INVALID_ARGUMENT|修正参数|
|3|CONFIG_INVALID|核对配置来源及版本|
|4|HOST_NOT_FOUND、CONNECTION_FAILED、SESSION_EXPIRED|核对目标或重新建立连接|
|5|AUTH_FAILED、HOST_KEY_CHANGED、CREDENTIAL_LOCKED|人工核实，禁止自动信任及轮试|
|6|PERMISSION_DENIED、SESSION_TAKEN_OVER|停止输入，核对身份或等待交还|
|7|APPROVAL_REQUIRED、HUMAN_REQUIRED|返回待处理请求 ID|
|8|COMMAND_TIMEOUT|核对远端是否还运行|
|9|PARTIAL_FAILURE|列逐目标状态与未执行项|
|10|RESULT_UNKNOWN|核验远端事实，不重放变更|

远端 exit_code 独立可空。多目标的未知项必须单列。参数或业务执行错误、等待人工和协议层错误分别建契约样例，不能仅按输出文本猜结果。
