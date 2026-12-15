package schedulerhelper

// 定时任务执行标识的 ctx 渗透:runJob 每轮生成唯一标识 jobExecutionID(jobID-纳秒时间戳)注入 ctx,
// 业务层在任务处理位置用 RunIDFromCtx 取出拼进明细日志,
// 用户拿 sys_job_results.detail 里的标识即可在日志文件中定位单轮全部明细。
// 非定时入口(手动触发等)ctx 无标识,RunIDFromCtx 返回空串,调用方据此省略前缀字段。

import "context"

type runIDKeyType struct{}

// WithRunID 注入本轮任务执行标识
func WithRunID(ctx context.Context, runID string) context.Context {
	return context.WithValue(ctx, runIDKeyType{}, runID)
}

// RunIDFromCtx 取本轮任务执行标识(无则空串)
func RunIDFromCtx(ctx context.Context) string {
	if v, ok := ctx.Value(runIDKeyType{}).(string); ok {
		return v
	}
	return ""
}
